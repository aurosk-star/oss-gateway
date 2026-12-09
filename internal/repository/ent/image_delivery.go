package ent

import (
	"context"
	"slices"

	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/imagereplica"
	"oneimg/ent/storagebucket"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type imageDelivery struct{ client *generated.Client }

func NewImageDelivery(client *generated.Client) repository.ImageDelivery {
	return &imageDelivery{client: client}
}

func (r *imageDelivery) OrdinaryBuckets(ctx context.Context, actor domain.Principal, settings domain.AuthSettings) ([]domain.LocalBucket, error) {
	role, grants, policy, err := actorStoragePolicy(ctx, r.client, actor)
	if err != nil {
		return nil, err
	}
	buckets, err := NewStorageBucketRepository(r.client).List(ctx)
	if err != nil {
		return nil, err
	}
	selected := domain.SelectStoragePool(role, grants, settings, policy, buckets)
	result := make([]domain.LocalBucket, 0, len(selected))
	for _, bucket := range selected {
		result = append(result, domain.LocalBucket{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type})
	}
	return result, nil
}

func (r *imageDelivery) SyncBuckets(ctx context.Context, actor domain.Principal, settings domain.AuthSettings) ([]domain.LocalBucket, error) {
	targets, err := imageCopyTargets(ctx, r.client, actor, settings, false)
	if err != nil {
		return nil, err
	}
	result := make([]domain.LocalBucket, 0, len(targets))
	for _, bucket := range targets {
		result = append(result, domain.LocalBucket{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type})
	}
	return result, nil
}

func (r *imageDelivery) DirectBuckets(ctx context.Context, actor domain.Principal, settings domain.AuthSettings) ([]domain.LocalBucket, error) {
	result := []domain.LocalBucket{}
	if actor.UserID <= 0 || actor.Role == domain.RoleGuest {
		return result, nil
	}
	role, grants, policy, err := actorStoragePolicy(ctx, r.client, actor)
	if err != nil {
		return nil, err
	}
	buckets, err := r.client.StorageBucket.Query().Where(storagebucket.TypeEQ("r2"), storagebucket.DisabledEQ(false)).Order(generated.Asc(storagebucket.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	for _, bucket := range buckets {
		if domain.StoragePoolAllows(role, grants, settings, policy, mapStorageBucket(bucket), true) {
			result = append(result, domain.LocalBucket{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type})
		}
	}
	return result, nil
}

func (r *imageDelivery) ReadSources(ctx context.Context, file domain.LocalImage, thumbnail bool) ([]repository.ImageReadSource, error) {
	row, err := r.client.Image.Query().Where(image.IDEQ(file.ID), image.DeletingEQ(false)).WithReplicas(func(query *generated.ImageReplicaQuery) {
		query.Where(imagereplica.StatusEQ(domain.ReplicaSuccess), imagereplica.OriginalDeletedEQ(false), imagereplica.ThumbnailDeletedEQ(false))
	}).Only(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	ids := make([]int, 0, len(row.Edges.Replicas))
	for _, replica := range row.Edges.Replicas {
		ids = append(ids, replica.BucketID)
	}
	buckets, err := r.client.StorageBucket.Query().Where(storagebucket.IDIn(ids...), storagebucket.DisabledEQ(false)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	enabled := make(map[int]*generated.StorageBucket, len(buckets))
	for _, bucket := range buckets {
		enabled[bucket.ID] = bucket
	}
	priority := func(id int) int {
		if id == row.AccessBucketID {
			return 0
		}
		if id == domain.LocalBucketID {
			return 1
		}
		if id == row.BucketID {
			return 2
		}
		return 3
	}
	slices.SortFunc(row.Edges.Replicas, func(a, b *generated.ImageReplica) int {
		if diff := priority(a.BucketID) - priority(b.BucketID); diff != 0 {
			return diff
		}
		return a.BucketID - b.BucketID
	})
	result := make([]repository.ImageReadSource, 0, len(buckets))
	for _, replica := range row.Edges.Replicas {
		bucket := enabled[replica.BucketID]
		if bucket == nil {
			continue
		}
		key := replica.ObjectKey
		if thumbnail {
			key = replica.ThumbnailKey
		}
		if key == "" && row.BucketID == replica.BucketID {
			key = file.Key
			if thumbnail {
				key = file.ThumbnailKey
			}
		}
		if key == "" {
			continue
		}
		metadata := ReplicaMetadata(replica.Metadata, thumbnail)
		encrypted, _ := replica.Metadata["encrypted"].(bool)
		source := repository.ImageReadSource{BucketID: bucket.ID, Key: key, Metadata: metadata, Encrypted: encrypted || metadata[storage.MetadataEncrypted] == "true"}
		if bucket.Type == "r2" {
			source.PublicBaseURL = bucket.PublicBaseURL
		}
		result = append(result, source)
	}
	return result, nil
}

func (r *imageDelivery) SetAccessSource(ctx context.Context, ids []int, bucketID int, authorize func(domain.LocalImage) bool) (domain.LocalBucket, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	defer tx.Rollback()
	rows, err := tx.Image.Query().Where(image.IDIn(ids...), image.DeletingEQ(false)).Order(generated.Asc(image.FieldID)).ForUpdate().All(ctx)
	if err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	if len(rows) != len(ids) {
		return domain.LocalBucket{}, domain.Wrap(domain.KindNotFound, "部分图片不存在", nil)
	}
	for _, row := range rows {
		if !authorize(mapLocalImage(row)) {
			return domain.LocalBucket{}, domain.Wrap(domain.KindForbidden, "无权修改部分图片的访问源", nil)
		}
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(bucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	if bucket.Disabled {
		return domain.LocalBucket{}, domain.Wrap(domain.KindConflict, "该存储源已停用", nil)
	}
	count, err := tx.ImageReplica.Query().Where(imagereplica.ImageIDIn(ids...), imagereplica.BucketIDEQ(bucketID), imagereplica.StatusEQ(domain.ReplicaSuccess), imagereplica.OriginalDeletedEQ(false), imagereplica.ThumbnailDeletedEQ(false)).Count(ctx)
	if err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	if count != len(ids) {
		return domain.LocalBucket{}, domain.Wrap(domain.KindConflict, "部分图片尚未同步到该存储源", nil)
	}
	if err := tx.Image.Update().Where(image.IDIn(ids...)).SetAccessBucketID(bucketID).Exec(ctx); err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.LocalBucket{}, mapEntError(err)
	}
	return domain.LocalBucket{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type}, nil
}
