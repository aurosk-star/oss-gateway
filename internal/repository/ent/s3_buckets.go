package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/rolestoragepolicy"
	s3bucket "oneimg/ent/s3bucket"
	"oneimg/ent/s3credential"
	"oneimg/ent/s3multipartupload"
	"oneimg/ent/s3object"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type s3Objects struct{ client *generated.Client }

func NewS3Objects(client *generated.Client) repository.S3Objects {
	return &s3Objects{client: client}
}

func (r *s3Objects) Owner(ctx context.Context, ownerID int) (domain.Principal, error) {
	owner, err := r.client.User.Get(ctx, ownerID)
	if err != nil {
		return domain.Principal{}, mapEntError(err)
	}
	return s3OwnerPrincipal(owner), nil
}

func s3OwnerPrincipal(owner *generated.User) domain.Principal {
	return domain.Principal{UserID: owner.ID, Role: owner.Role, Username: owner.Username, PermissionCodes: owner.PermissionCodes}
}

func (r *s3Objects) CreateBucket(ctx context.Context, ownerID int, name string, storageID int) (domain.S3Bucket, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.S3Bucket{}, mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.S3Bucket{}, mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanManagePermission("storage:create") {
		return domain.S3Bucket{}, domain.Wrap(domain.KindForbidden, "无权创建 S3 桶", nil)
	}
	useDefault := storageID == 0
	if useDefault {
		settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForShare().Only(ctx)
		if err != nil {
			return domain.S3Bucket{}, mapEntError(err)
		}
		storageID = settings.DefaultStorageID
	}
	physical, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(storageID)).ForShare().Only(ctx)
	if err != nil {
		if useDefault && generated.IsNotFound(err) {
			return domain.S3Bucket{}, domain.Wrap(domain.KindValidation, "站点默认存储源不存在，请手动选择存储源", err)
		}
		return domain.S3Bucket{}, mapEntError(err)
	}
	if err := checkS3Storage(ctx, tx.Client(), owner, physical); err != nil {
		if useDefault && domain.IsKind(err, domain.KindForbidden) {
			return domain.S3Bucket{}, domain.Wrap(domain.KindForbidden, "站点默认存储源无法用于此 S3 桶，请手动选择存储源", err)
		}
		return domain.S3Bucket{}, err
	}
	row, err := tx.S3Bucket.Create().SetOwnerID(ownerID).SetName(name).SetStorageBucketID(storageID).Save(ctx)
	if generated.IsConstraintError(err) {
		return domain.S3Bucket{}, domain.ErrS3BucketExists
	}
	if err != nil {
		return domain.S3Bucket{}, mapEntError(err)
	}
	return mapS3Bucket(row), mapEntError(tx.Commit())
}

func (r *s3Objects) SetBucketEnabled(ctx context.Context, ownerID, id int, enabled bool) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanManagePermission("storage:update") {
		return domain.Wrap(domain.KindForbidden, "无权更新 S3 桶", nil)
	}
	row, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(id), s3bucket.OwnerIDEQ(ownerID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return mapEntError(err)
	}
	if enabled {
		physical, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(row.StorageBucketID)).ForShare().Only(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if err := checkS3Storage(ctx, tx.Client(), owner, physical); err != nil {
			return err
		}
	}
	if err := tx.S3Bucket.UpdateOne(row).SetEnabled(enabled).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *s3Objects) ListManagedBuckets(ctx context.Context, ownerID int) ([]domain.S3Bucket, error) {
	rows, err := r.client.S3Bucket.Query().Where(s3bucket.OwnerIDEQ(ownerID)).Order(generated.Asc(s3bucket.FieldName)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.S3Bucket, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapS3Bucket(row))
	}
	return result, nil
}

