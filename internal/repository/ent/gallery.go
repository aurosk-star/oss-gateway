package ent

import (
	"context"
	"maps"
	"slices"

	"entgo.io/ent/dialect/sql"

	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/imagereplica"
	"oneimg/ent/predicate"
	"oneimg/ent/storagebucket"
	"oneimg/ent/tag"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type galleryRepository struct {
	client *generated.Client
}

func NewGalleryRepository(client *generated.Client) repository.GalleryRepository {
	return &galleryRepository{client: client}
}

func (r *galleryRepository) transaction(ctx context.Context, op func(*generated.Client) error) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if err := op(tx.Client()); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func (r *galleryRepository) ListImages(ctx context.Context, filter repository.GalleryFilter) ([]repository.GalleryImage, int, error) {
	query := filterGalleryImages(r.client.Image.Query(), filter)
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	sortField := image.FieldCreatedAt
	switch filter.SortBy {
	case "filename":
		sortField = image.FieldFilename
	case "file_size":
		sortField = image.FieldFileSize
	}
	order := generated.Desc
	if filter.Ascending {
		order = generated.Asc
	}
	rows, err := galleryImageEdges(query.Order(order(sortField, image.FieldID)).Offset(filter.Offset).Limit(filter.Limit)).All(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	images, err := r.galleryImages(ctx, rows)
	return images, total, err
}

func filterGalleryImages(query *generated.ImageQuery, filter repository.GalleryFilter) *generated.ImageQuery {
	if filter.OwnerID != nil {
		query.Where(image.UserIDEQ(*filter.OwnerID))
	}
	if filter.OwnerUUID != "" {
		query.Where(image.UUIDEQ(filter.OwnerUUID))
	}
	if filter.FolderID != nil {
		query.Where(image.FolderIDEQ(*filter.FolderID))
	}
	if filter.BucketID > 0 {
		query.Where(image.HasReplicasWith(imagereplica.BucketIDEQ(filter.BucketID)))
	}
	if filter.Role != 0 {
		query.Where(galleryUploaderRole(filter.Role))
	}
	if filter.Deleting != nil {
		query.Where(image.DeletingEQ(*filter.Deleting))
	}
	if filter.Search != "" {
		query.Where(image.FilenameContains(filter.Search))
	}
	var tagFilters []predicate.Image
	if len(filter.TagIDs) > 0 {
		tagFilters = append(tagFilters, image.HasTagsWith(tag.IDIn(filter.TagIDs...)))
	}
	if filter.Untagged {
		tagFilters = append(tagFilters, image.Not(image.HasTags()))
	}
	if len(tagFilters) > 0 {
		query.Where(image.Or(tagFilters...))
	}
	return query
}

func galleryUploaderRole(role int) predicate.Image {
	return func(selector *sql.Selector) {
		users := sql.Table(user.Table)
		uploader := sql.Select(users.C(user.FieldID)).From(users).Where(sql.ColumnsEQ(users.C(user.FieldID), selector.C(image.FieldUserID)))
		matching := uploader.Clone().Where(sql.EQ(users.C(user.FieldRole), role))
		if role == domain.RoleGuest {
			selector.Where(sql.Or(sql.LT(selector.C(image.FieldUserID), 0), sql.NotExists(uploader), sql.Exists(matching)))
			return
		}
		selector.Where(sql.Exists(matching))
	}
}

func (r *galleryRepository) GetImage(ctx context.Context, id int, allowed repository.GalleryImageAccess) (repository.GalleryImage, error) {
	row, err := galleryImageEdges(r.client.Image.Query().Where(image.IDEQ(id))).Only(ctx)
	if err != nil {
		return repository.GalleryImage{}, mapEntError(err)
	}
	if !allowed(row.UserID, row.UUID) {
		return repository.GalleryImage{}, domain.Wrap(domain.KindForbidden, "无权查看此图片", nil)
	}
	images, err := r.galleryImages(ctx, []*generated.Image{row})
	if err != nil {
		return repository.GalleryImage{}, err
	}
	return images[0], nil
}

func galleryImageEdges(query *generated.ImageQuery) *generated.ImageQuery {
	return query.WithTags(func(query *generated.TagQuery) { query.Order(generated.Asc(tag.FieldID)) }).
		WithReplicas(func(query *generated.ImageReplicaQuery) { query.Order(generated.Asc(imagereplica.FieldBucketID)) })
}

func (r *galleryRepository) galleryImages(ctx context.Context, rows []*generated.Image) ([]repository.GalleryImage, error) {
	users := make(map[int]*generated.User, len(rows))
	buckets := make(map[int]*generated.StorageBucket)
	for _, row := range rows {
		if row.UserID > 0 {
			users[row.UserID] = nil
		}
		buckets[row.BucketID] = nil
		for _, replica := range row.Edges.Replicas {
			buckets[replica.BucketID] = nil
		}
	}
	if len(users) > 0 {
		found, err := r.client.User.Query().Where(user.IDIn(slices.Collect(maps.Keys(users))...)).
			Select(user.FieldID, user.FieldUsername, user.FieldRole).All(ctx)
		if err != nil {
			return nil, mapEntError(err)
		}
		for _, row := range found {
			users[row.ID] = row
		}
	}
	if len(buckets) > 0 {
		found, err := r.client.StorageBucket.Query().Where(storagebucket.IDIn(slices.Collect(maps.Keys(buckets))...)).All(ctx)
		if err != nil {
			return nil, mapEntError(err)
		}
		for _, row := range found {
			buckets[row.ID] = row
		}
	}
	images := make([]repository.GalleryImage, 0, len(rows))
	for _, row := range rows {
		item := repository.GalleryImage{
			ID: row.ID, Deleting: row.Deleting, URL: row.URL, Thumbnail: row.Thumbnail,
			Filename: row.Filename, FileSize: row.FileSize, MimeType: row.MimeType, Width: row.Width, Height: row.Height,
			Storage: "default", BucketID: row.BucketID, AccessBucketID: row.AccessBucketID, FolderID: row.FolderID, UserID: row.UserID, MD5: row.Md5, UUID: row.UUID, CreatedAt: row.CreatedAt,
			UploaderName: "游客", UploaderRole: domain.RoleGuest,
			Tags:            make([]repository.GalleryTag, 0, max(1, len(row.Edges.Tags))),
			StorageStatuses: make([]repository.GalleryReplica, 0, len(row.Edges.Replicas)),
		}
		if owner := users[row.UserID]; owner != nil {
			item.UploaderName, item.UploaderRole = owner.Username, owner.Role
		}
		if bucket := buckets[row.BucketID]; bucket != nil {
			item.Storage = bucket.Type
		}
		for _, tag := range row.Edges.Tags {
			item.Tags = append(item.Tags, repository.GalleryTag{ID: tag.ID, Name: tag.Name})
		}
		if len(item.Tags) == 0 {
			item.Tags = append(item.Tags, repository.GalleryTag{ID: 0, Name: "默认"})
		}
		for _, replica := range row.Edges.Replicas {
			status := repository.GalleryReplica{
				BucketID: replica.BucketID, Status: replica.Status, URL: replica.URL, Thumbnail: replica.Thumbnail, UpdatedAt: row.CreatedAt,
			}
			if replica.Status == "success" {
				status.SyncedAt = &row.CreatedAt
			}
			if bucket := buckets[replica.BucketID]; bucket != nil {
				status.BucketName, status.BucketType, status.BucketDisabled = bucket.Name, bucket.Type, bucket.Disabled
			}
			item.StorageStatuses = append(item.StorageStatuses, status)
		}
		images = append(images, item)
	}
	return images, nil
}
