package ent

import (
	"context"
	"errors"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/predicate"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3multipartblob"
	"oneimg/ent/s3multipartpart"
	"oneimg/ent/s3multipartupload"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const (
	multipartActive       = "active"
	multipartCompleting   = "completing"
	multipartCompleted    = "completed"
	multipartExpiry       = 24 * time.Hour
	multipartLease        = 11 * time.Minute
	maxMultipartPerOwner  = 16
	minMultipartPartBytes = 5 << 20
)

type S3Multipart struct {
	client *generated.Client
}

func NewS3Multipart(client *generated.Client) *S3Multipart {
	return &S3Multipart{client: client}
}

func (r *S3Multipart) Create(ctx context.Context, ownerID, bucketID int, input domain.S3MultipartUpload, now time.Time) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := lockMultipartOwner(ctx, tx, ownerID); err != nil {
		return err
	}
	if err := validateMultipartBucket(ctx, tx, ownerID, bucketID); err != nil {
		return err
	}
	count, err := tx.S3MultipartUpload.Query().Where(s3multipartupload.OwnerIDEQ(ownerID),
		s3multipartupload.StatusNEQ(multipartCompleted), s3multipartupload.ExpiresAtGT(now)).Count(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if count >= maxMultipartPerOwner {
		return domain.ErrS3MultipartLimit
	}
	err = tx.S3MultipartUpload.Create().SetID(input.ID).SetOwnerID(ownerID).SetS3BucketID(bucketID).
		SetObjectKey(input.Key).SetContentType(input.ContentType).SetMetadata(input.Metadata).
		SetCreatedAt(now).SetExpiresAt(now.Add(multipartExpiry)).Exec(ctx)
	if err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *S3Multipart) reserveBlob(ctx context.Context, blobID string, storedSize int64, now time.Time) error {
	// Persist the recovery record before writing the file. A process crash or
	// uncertain commit leaves enough information for the cleanup worker.
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	local, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(domain.LocalBucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if !replicaFits(local, storedSize) {
		return domain.Wrap(domain.KindForbidden, "分片暂存容量不足", repository.ErrBucketCapacity)
	}
	if err := tx.S3MultipartBlob.Create().SetID(blobID).SetStoredSize(storedSize).SetCleanupAfter(now.Add(2 * time.Minute)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(local).AddReserved(storedSize).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *S3Multipart) StorePart(ctx context.Context, ownerID, bucketID int, key, uploadID string, part domain.S3MultipartPart, blobID string, storedSize int64, write func(context.Context) error, now time.Time) error {
	if err := r.reserveBlob(ctx, blobID, storedSize, now); err != nil {
		return err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := lockMultipartOwner(ctx, tx, ownerID)
	if err != nil {
		return err
	}
	upload, err := lockMultipart(ctx, tx, ownerID, bucketID, key, uploadID)
	if err != nil {
		return err
	}
	if err := checkWritableMultipart(upload, now); err != nil {
		return err
	}
	if err := validateMultipartBucket(ctx, tx, ownerID, bucketID); err != nil {
		return err
	}
	previous, err := tx.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(uploadID), s3multipartpart.NumberEQ(part.Number)).
		Select(s3multipartpart.FieldID, s3multipartpart.FieldSize).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return mapEntError(err)
	}
	total := upload.ReservedSize + part.Size
	if previous != nil {
		total -= previous.Size
	}
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForShare().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if total > settings.FileUploadMaxSize || total > domain.MaxFileUploadSize {
		return media.ErrFileTooLarge
	}
	if err := checkOwnerQuotaWithMultipart(ctx, tx, owner, settings, total, "", uploadID, true); err != nil {
		return err
	}
	// The row lock prevents cleanup from racing a file write or publication.
	if _, err := tx.S3MultipartBlob.Query().Where(s3multipartblob.IDEQ(blobID)).ForUpdate().Only(ctx); err != nil {
		return mapEntError(err)
	}
	if err := write(ctx); err != nil {
		return domain.Wrap(domain.KindUnavailable, "保存上传分片失败", err)
	}
	if previous == nil {
		err = tx.S3MultipartPart.Create().SetUploadID(uploadID).SetNumber(part.Number).SetSize(part.Size).
			SetEtag(part.ETag).SetCiphertext([]byte{}).SetBlobID(blobID).SetUpdatedAt(now).Exec(ctx)
	} else {
		err = tx.S3MultipartPart.UpdateOneID(previous.ID).SetSize(part.Size).
			SetEtag(part.ETag).SetCiphertext([]byte{}).SetBlobID(blobID).SetUpdatedAt(now).Exec(ctx)
	}
	if err != nil {
		return mapEntError(err)
	}
	if err := tx.S3MultipartBlob.UpdateOneID(blobID).SetCleanupAfter(now).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.S3MultipartUpload.UpdateOneID(uploadID).SetReservedSize(total).SetStatus(multipartActive).
		ClearLeaseUntil().SetAttempt("").SetFingerprint("").SetExpiresAt(now.Add(multipartExpiry)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *S3Multipart) ListParts(ctx context.Context, ownerID, bucketID int, key, uploadID string, marker, limit int, now time.Time) ([]domain.S3MultipartPart, error) {
	exists, err := r.client.S3MultipartUpload.Query().Where(multipartIdentity(ownerID, bucketID, key, uploadID)...).
		Where(s3multipartupload.StatusNEQ(multipartCompleted), s3multipartupload.ExpiresAtGT(now)).Exist(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	if !exists {
		return nil, domain.ErrS3NoSuchUpload
	}
	parts, err := r.client.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(uploadID), s3multipartpart.NumberGT(marker)).
		Order(generated.Asc(s3multipartpart.FieldNumber)).Limit(limit).Select(multipartPartFields...).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.S3MultipartPart, 0, len(parts))
	for _, part := range parts {
		result = append(result, mapMultipartPart(part))
	}
	return result, nil
}

func (r *S3Multipart) ListUploads(ctx context.Context, ownerID, bucketID int, prefix string, now time.Time) ([]domain.S3MultipartUpload, error) {
	rows, err := r.client.S3MultipartUpload.Query().Where(s3multipartupload.OwnerIDEQ(ownerID),
		s3multipartupload.S3BucketIDEQ(bucketID), s3multipartupload.ObjectKeyHasPrefix(prefix),
		s3multipartupload.StatusNEQ(multipartCompleted), s3multipartupload.ExpiresAtGT(now)).
		Select(s3multipartupload.FieldID, s3multipartupload.FieldObjectKey, s3multipartupload.FieldCreatedAt).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.S3MultipartUpload, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapMultipartUpload(row))
	}
	return result, nil
}

