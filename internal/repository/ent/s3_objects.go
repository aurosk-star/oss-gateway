package ent

import (
	"context"
	"database/sql"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/privatefile"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3object"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
)

func (r *s3Objects) ListObjects(ctx context.Context, ownerID, bucketID int, prefix, after string, limit int) ([]domain.S3Object, error) {
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, mapEntError(err)
	}
	defer tx.Rollback()
	bucket, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(bucketID), s3bucket.OwnerIDEQ(ownerID), s3bucket.EnabledEQ(true)).Only(ctx)
	if generated.IsNotFound(err) {
		return nil, domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return nil, mapEntError(err)
	}
	if err := checkS3BucketAccess(ctx, tx.Client(), ownerID, bucket.StorageBucketID); err != nil {
		return nil, err
	}
	objects, err := tx.S3Object.Query().Where(s3object.S3BucketIDEQ(bucketID), func(s *entsql.Selector) {
		key := s.C(s3object.FieldKey) + ` COLLATE "C"`
		if prefix != "" {
			s.Where(entsql.HasPrefix(key, prefix))
		}
		if after != "" {
			s.Where(entsql.GT(key, after))
		}
	}).Order(func(s *entsql.Selector) {
		s.OrderBy(s.C(s3object.FieldKey) + ` COLLATE "C"`)
	}).Limit(limit).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	ids := make([]int, 0, len(objects))
	for _, object := range objects {
		ids = append(ids, object.FileID)
	}
	rows, err := tx.PrivateFile.Query().Where(privatefile.IDIn(ids...), privatefile.UserIDEQ(ownerID),
		privatefile.StatusEQ(privatefile.StatusReady)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	files := make(map[int]*generated.PrivateFile, len(rows))
	for _, row := range rows {
		files[row.ID] = row
	}
	result := make([]domain.S3Object, 0, len(objects))
	for _, object := range objects {
		if file := files[object.FileID]; file != nil {
			result = append(result, mapS3Object(object, file, bucket.Name))
		}
	}
	return result, mapEntError(tx.Commit())
}

func (r *s3Objects) StatObject(ctx context.Context, ownerID, bucketID int, key string) (domain.S3Object, error) {
	tx, err := r.client.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return domain.S3Object{}, mapEntError(err)
	}
	defer tx.Rollback()
	bucket, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(bucketID), s3bucket.OwnerIDEQ(ownerID), s3bucket.EnabledEQ(true)).Only(ctx)
	if generated.IsNotFound(err) {
		return domain.S3Object{}, domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return domain.S3Object{}, mapEntError(err)
	}
	if err := checkS3BucketAccess(ctx, tx.Client(), ownerID, bucket.StorageBucketID); err != nil {
		return domain.S3Object{}, err
	}
	row, err := tx.S3Object.Query().Where(s3object.S3BucketIDEQ(bucketID), s3object.KeyEQ(key)).Only(ctx)
	if generated.IsNotFound(err) {
		return domain.S3Object{}, domain.ErrS3NoSuchKey
	}
	if err != nil {
		return domain.S3Object{}, mapEntError(err)
	}
	file, err := tx.PrivateFile.Query().Where(ownedPrivateFile(ownerID, row.FileID)...).Only(ctx)
	if generated.IsNotFound(err) {
		return domain.S3Object{}, domain.ErrS3NoSuchKey
	}
	if err != nil {
		return domain.S3Object{}, mapEntError(err)
	}
	return mapS3Object(row, file, bucket.Name), mapEntError(tx.Commit())
}

func (r *s3Objects) ReserveObject(ctx context.Context, ownerID int, bucket domain.S3Bucket, key string, options domain.S3PutOptions, file domain.PrivateFile, deadline time.Time) (domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	if options.MultipartUploadID != "" {
		if _, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx); err != nil {
			return domain.PrivateFile{}, mapEntError(err)
		}
		if err := checkMultipartPublication(ctx, tx, ownerID, bucket.ID, key, options.MultipartUploadID, options.MultipartAttempt); err != nil {
			return domain.PrivateFile{}, err
		}
	}
	row, err := reservePrivateFile(ctx, tx, ownerID, file, deadline, options.MultipartUploadID, true)
	if err != nil {
		return domain.PrivateFile{}, err
	}
	return row, mapEntError(tx.Commit())
}

