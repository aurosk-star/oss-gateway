package ent

import (
	"context"
	"database/sql"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/privatefile"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3object"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type privateFiles struct{ client *generated.Client }

func NewPrivateFiles(client *generated.Client) repository.PrivateFiles {
	return &privateFiles{client: client}
}

func (r *privateFiles) Buckets(ctx context.Context, actor domain.Principal, settings domain.AuthSettings) ([]domain.LocalBucket, error) {
	// The file library writes to one authorized bucket per file.
	settings.MultiStorageSync = false
	buckets, err := (&imageDelivery{client: r.client}).OrdinaryBuckets(ctx, actor, settings)
	if err != nil {
		return nil, err
	}
	result := make([]domain.LocalBucket, 0, len(buckets))
	for _, bucket := range buckets {
		if domain.SupportsPrivateFiles(bucket.Type) {
			result = append(result, bucket)
		}
	}
	return result, nil
}

func (r *privateFiles) List(ctx context.Context, userID, offset, limit int) ([]domain.PrivateFile, int, error) {
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	defer tx.Rollback()
	query := tx.PrivateFile.Query().Where(privatefile.UserIDEQ(userID), privatefile.StatusEQ(privatefile.StatusReady))
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	rows, err := query.Order(generated.Desc(privatefile.FieldID)).Offset(offset).Limit(limit).All(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	objects, err := tx.S3Object.Query().Where(s3object.FileIDIn(ids...)).All(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	bucketIDs := make([]int, 0, len(objects))
	objectsByFileID := make(map[int]*generated.S3Object, len(objects))
	for _, object := range objects {
		bucketIDs = append(bucketIDs, object.S3BucketID)
		objectsByFileID[object.FileID] = object
	}
	buckets, err := tx.S3Bucket.Query().Where(s3bucket.IDIn(bucketIDs...), s3bucket.OwnerIDEQ(userID)).All(ctx)
	if err != nil {
		return nil, 0, mapEntError(err)
	}
	names := make(map[int]string, len(buckets))
	for _, bucket := range buckets {
		names[bucket.ID] = bucket.Name
	}
	result := make([]domain.PrivateFile, 0, len(rows))
	for _, row := range rows {
		file := mapPrivateFile(row)
		if object := objectsByFileID[row.ID]; object != nil {
			file.S3Bucket, file.S3Key = names[object.S3BucketID], object.Key
		}
		result = append(result, file)
	}
	return result, total, mapEntError(tx.Commit())
}

func (r *privateFiles) Owned(ctx context.Context, userID, fileID int) (domain.PrivateFile, error) {
	row, err := r.client.PrivateFile.Query().Where(ownedPrivateFile(userID, fileID)...).Only(ctx)
	return mapPrivateFile(row), mapEntError(err)
}

func (r *privateFiles) Reserve(ctx context.Context, userID int, file domain.PrivateFile, cleanupAfter time.Time) (domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	row, err := reservePrivateFile(ctx, tx, userID, file, cleanupAfter, "", false)
	if err != nil {
		return domain.PrivateFile{}, err
	}
	return row, mapEntError(tx.Commit())
}

func reservePrivateFile(ctx context.Context, tx *generated.Tx, userID int, file domain.PrivateFile, cleanupAfter time.Time, exceptUpload string, apiToken bool) (domain.PrivateFile, error) {
	owner, err := tx.User.Query().Where(user.IDEQ(userID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForShare().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	current := domain.Principal{UserID: owner.ID, Role: owner.Role, PermissionCodes: owner.PermissionCodes}
	if !current.CanUploadFile() {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "没有上传文件权限", nil)
	}
	if file.Size > settings.FileUploadMaxSize || !domain.FileTypeAllowed(settings.FileUploadAllowedTypes, file.MIME) {
		return domain.PrivateFile{}, domain.Wrap(domain.KindValidation, "文件体积或类型不符合上传规则", nil)
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(file.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	assignment, err := tx.RoleStoragePolicy.Query().Where(rolestoragepolicy.RoleEQ(owner.Role)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return domain.PrivateFile{}, mapEntError(err)
	}
	var policy domain.RoleStoragePolicy
	if assignment != nil {
		policy = domain.RoleStoragePolicy{Role: assignment.Role, Mode: assignment.Mode, BucketIDs: assignment.BucketIds}
	}
	config := mapAuthSettings(settings)
	config.MultiStorageSync = false
	if !domain.SupportsPrivateFiles(bucket.Type) ||
		!domain.StoragePoolAllows(owner.Role, owner.BucketPermissions, config, policy, mapStorageBucket(bucket), false) {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "无权使用该文件存储源", nil)
	}
	if err := checkOwnerQuotaWithMultipart(ctx, tx, owner, settings, file.Size, "", exceptUpload, apiToken); err != nil {
		return domain.PrivateFile{}, err
	}
	if !replicaFits(bucket, file.StoredSize) {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "存储源容量不足", repository.ErrBucketCapacity)
	}
	row, err := tx.PrivateFile.Create().
		SetUserID(owner.ID).SetBucketID(bucket.ID).SetObjectKey(file.Key).
		SetFilename(file.Filename).SetMimeType(file.MIME).SetFileSize(file.Size).SetStoredSize(file.StoredSize).
		SetCreatedAt(file.CreatedAt).SetCleanupAfter(cleanupAfter).Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(file.StoredSize).Exec(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	return mapPrivateFile(row), nil
}

func (r *privateFiles) Publish(ctx context.Context, userID, fileID int, now, deadline time.Time) (domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := tx.User.Query().Where(user.IDEQ(userID)).ForUpdate().Only(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	row, err := tx.PrivateFile.Query().Where(privatefile.IDEQ(fileID), privatefile.UserIDEQ(userID),
		privatefile.StatusEQ(privatefile.StatusPending), privatefile.CleanupAfterGT(now),
		privatefile.CleanupAfterLTE(deadline)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(row.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if bucket.Disabled {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "存储源已停用", nil)
	}
	if bucket.Reserved < row.StoredSize {
		return domain.PrivateFile{}, domain.Wrap(domain.KindConflict, "上传容量预留已变化", nil)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(-row.StoredSize).AddUsage(row.StoredSize).Exec(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	row, err = tx.PrivateFile.UpdateOne(row).SetStatus(privatefile.StatusReady).ClearCleanupAfter().Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	return mapPrivateFile(row), mapEntError(tx.Commit())
}

func mapPrivateFile(row *generated.PrivateFile) domain.PrivateFile {
	if row == nil {
		return domain.PrivateFile{}
	}
	return domain.PrivateFile{ID: row.ID, BucketID: row.BucketID,
		Filename: row.Filename, MIME: row.MimeType, Size: row.FileSize, CreatedAt: row.CreatedAt,
		Key: row.ObjectKey, StoredSize: row.StoredSize, Status: string(row.Status), StorageParts: row.StorageParts}
}

func (r *privateFiles) RecordStoragePart(ctx context.Context, id int, deadline time.Time, part domain.PrivateStoragePart) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.PrivateFile.Query().Where(privatefile.IDEQ(id),
		privatefile.StatusEQ(privatefile.StatusPending),
		privatefile.CleanupAfterEQ(deadline)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	for _, recorded := range row.StorageParts {
		if recorded.Key == part.Key {
			return nil
		}
	}
	if err := tx.PrivateFile.UpdateOne(row).SetStorageParts(append(row.StorageParts, part)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}