func (r *s3Objects) DeleteBucket(ctx context.Context, ownerID, id int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanManagePermission("storage:delete") {
		return domain.Wrap(domain.KindForbidden, "无权删除 S3 桶", nil)
	}
	bucket, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(id), s3bucket.OwnerIDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bucket.Enabled {
		return domain.Wrap(domain.KindConflict, "请先停用 S3 桶", nil)
	}
	hasObjects, err := tx.S3Object.Query().Where(s3object.S3BucketIDEQ(id)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	hasUploads, err := tx.S3MultipartUpload.Query().Where(s3multipartupload.S3BucketIDEQ(id),
		s3multipartupload.StatusNEQ(multipartCompleted)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if hasObjects || hasUploads {
		return domain.Wrap(domain.KindConflict, "S3 桶仍有对象或未完成的分片上传，请重新启用后清理", nil)
	}
	if err := deleteMultipartUploads(ctx, tx.Client(), s3multipartupload.S3BucketIDEQ(id)); err != nil {
		return err
	}
	if _, err := tx.S3Credential.Delete().Where(s3credential.BucketIDEQ(id)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.S3Bucket.DeleteOne(bucket).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *s3Objects) ListBucketSources(ctx context.Context, ownerID int) ([]domain.StorageBucket, error) {
	owner, err := r.client.User.Get(ctx, ownerID)
	if err != nil {
		return nil, mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanManagePermission("storage:create") {
		return nil, domain.Wrap(domain.KindForbidden, "无权创建 S3 桶", nil)
	}
	allows, err := s3StoragePolicy(ctx, r.client, owner)
	if err != nil {
		return nil, err
	}
	rows, err := r.client.StorageBucket.Query().Where(storagebucket.DisabledEQ(false),
		storagebucket.TypeIn("default", "s3", "r2")).
		Select(storagebucket.FieldID, storagebucket.FieldName, storagebucket.FieldType).
		Order(generated.Asc(storagebucket.FieldName)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	sources := make([]domain.StorageBucket, 0, len(rows))
	for _, row := range rows {
		source := mapStorageBucket(row)
		if allows(source) {
			sources = append(sources, source)
		}
	}
	return sources, nil
}

func (r *s3Objects) ListBuckets(ctx context.Context, ownerID int) ([]domain.S3Bucket, error) {
	rows, err := r.ListManagedBuckets(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	result := make([]domain.S3Bucket, 0, len(rows))
	for _, row := range rows {
		if !row.Enabled {
			continue
		}
		if _, err := r.StatBucket(ctx, ownerID, row.Name); err != nil {
			if err == domain.ErrS3NoSuchBucket || domain.IsKind(err, domain.KindForbidden) {
				continue
			}
			return nil, err
		}
		result = append(result, row)
	}
	return result, nil
}

func (r *s3Objects) StatBucket(ctx context.Context, ownerID int, name string) (domain.S3Bucket, error) {
	row, err := r.client.S3Bucket.Query().Where(s3bucket.OwnerIDEQ(ownerID), s3bucket.NameEQ(name), s3bucket.EnabledEQ(true)).Only(ctx)
	if generated.IsNotFound(err) {
		return domain.S3Bucket{}, domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return domain.S3Bucket{}, mapEntError(err)
	}
	if err := checkS3BucketAccess(ctx, r.client, ownerID, row.StorageBucketID); err != nil {
		return domain.S3Bucket{}, err
	}
	return mapS3Bucket(row), nil
}

func checkS3BucketAccess(ctx context.Context, client *generated.Client, ownerID, storageID int) error {
	owner, err := client.User.Get(ctx, ownerID)
	if generated.IsNotFound(err) {
		return domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return mapEntError(err)
	}
	physical, err := client.StorageBucket.Get(ctx, storageID)
	if generated.IsNotFound(err) {
		return domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return mapEntError(err)
	}
	return checkS3Storage(ctx, client, owner, physical)
}

func checkS3Storage(ctx context.Context, client *generated.Client, owner *generated.User, physical *generated.StorageBucket) error {
	switch physical.Type {
	case "default", "s3", "r2":
	default:
		return domain.Wrap(domain.KindForbidden, "该存储源不支持 S3 桶", nil)
	}
	allows, err := s3StoragePolicy(ctx, client, owner)
	if err != nil {
		return err
	}
	if !allows(mapStorageBucket(physical)) {
		return domain.Wrap(domain.KindForbidden, "无权访问该 S3 存储源", nil)
	}
	return nil
}

func s3StoragePolicy(ctx context.Context, client *generated.Client, owner *generated.User) (func(domain.StorageBucket) bool, error) {
	settings, err := client.AuthSetting.Get(ctx, 1)
	if err != nil {
		return nil, mapEntError(err)
	}
	row, err := client.RoleStoragePolicy.Query().Where(rolestoragepolicy.RoleEQ(owner.Role)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return nil, mapEntError(err)
	}
	var policy domain.RoleStoragePolicy
	if row != nil {
		policy = domain.RoleStoragePolicy{Role: row.Role, Mode: row.Mode, BucketIDs: row.BucketIds}
	}
	config := mapAuthSettings(settings)
	config.MultiStorageSync = false
	canManage := s3OwnerPrincipal(owner).CanManage()
	return func(bucket domain.StorageBucket) bool {
		return canManage && domain.StoragePoolAllows(owner.Role, owner.BucketPermissions, config, policy, bucket, false)
	}, nil
}

func mapS3Bucket(row *generated.S3Bucket) domain.S3Bucket {
	return domain.S3Bucket{
		ID: row.ID, Name: row.Name, OwnerID: row.OwnerID, StorageBucketID: row.StorageBucketID,
		Enabled: row.Enabled, CreatedAt: row.CreatedAt,
	}
}