func (r *S3Multipart) BeginComplete(ctx context.Context, ownerID, bucketID int, key, uploadID, fingerprint, attempt string, requested []domain.S3MultipartPart, now time.Time) (domain.S3MultipartCompletion, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.S3MultipartCompletion{}, mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := lockMultipartOwner(ctx, tx, ownerID); err != nil {
		return domain.S3MultipartCompletion{}, err
	}
	upload, err := lockMultipart(ctx, tx, ownerID, bucketID, key, uploadID)
	if err != nil {
		return domain.S3MultipartCompletion{}, err
	}
	if !upload.ExpiresAt.After(now) {
		return domain.S3MultipartCompletion{}, domain.ErrS3NoSuchUpload
	}
	if upload.Status == multipartCompleted {
		if upload.Fingerprint != fingerprint {
			return domain.S3MultipartCompletion{}, domain.ErrS3NoSuchUpload
		}
		return domain.S3MultipartCompletion{Upload: mapMultipartUpload(upload)}, nil
	}
	if err := checkWritableMultipart(upload, now); err != nil {
		return domain.S3MultipartCompletion{}, err
	}
	if err := validateMultipartBucket(ctx, tx, ownerID, bucketID); err != nil {
		return domain.S3MultipartCompletion{}, err
	}
	numbers := make([]int, 0, len(requested))
	previous := 0
	for _, part := range requested {
		if part.Number <= previous {
			return domain.S3MultipartCompletion{}, domain.ErrS3InvalidPartOrder
		}
		numbers = append(numbers, part.Number)
		previous = part.Number
	}
	if len(numbers) == 0 {
		return domain.S3MultipartCompletion{}, domain.ErrS3InvalidPart
	}
	rows, err := tx.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(uploadID), s3multipartpart.NumberIn(numbers...)).
		Order(generated.Asc(s3multipartpart.FieldNumber)).Select(multipartPartFields...).All(ctx)
	if err != nil {
		return domain.S3MultipartCompletion{}, mapEntError(err)
	}
	if len(rows) != len(requested) {
		return domain.S3MultipartCompletion{}, domain.ErrS3InvalidPart
	}
	result := domain.S3MultipartCompletion{Upload: mapMultipartUpload(upload), Parts: make([]domain.S3MultipartPart, 0, len(rows))}
	for i, part := range rows {
		if part.Etag != requested[i].ETag {
			return domain.S3MultipartCompletion{}, domain.ErrS3InvalidPart
		}
		if i < len(rows)-1 && part.Size < minMultipartPartBytes {
			return domain.S3MultipartCompletion{}, domain.ErrS3PartTooSmall
		}
		result.Parts = append(result.Parts, mapMultipartPart(part))
		result.Size += part.Size
	}
	if err := tx.S3MultipartUpload.UpdateOneID(uploadID).SetStatus(multipartCompleting).SetAttempt(attempt).
		SetFingerprint(fingerprint).SetLeaseUntil(now.Add(multipartLease)).SetExpiresAt(now.Add(multipartExpiry)).Exec(ctx); err != nil {
		return domain.S3MultipartCompletion{}, mapEntError(err)
	}
	return result, mapEntError(tx.Commit())
}