func (r *s3Objects) PublishObject(ctx context.Context, ownerID int, bucket domain.S3Bucket, key, etag string, metadata map[string]string, options domain.S3PutOptions, fileID int, now, deadline time.Time) (domain.PrivateFile, domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanUploadFile() {
		return domain.PrivateFile{}, domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "没有上传文件权限", nil)
	}
	if options.MultipartUploadID != "" {
		if err := checkMultipartPublication(ctx, tx, ownerID, bucket.ID, key, options.MultipartUploadID, options.MultipartAttempt); err != nil {
			return domain.PrivateFile{}, domain.PrivateFile{}, err
		}
	}
	logical, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(bucket.ID), s3bucket.OwnerIDEQ(ownerID),
		s3bucket.EnabledEQ(true)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.PrivateFile{}, domain.PrivateFile{}, domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForShare().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	row, err := tx.PrivateFile.Query().Where(privatefile.IDEQ(fileID), privatefile.UserIDEQ(ownerID),
		privatefile.BucketIDEQ(logical.StorageBucketID), privatefile.StatusEQ(privatefile.StatusPending),
		privatefile.CleanupAfterGT(now), privatefile.CleanupAfterLTE(deadline)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if row.FileSize > settings.FileUploadMaxSize || !domain.FileTypeAllowed(settings.FileUploadAllowedTypes, row.MimeType) {
		return domain.PrivateFile{}, domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "文件体积或类型不符合上传规则", nil)
	}
	current, err := tx.S3Object.Query().Where(s3object.S3BucketIDEQ(bucket.ID), s3object.KeyEQ(key)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if err := s3PutPrecondition(current, options); err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, err
	}
	var retired domain.PrivateFile
	if current != nil {
		old, err := tx.PrivateFile.Query().Where(ownedPrivateFile(ownerID, current.FileID)...).ForUpdate().Only(ctx)
		if err != nil {
			return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
		}
		old, err = tx.PrivateFile.UpdateOne(old).SetStatus(privatefile.StatusDeleting).SetCleanupAfter(deadline).Save(ctx)
		if err != nil {
			return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
		}
		retired = mapPrivateFile(old)
	}
	physical, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(row.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if err := checkS3Storage(ctx, tx.Client(), owner, physical); err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, err
	}
	if physical.Reserved < row.StoredSize {
		return domain.PrivateFile{}, domain.PrivateFile{}, domain.Wrap(domain.KindConflict, "上传容量预留已变化", nil)
	}
	if current == nil {
		err = tx.S3Object.Create().SetS3BucketID(bucket.ID).SetKey(key).SetEtag(etag).
			SetFileID(row.ID).SetContentType(options.ContentType).SetMetadata(metadata).Exec(ctx)
	} else {
		err = tx.S3Object.UpdateOne(current).SetEtag(etag).SetFileID(row.ID).SetContentType(options.ContentType).SetMetadata(metadata).Exec(ctx)
	}
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(physical).AddReserved(-row.StoredSize).AddUsage(row.StoredSize).Exec(ctx); err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	row, err = tx.PrivateFile.UpdateOne(row).SetStatus(privatefile.StatusReady).ClearCleanupAfter().Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	if options.MultipartUploadID != "" {
		if err := finishMultipartPublication(ctx, tx, options.MultipartUploadID, row.ID, etag); err != nil {
			return domain.PrivateFile{}, domain.PrivateFile{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.PrivateFile{}, domain.PrivateFile{}, mapEntError(err)
	}
	return mapS3Object(&generated.S3Object{Key: key, Etag: etag}, row, bucket.Name).File, retired, nil
}

func (r *s3Objects) DeleteObject(ctx context.Context, ownerID int, bucket domain.S3Bucket, key, ifMatch string, leaseUntil time.Time) (domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	logical, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(bucket.ID), s3bucket.OwnerIDEQ(ownerID),
		s3bucket.EnabledEQ(true)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.PrivateFile{}, domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	physical, err := tx.StorageBucket.Get(ctx, logical.StorageBucketID)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if err := checkS3Storage(ctx, tx.Client(), owner, physical); err != nil {
		return domain.PrivateFile{}, err
	}
	object, err := tx.S3Object.Query().Where(s3object.S3BucketIDEQ(bucket.ID), s3object.KeyEQ(key)).Only(ctx)
	if generated.IsNotFound(err) {
		if ifMatch != "" {
			return domain.PrivateFile{}, domain.ErrS3Precondition
		}
		return domain.PrivateFile{}, nil
	}
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if ifMatch != "" && !s3ETagMatch(object, ifMatch) {
		return domain.PrivateFile{}, domain.ErrS3Precondition
	}
	file, err := tx.PrivateFile.Query().Where(ownedPrivateFile(ownerID, object.FileID)...).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if err := tx.S3Object.DeleteOne(object).Exec(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	file, err = tx.PrivateFile.UpdateOne(file).SetStatus(privatefile.StatusDeleting).SetCleanupAfter(leaseUntil).Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	return mapPrivateFile(file), mapEntError(tx.Commit())
}

func s3PutPrecondition(current *generated.S3Object, options domain.S3PutOptions) error {
	if (options.IfMatch != "" && !s3ETagMatch(current, options.IfMatch)) ||
		(options.IfNoneMatch != "" && s3ETagMatch(current, options.IfNoneMatch)) {
		return domain.ErrS3Precondition
	}
	return nil
}

func s3ETagMatch(current *generated.S3Object, condition string) bool {
	if current == nil {
		return false
	}
	if strings.TrimSpace(condition) == "*" {
		return true
	}
	for value := range strings.SplitSeq(condition, ",") {
		if strings.TrimSpace(value) == "\""+current.Etag+"\"" {
			return true
		}
	}
	return false
}

func mapS3Object(object *generated.S3Object, file *generated.PrivateFile, bucketName string) domain.S3Object {
	info := mapPrivateFile(file)
	info.S3Bucket, info.S3Key = bucketName, object.Key
	return domain.S3Object{Key: object.Key, ETag: object.Etag, File: info, Metadata: object.Metadata, ContentType: object.ContentType}
}