func (r *S3Multipart) ReadPart(ctx context.Context, uploadID, attempt string, number int) (string, []byte, error) {
	part, err := r.client.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(uploadID), s3multipartpart.NumberEQ(number),
		s3multipartpart.HasUploadWith(s3multipartupload.StatusEQ(multipartCompleting), s3multipartupload.AttemptEQ(attempt))).
		Select(s3multipartpart.FieldCiphertext, s3multipartpart.FieldBlobID).Only(ctx)
	if err != nil {
		return "", nil, mapEntError(err)
	}
	if part.BlobID != nil {
		return *part.BlobID, nil, nil
	}
	return "", part.Ciphertext, nil
}

func (r *S3Multipart) ReleaseCompletion(ctx context.Context, uploadID, attempt string) error {
	_, err := r.client.S3MultipartUpload.Update().Where(s3multipartupload.IDEQ(uploadID), s3multipartupload.AttemptEQ(attempt),
		s3multipartupload.StatusEQ(multipartCompleting)).
		SetStatus(multipartActive).ClearLeaseUntil().SetAttempt("").SetFingerprint("").Save(ctx)
	return mapEntError(err)
}

func (r *S3Multipart) Abort(ctx context.Context, ownerID, bucketID int, key, uploadID string, now time.Time) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := lockMultipartOwner(ctx, tx, ownerID); err != nil {
		return err
	}
	upload, err := lockMultipart(ctx, tx, ownerID, bucketID, key, uploadID)
	if err != nil {
		return err
	}
	if err := checkWritableMultipart(upload, now); err != nil {
		return err
	}
	if err := deleteMultipartUploads(ctx, tx.Client(), s3multipartupload.IDEQ(upload.ID)); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func (r *S3Multipart) Sweep(ctx context.Context, now time.Time) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	expired, err := tx.S3MultipartUpload.Query().Where(s3multipartupload.ExpiresAtLTE(now)).
		Order(generated.Asc(s3multipartupload.FieldExpiresAt)).Limit(8).
		ForUpdate(entsql.WithLockAction(entsql.SkipLocked)).IDs(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if len(expired) > 0 {
		if err := deleteMultipartUploads(ctx, tx.Client(), s3multipartupload.IDIn(expired...)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return mapEntError(err)
	}
	completed, err := r.client.S3MultipartUpload.Query().Where(s3multipartupload.StatusEQ(multipartCompleted),
		s3multipartupload.HasParts()).Limit(8).IDs(ctx)
	if err != nil || len(completed) == 0 {
		return mapEntError(err)
	}
	_, err = r.client.S3MultipartPart.Delete().Where(s3multipartpart.UploadIDIn(completed...)).Exec(ctx)
	return mapEntError(err)
}

func (r *S3Multipart) SweepBlobs(ctx context.Context, now time.Time, remove func(context.Context, string) error) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	blobs, err := tx.S3MultipartBlob.Query().Where(s3multipartblob.CleanupAfterLTE(now),
		s3multipartblob.Not(s3multipartblob.HasPart())).Order(generated.Asc(s3multipartblob.FieldCleanupAfter)).
		Limit(64).ForUpdate(entsql.WithLockAction(entsql.SkipLocked)).All(ctx)
	if err != nil {
		return mapEntError(err)
	}
	var failed, removed []string
	var cleanupErr error
	var released int64
	for _, blob := range blobs {
		id := blob.ID
		// A publisher can commit after the candidate query takes its snapshot
		// but before it locks the blob. Recheck with the lock held and a fresh
		// snapshot before removing the file.
		attached, err := tx.S3MultipartPart.Query().Where(s3multipartpart.BlobIDEQ(id)).Exist(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if attached {
			continue
		}
		if err := remove(ctx, id); err != nil {
			failed = append(failed, id)
			cleanupErr = errors.Join(cleanupErr, err)
		} else {
			removed = append(removed, id)
			released += blob.StoredSize
		}
	}
	if len(removed) > 0 {
		if released > 0 {
			if err := tx.StorageBucket.UpdateOneID(domain.LocalBucketID).AddReserved(-released).Exec(ctx); err != nil {
				return errors.Join(cleanupErr, mapEntError(err))
			}
		}
		if _, err := tx.S3MultipartBlob.Delete().Where(s3multipartblob.IDIn(removed...)).Exec(ctx); err != nil {
			return errors.Join(cleanupErr, mapEntError(err))
		}
	}
	if len(failed) > 0 {
		if _, err := tx.S3MultipartBlob.Update().Where(s3multipartblob.IDIn(failed...)).SetCleanupAfter(now.Add(time.Minute)).Save(ctx); err != nil {
			return errors.Join(cleanupErr, mapEntError(err))
		}
	}
	return errors.Join(cleanupErr, mapEntError(tx.Commit()))
}

// Explicitly delete parts before their uploads to support databases created with
// a non-cascading foreign key. The caller serializes mutations to these uploads.
func deleteMultipartUploads(ctx context.Context, client *generated.Client, filter predicate.S3MultipartUpload) error {
	ids, err := client.S3MultipartUpload.Query().Where(filter).IDs(ctx)
	if err != nil || len(ids) == 0 {
		return mapEntError(err)
	}
	if _, err := client.S3MultipartPart.Delete().Where(s3multipartpart.UploadIDIn(ids...)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	_, err = client.S3MultipartUpload.Delete().Where(s3multipartupload.IDIn(ids...)).Exec(ctx)
	return mapEntError(err)
}

func ownerMultipartReservedBytes(ctx context.Context, tx *generated.Tx, ownerID int, exceptUpload string) (int64, error) {
	var amounts []int64
	err := tx.S3MultipartUpload.Query().Where(s3multipartupload.OwnerIDEQ(ownerID), s3multipartupload.IDNEQ(exceptUpload),
		s3multipartupload.ReservedSizeGT(0)).
		Aggregate(sumStorageBytes(s3multipartupload.FieldReservedSize, "total")).Scan(ctx, &amounts)
	if err != nil {
		return 0, mapEntError(err)
	}
	return amounts[0], nil
}

func checkMultipartPublication(ctx context.Context, tx *generated.Tx, ownerID, bucketID int, key, uploadID, attemptID string) error {
	upload, err := lockMultipart(ctx, tx, ownerID, bucketID, key, uploadID)
	if err != nil {
		return err
	}
	if upload.Status != multipartCompleting || upload.Attempt == "" || upload.Attempt != attemptID {
		return domain.ErrS3NoSuchUpload
	}
	return nil
}

func finishMultipartPublication(ctx context.Context, tx *generated.Tx, uploadID string, fileID int, etag string) error {
	err := tx.S3MultipartUpload.UpdateOneID(uploadID).SetStatus(multipartCompleted).SetReservedSize(0).
		SetResultFileID(fileID).SetResultEtag(etag).ClearLeaseUntil().SetAttempt("").Exec(ctx)
	return mapEntError(err)
}

func lockMultipartOwner(ctx context.Context, tx *generated.Tx, ownerID int) (*generated.User, error) {
	owner, err := tx.User.Query().Where(user.IDEQ(ownerID)).ForUpdate().Only(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanUploadFile() {
		return nil, domain.Wrap(domain.KindForbidden, "没有上传文件权限", nil)
	}
	return owner, nil
}

func validateMultipartBucket(ctx context.Context, tx *generated.Tx, ownerID, bucketID int) error {
	exists, err := tx.S3Bucket.Query().Where(s3bucket.IDEQ(bucketID), s3bucket.OwnerIDEQ(ownerID), s3bucket.EnabledEQ(true)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if !exists {
		return domain.ErrS3NoSuchBucket
	}
	return nil
}

func lockMultipart(ctx context.Context, tx *generated.Tx, ownerID, bucketID int, key, uploadID string) (*generated.S3MultipartUpload, error) {
	row, err := tx.S3MultipartUpload.Query().Where(multipartIdentity(ownerID, bucketID, key, uploadID)...).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return nil, domain.ErrS3NoSuchUpload
	}
	return row, mapEntError(err)
}

func multipartIdentity(ownerID, bucketID int, key, uploadID string) []predicate.S3MultipartUpload {
	return []predicate.S3MultipartUpload{s3multipartupload.IDEQ(uploadID), s3multipartupload.OwnerIDEQ(ownerID),
		s3multipartupload.S3BucketIDEQ(bucketID), s3multipartupload.ObjectKeyEQ(key)}
}

func checkWritableMultipart(upload *generated.S3MultipartUpload, now time.Time) error {
	if !upload.ExpiresAt.After(now) || upload.Status == multipartCompleted {
		return domain.ErrS3NoSuchUpload
	}
	if upload.Status == multipartCompleting && upload.LeaseUntil != nil && upload.LeaseUntil.After(now) {
		return domain.ErrS3MultipartBusy
	}
	if upload.Status != multipartActive && upload.Status != multipartCompleting {
		return errors.New("invalid multipart upload state")
	}
	return nil
}

var multipartPartFields = []string{s3multipartpart.FieldNumber, s3multipartpart.FieldEtag, s3multipartpart.FieldSize, s3multipartpart.FieldUpdatedAt}

func mapMultipartPart(part *generated.S3MultipartPart) domain.S3MultipartPart {
	return domain.S3MultipartPart{Number: part.Number, ETag: part.Etag, Size: part.Size, UpdatedAt: part.UpdatedAt}
}

func mapMultipartUpload(upload *generated.S3MultipartUpload) domain.S3MultipartUpload {
	return domain.S3MultipartUpload{ID: upload.ID, Key: upload.ObjectKey, ContentType: upload.ContentType,
		ResultETag: upload.ResultEtag, Metadata: upload.Metadata, CreatedAt: upload.CreatedAt}
}
