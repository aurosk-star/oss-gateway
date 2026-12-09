package ent

import (
	"context"
	"maps"
	"slices"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"github.com/google/uuid"
	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/directuploadtask"
	"oneimg/ent/image"
	"oneimg/ent/privatefile"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/ent/storagebucket"
	"oneimg/ent/tag"
	"oneimg/ent/user"
	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type directUploadTasks struct{ client *generated.Client }

func NewDirectUploadTasks(client *generated.Client) repository.DirectUploadWorkerTasks {
	return &directUploadTasks{client: client}
}

func (r *directUploadTasks) Reserve(ctx context.Context, input repository.DirectUploadReservation) (domain.DirectUploadTask, error) {
	if _, err := r.UploadSettings(ctx); err != nil {
		return domain.DirectUploadTask{}, err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(input.UserID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindUnauthorized, "用户不存在", err)
	}
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(input.BucketID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindNotFound, "存储桶不存在", err)
	}
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if bucket.Disabled || bucket.Type != "r2" || owner.Role == domain.RoleGuest {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindForbidden, "该存储桶不支持直传", nil)
	}
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if input.Size > media.UploadByteLimit(settings.MaxFileSize) {
		return domain.DirectUploadTask{}, repository.ErrDirectUploadSize
	}
	if input.MIME != "application/octet-stream" && !slices.Contains(media.AllowedMIMEs(settings.AllowedTypes), input.MIME) {
		return domain.DirectUploadTask{}, repository.ErrDirectUploadType
	}
	if err := checkDirectBucketPermission(ctx, tx, owner, settings, bucket); err != nil {
		return domain.DirectUploadTask{}, err
	}
	if err := validateLocalFolder(ctx, tx.Folder, owner.ID, input.FolderID, false); err != nil {
		return domain.DirectUploadTask{}, err
	}
	if err := checkDirectOwnerQuota(ctx, tx, owner, settings, input.Size, "", input.APIToken); err != nil {
		return domain.DirectUploadTask{}, err
	}
	if bucket.Capacity > 0 && (bucket.Usage >= bucket.Capacity || bucket.Reserved >= bucket.Capacity-bucket.Usage || input.Size > bucket.Capacity-bucket.Usage-bucket.Reserved) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindForbidden, "存储桶容量不足", repository.ErrBucketCapacity)
	}
	task, err := tx.DirectUploadTask.Create().SetID(input.TaskID).SetUserID(input.UserID).SetBucketID(input.BucketID).
		SetStatus("created").SetObjectKey(input.ObjectKey).SetFilename(input.Filename).SetMimeType(input.MIME).
		SetClientID(input.ClientID).SetAPIToken(input.APIToken).SetFolderID(input.FolderID).SetTags(input.Tags).
		SetDeclaredSize(input.Size).SetChecksum(input.Checksum).SetReservedBytes(input.Size).
		SetExpiresAt(input.ExpiresAt).SetRetryable(true).Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(input.Size).Exec(ctx); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return mapDirectUploadTask(task), nil
}

func (r *directUploadTasks) UploadSettings(ctx context.Context) (domain.AuthSettings, error) {
	return (&authSettingsRepository{client: r.client}).Get(ctx)
}

func checkDirectBucketPermission(ctx context.Context, tx *generated.Tx, owner *generated.User, settings *generated.AuthSetting, bucket *generated.StorageBucket) error {
	policy, err := tx.RoleStoragePolicy.Query().Where(rolestoragepolicy.RoleEQ(owner.Role)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return mapEntError(err)
	}
	var assignment domain.RoleStoragePolicy
	if policy != nil {
		assignment = domain.RoleStoragePolicy{Role: policy.Role, Mode: policy.Mode, BucketIDs: policy.BucketIds}
	}
	if bucket.Type == "r2" &&
		domain.StoragePoolAllows(owner.Role, owner.BucketPermissions, mapAuthSettings(settings), assignment, mapStorageBucket(bucket), true) {
		return nil
	}
	return domain.Wrap(domain.KindForbidden, "无权使用该存储桶", nil)
}

func ownerImageBytes(ctx context.Context, tx *generated.Tx, ownerID int) (int64, error) {
	var used []int64
	if err := tx.Image.Query().Where(image.UserIDEQ(ownerID)).Aggregate(func(selector *entsql.Selector) string {
		return "COALESCE(" + entsql.Sum(selector.C(image.FieldFileSize)) + ", 0)"
	}).Scan(ctx, &used); err != nil {
		return 0, mapEntError(err)
	}
	return used[0], nil
}

func ownerDirectReservedBytes(ctx context.Context, tx *generated.Tx, ownerID int, exceptTask string) (int64, error) {
	var reserved []int64
	if err := tx.DirectUploadTask.Query().Where(directuploadtask.UserIDEQ(ownerID), directuploadtask.ImageIDIsNil(), directuploadtask.ReservedBytesGT(0), directuploadtask.IDNEQ(exceptTask)).
		Aggregate(func(selector *entsql.Selector) string {
			return "COALESCE(" + entsql.Sum(selector.C(directuploadtask.FieldDeclaredSize)) + ", 0)"
		}).Scan(ctx, &reserved); err != nil {
		return 0, mapEntError(err)
	}
	return reserved[0], nil
}

func checkDirectOwnerQuota(ctx context.Context, tx *generated.Tx, owner *generated.User, settings *generated.AuthSetting, size int64, exceptTask string, apiToken bool) error {
	return checkOwnerQuotaWithMultipart(ctx, tx, owner, settings, size, exceptTask, "", apiToken)
}

func checkOwnerQuotaWithMultipart(ctx context.Context, tx *generated.Tx, owner *generated.User, settings *generated.AuthSetting, size int64, exceptTask, exceptUpload string, apiToken bool) error {
	quota := domain.EffectiveQuotaBytes(owner.QuotaBytes, settings.DefaultUserQuota)
	if quota <= 0 || (owner.Role == domain.RoleAdmin && !apiToken) {
		return nil
	}
	used, err := ownerImageBytes(ctx, tx, owner.ID)
	if err != nil {
		return err
	}
	reserved, err := ownerDirectReservedBytes(ctx, tx, owner.ID, exceptTask)
	if err != nil {
		return err
	}
	var files []int64
	if err := tx.PrivateFile.Query().Where(privatefile.UserIDEQ(owner.ID)).
		Aggregate(sumStorageBytes(privatefile.FieldFileSize, "total")).Scan(ctx, &files); err != nil {
		return mapEntError(err)
	}
	multipartReserved, err := ownerMultipartReservedBytes(ctx, tx, owner.ID, exceptUpload)
	if err != nil {
		return err
	}
	if used > quota || reserved > quota-used || files[0] > quota-used-reserved ||
		multipartReserved > quota-used-reserved-files[0] || size > quota-used-reserved-files[0]-multipartReserved {
		return domain.Wrap(domain.KindForbidden, "账号存储配额已用完", repository.ErrImageQuota)
	}
	return nil
}

func (r *directUploadTasks) Get(ctx context.Context, userID int, id string) (domain.DirectUploadTask, error) {
	task, err := r.client.DirectUploadTask.Query().Where(directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID)).Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return r.withPublishedImage(ctx, task)
}

func (r *directUploadTasks) withPublishedImage(ctx context.Context, row *generated.DirectUploadTask) (domain.DirectUploadTask, error) {
	task := mapDirectUploadTask(row)
	if task.ImageID > 0 {
		file, err := r.client.Image.Get(ctx, task.ImageID)
		if err != nil && !generated.IsNotFound(err) {
			return domain.DirectUploadTask{}, mapEntError(err)
		}
		if file != nil {
			task.URL, task.Thumbnail = file.URL, file.Thumbnail
		}
	}
	return task, nil
}

func (r *directUploadTasks) List(ctx context.Context, userID, limit int) ([]domain.DirectUploadTask, error) {
	rows, err := r.client.DirectUploadTask.Query().Where(directuploadtask.UserIDEQ(userID)).Order(generated.Desc(directuploadtask.FieldCreatedAt)).Limit(limit).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	imageIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.ImageID != nil {
			imageIDs = append(imageIDs, *row.ImageID)
		}
	}
	published := make(map[int]*generated.Image, len(imageIDs))
	if len(imageIDs) > 0 {
		files, err := r.client.Image.Query().Where(image.IDIn(imageIDs...), image.UserIDEQ(userID)).
			Select(image.FieldID, image.FieldURL, image.FieldThumbnail).All(ctx)
		if err != nil {
			return nil, mapEntError(err)
		}
		for _, file := range files {
			published[file.ID] = file
		}
	}
	result := make([]domain.DirectUploadTask, 0, len(rows))
	for _, row := range rows {
		task := mapDirectUploadTask(row)
		if file := published[task.ImageID]; file != nil {
			task.URL, task.Thumbnail = file.URL, file.Thumbnail
		}
		result = append(result, task)
	}
	return result, nil
}

func (r *directUploadTasks) Expired(ctx context.Context, now time.Time, limit int) ([]domain.DirectUploadTask, error) {
	rows, err := r.client.DirectUploadTask.Query().Where(
		directuploadtask.Or(
			directuploadtask.StatusIn("created", "signed", "uploading", "expiring", "cancelling"),
			directuploadtask.And(directuploadtask.StatusEQ("failed"), directuploadtask.RetryableEQ(false)),
		),
		directuploadtask.ExpiresAtLTE(now.Add(-repository.DirectUploadCleanupGrace)), directuploadtask.ReservedBytesGT(0),
		directuploadtask.Or(directuploadtask.LeaseUntilIsNil(), directuploadtask.LeaseUntilLTE(now)),
	).Order(directuploadtask.ByLeaseUntil(entsql.OrderNullsFirst()), generated.Asc(directuploadtask.FieldExpiresAt), generated.Asc(directuploadtask.FieldID)).Limit(limit).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.DirectUploadTask, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapDirectUploadTask(row))
	}
	return result, nil
}

func (r *directUploadTasks) DeferCleanup(ctx context.Context, id string, until time.Time) error {
	_, err := r.client.DirectUploadTask.Update().Where(directuploadtask.IDEQ(id),
		directuploadtask.StatusIn("cancelling", "expiring")).SetLeaseUntil(until).Save(ctx)
	return mapEntError(err)
}

func (r *directUploadTasks) SetSigned(ctx context.Context, userID int, id, expectedStatus, uploadURL, providerID string, expiresAt time.Time, incrementAttempts bool) (domain.DirectUploadTask, error) {
	update := r.client.DirectUploadTask.Update().Where(
		directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID), directuploadtask.StatusEQ(expectedStatus),
	).SetStatus("signed").SetUploadURL(uploadURL).SetProviderUploadID(providerID).SetExpiresAt(expiresAt)
	if incrementAttempts {
		update.AddAttempts(1)
	}
	count, err := update.Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if count != 1 {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "上传任务状态已变化", nil)
	}
	task, err := r.Get(ctx, userID, id)
	if err != nil {
		return domain.DirectUploadTask{}, err
	}
	return task, nil
}

func (r *directUploadTasks) Retry(ctx context.Context, userID int, id string) (domain.DirectUploadTask, error) {
	updated, err := r.client.DirectUploadTask.Update().Where(directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID),
		directuploadtask.StatusEQ("failed"), directuploadtask.RetryableEQ(true), directuploadtask.AttemptsLT(repository.DirectUploadMaxAttempts),
	).SetStatus("queued").SetErrorCode("").ClearLeaseUntil().Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if updated != 1 {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "当前任务不能重试", nil)
	}
	return r.Get(ctx, userID, id)
}

func (r *directUploadTasks) Queue(ctx context.Context, userID int, id string, now time.Time) (domain.DirectUploadTask, error) {
	count, err := r.client.DirectUploadTask.Update().Where(
		directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID), directuploadtask.StatusIn("signed", "uploading"),
		directuploadtask.Or(directuploadtask.LeaseUntilIsNil(), directuploadtask.LeaseUntilLTE(now)),
		directuploadtask.ExpiresAtGT(now),
	).SetStatus("queued").SetUploadURL("").SetErrorCode("").SetRetryable(true).SetLeaseToken("").ClearLeaseUntil().Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if count != 1 {
		task, err := r.Get(ctx, userID, id)
		if err != nil {
			return domain.DirectUploadTask{}, err
		}
		switch task.Status {
		case "queued", "processing", "cleanup_pending", "completed":
			return task, nil
		}
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "上传任务状态已变化", nil)
	}
	return r.Get(ctx, userID, id)
}

func (r *directUploadTasks) BeginFallback(ctx context.Context, userID int, id string, now time.Time, lease time.Duration) (domain.DirectUploadTask, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	task, err := tx.DirectUploadTask.Query().Where(directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if (task.Status != "created" && task.Status != "signed" && task.Status != "uploading") ||
		!task.ExpiresAt.After(now) || (task.LeaseUntil != nil && task.LeaseUntil.After(now)) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "上传任务当前状态不能中转", nil)
	}
	until := now.Add(lease)
	expires := task.ExpiresAt
	if task.Status == "created" || until.After(expires) {
		expires = until
	}
	row, err := tx.DirectUploadTask.UpdateOne(task).SetStatus("uploading").SetUploadURL("").SetLeaseToken(uuid.NewString()).
		SetLeaseUntil(until).SetExpiresAt(expires).Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return mapDirectUploadTask(row), nil
}

func (r *directUploadTasks) EndFallback(ctx context.Context, task domain.DirectUploadTask, state string) (domain.DirectUploadTask, error) {
	update := r.client.DirectUploadTask.Update().Where(
		directuploadtask.IDEQ(task.ID), directuploadtask.UserIDEQ(task.UserID),
		directuploadtask.StatusEQ("uploading"), directuploadtask.LeaseTokenEQ(task.LeaseToken),
	).SetStatus(state).SetLeaseToken("").ClearLeaseUntil()
	if state == "queued" {
		update.SetUploadURL("").SetErrorCode("").SetRetryable(true)
	}
	count, err := update.Save(ctx)
	if err := directLeaseResult(count, err); err != nil {
		return domain.DirectUploadTask{}, err
	}
	return r.Get(ctx, task.UserID, task.ID)
}

func (r *directUploadTasks) Claim(ctx context.Context, now time.Time, lease time.Duration) (domain.DirectUploadTask, error) {
	if _, err := r.client.DirectUploadTask.Update().Where(
		directuploadtask.StatusEQ("processing"), directuploadtask.ImageIDIsNil(),
		directuploadtask.AttemptsGTE(repository.DirectUploadMaxAttempts), directuploadtask.LeaseUntilLTE(now),
	).SetStatus("failed").SetRetryable(false).SetErrorCode("processing_attempts_exhausted").
		SetLeaseToken("").ClearLeaseUntil().Save(ctx); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	query := tx.DirectUploadTask.Query().Where(
		directuploadtask.Or(
			directuploadtask.And(directuploadtask.ImageIDIsNil(), directuploadtask.AttemptsLT(repository.DirectUploadMaxAttempts),
				directuploadtask.Or(directuploadtask.StatusIn("queued", "processing"),
					directuploadtask.And(directuploadtask.StatusEQ("failed"), directuploadtask.RetryableEQ(true)))),
			directuploadtask.And(directuploadtask.ImageIDNotNil(), directuploadtask.StatusIn("cleanup_pending", "processing"), directuploadtask.ExpiresAtLTE(now.Add(-repository.DirectUploadCleanupGrace))),
		),
		directuploadtask.Or(directuploadtask.LeaseUntilIsNil(), directuploadtask.LeaseUntilLTE(now)),
	).Order(generated.Asc(directuploadtask.FieldUpdatedAt), generated.Asc(directuploadtask.FieldID)).ForUpdate().Limit(1)
	task, err := query.First(ctx)
	if generated.IsNotFound(err) {
		return domain.DirectUploadTask{}, repository.ErrDirectUploadEmpty
	}
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	token := uuid.NewString()
	until := now.Add(lease)
	update := tx.DirectUploadTask.UpdateOne(task).SetStatus("processing").SetLeaseToken(token).SetLeaseUntil(until)
	if task.ImageID == nil {
		update.AddAttempts(1)
	}
	updated, err := update.Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return mapDirectUploadTask(updated), nil
}

func (r *directUploadTasks) Publish(ctx context.Context, task domain.DirectUploadTask, file domain.LocalImage, encrypted bool) (domain.DirectUploadTask, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	current, err := tx.DirectUploadTask.Query().Where(directuploadtask.IDEQ(task.ID), directuploadtask.UserIDEQ(task.UserID), directuploadtask.StatusEQ("processing"), directuploadtask.LeaseTokenEQ(task.LeaseToken)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if current.ImageID != nil {
		return mapDirectUploadTask(current), nil
	}
	owner, err := tx.User.Query().Where(user.IDEQ(current.UserID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindUnauthorized, "用户不存在", err)
	}
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForShare().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if settings.EncryptedStorage != encrypted {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "存储加密策略已变化，请重试", nil)
	}
	if err := checkDirectOwnerQuota(ctx, tx, owner, settings, file.Size, current.ID, current.APIToken); err != nil {
		return domain.DirectUploadTask{}, err
	}
	if err := validateLocalFolder(ctx, tx.Folder, owner.ID, current.FolderID, true); err != nil {
		return domain.DirectUploadTask{}, err
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(current.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := checkDirectBucketPermission(ctx, tx, owner, settings, bucket); err != nil {
		return domain.DirectUploadTask{}, err
	}
	storedOriginal := current.CleanupArtifacts[file.Key]
	storedThumbnail := current.CleanupArtifacts[file.ThumbnailKey]
	size := storedOriginal + storedThumbnail
	if storedOriginal <= 0 || (file.ThumbnailKey != "" && storedThumbnail <= 0) ||
		size > current.ReservedBytes || size > bucket.Reserved {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "图片文件未预留容量", nil)
	}
	var tags []int
	if len(current.Tags) > 0 {
		tags, err = tx.Tag.Query().Where(tag.NameIn(current.Tags...)).IDs(ctx)
		if err != nil {
			return domain.DirectUploadTask{}, mapEntError(err)
		}
	}
	row, err := tx.Image.Create().
		SetObjectKey(file.Key).SetThumbnailKey(file.ThumbnailKey).SetFilename(file.Filename).
		SetMimeType(file.MIME).SetThumbnailMime(file.ThumbnailMIME).SetWidth(file.Width).SetHeight(file.Height).
		SetFileSize(file.Size).SetThumbnailSize(file.ThumbnailSize).SetUserID(owner.ID).SetBucketID(bucket.ID).
		SetFolderID(current.FolderID).SetMd5(file.MD5).SetUUID(owner.Username).
		SetURL(file.URL).SetThumbnail(file.ThumbnailURL).SetCreatedAt(file.CreatedAt).AddTagIDs(tags...).Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	replica := tx.ImageReplica.Create().SetImageID(row.ID).SetBucketID(row.BucketID).SetStatus("success").
		SetURL(row.URL).SetThumbnail(row.Thumbnail).SetObjectKey(row.ObjectKey).SetThumbnailKey(row.ThumbnailKey).
		SetFileSize(storedOriginal).SetThumbnailSize(storedThumbnail)
	if encrypted {
		replica.SetMetadata(map[string]any{"encrypted": true})
	}
	if err := replica.Exec(ctx); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddUsage(size).AddReserved(-size).Exec(ctx); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	delete(current.CleanupArtifacts, file.Key)
	delete(current.CleanupArtifacts, file.ThumbnailKey)
	updated, err := tx.DirectUploadTask.UpdateOne(current).SetImageID(row.ID).
		SetCleanupArtifacts(current.CleanupArtifacts).SetReservedBytes(current.ReservedBytes - size).
		SetStatus("cleanup_pending").SetLeaseToken("").ClearLeaseUntil().Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	result := mapDirectUploadTask(updated)
	result.URL, result.Thumbnail = row.URL, row.Thumbnail
	return result, nil
}

func (r *directUploadTasks) StageArtifacts(ctx context.Context, task domain.DirectUploadTask, artifacts map[string]int64) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	current, err := tx.DirectUploadTask.Query().Where(
		directuploadtask.IDEQ(task.ID), directuploadtask.StatusEQ("processing"),
		directuploadtask.LeaseTokenEQ(task.LeaseToken), directuploadtask.ImageIDIsNil(),
	).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	all := make(map[string]int64, len(artifacts)+len(current.CleanupArtifacts))
	maps.Copy(all, current.CleanupArtifacts)
	var extra int64
	for key, size := range artifacts {
		if reserved, exists := all[key]; !exists {
			extra += size
			all[key] = size
		} else if reserved != size {
			return domain.Wrap(domain.KindConflict, "已预留的图片文件大小已变化", nil)
		}
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(task.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bucket.Disabled || bucket.Type != "r2" {
		return domain.Wrap(domain.KindForbidden, "该存储桶不支持直传", nil)
	}
	if extra > 0 && bucket.Capacity > 0 && (bucket.Usage >= bucket.Capacity ||
		bucket.Reserved >= bucket.Capacity-bucket.Usage || extra > bucket.Capacity-bucket.Usage-bucket.Reserved) {
		return domain.Wrap(domain.KindForbidden, "存储桶容量不足", repository.ErrBucketCapacity)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(extra).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.DirectUploadTask.UpdateOne(current).SetCleanupArtifacts(all).AddReservedBytes(extra).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *directUploadTasks) FinishCleanup(ctx context.Context, id, token string) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	task, err := tx.DirectUploadTask.Query().Where(
		directuploadtask.IDEQ(id), directuploadtask.StatusEQ("processing"),
		directuploadtask.LeaseTokenEQ(token), directuploadtask.ImageIDNotNil(),
	).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if _, err := releaseDirectReservation(ctx, tx, task, "completed"); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func (r *directUploadTasks) Fail(ctx context.Context, id, token, code string, retryable bool, next time.Time) error {
	task, err := r.client.DirectUploadTask.Query().Where(directuploadtask.IDEQ(id), directuploadtask.StatusEQ("processing"), directuploadtask.LeaseTokenEQ(token)).Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	status := "failed"
	switch {
	case task.ImageID != nil:
		status, retryable = "cleanup_pending", true
	case task.Attempts >= repository.DirectUploadMaxAttempts:
		retryable = false
	}
	update := r.client.DirectUploadTask.Update().Where(
		directuploadtask.IDEQ(id), directuploadtask.StatusEQ("processing"), directuploadtask.LeaseTokenEQ(token),
	).SetStatus(status).SetErrorCode(code).SetRetryable(retryable).SetLeaseToken("")
	if retryable {
		update.SetLeaseUntil(next)
	} else {
		update.ClearLeaseUntil()
	}
	count, err := update.Save(ctx)
	return directLeaseResult(count, err)
}

func directLeaseResult(count int, err error) error {
	if err != nil {
		return mapEntError(err)
	}
	if count != 1 {
		return domain.Wrap(domain.KindConflict, "上传任务租约已变化", nil)
	}
	return nil
}

func (r *directUploadTasks) BeginCleanup(ctx context.Context, userID int, id, transition string, now time.Time) (domain.DirectUploadTask, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	task, err := tx.DirectUploadTask.Query().Where(directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	switch task.Status {
	case "cancelled", "expired", "cancelling", "expiring":
		return mapDirectUploadTask(task), nil
	case "created", "signed", "uploading", "failed", "queued":
		if transition == "expiring" && (task.ExpiresAt.After(now) || task.Status == "queued" || (task.Status == "failed" && task.Retryable)) {
			return mapDirectUploadTask(task), nil
		}
	default:
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "上传任务已提交处理", nil)
	}
	update := tx.DirectUploadTask.UpdateOne(task).SetStatus(transition).SetUploadURL("").SetRetryable(false)
	if task.Status == "created" {
		update.SetExpiresAt(now.Add(-repository.DirectUploadCleanupGrace))
	}
	updated, err := update.Save(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return mapDirectUploadTask(updated), nil
}

func (r *directUploadTasks) Expire(ctx context.Context, userID int, id string, now time.Time) (domain.DirectUploadTask, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	defer tx.Rollback()
	task, err := tx.DirectUploadTask.Query().Where(directuploadtask.IDEQ(id), directuploadtask.UserIDEQ(userID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	if task.Status == "cancelled" || task.Status == "expired" {
		return mapDirectUploadTask(task), nil
	}
	if (task.Status != "cancelling" && task.Status != "expiring") || task.ExpiresAt.After(now.Add(-repository.DirectUploadCleanupGrace)) {
		return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "上传任务尚不可释放", nil)
	}
	status := "expired"
	if task.Status == "cancelling" {
		status = "cancelled"
	}
	updated, err := releaseDirectReservation(ctx, tx, task, status)
	if err != nil {
		return domain.DirectUploadTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.DirectUploadTask{}, mapEntError(err)
	}
	return mapDirectUploadTask(updated), nil
}

func releaseDirectReservation(ctx context.Context, tx *generated.Tx, task *generated.DirectUploadTask, status string) (*generated.DirectUploadTask, error) {
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(task.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	if task.ReservedBytes > bucket.Reserved {
		return nil, domain.Wrap(domain.KindInternal, "上传任务容量预留记录不一致", nil)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(-task.ReservedBytes).Exec(ctx); err != nil {
		return nil, mapEntError(err)
	}
	updated, err := tx.DirectUploadTask.UpdateOne(task).SetStatus(status).SetReservedBytes(0).
		SetUploadURL("").SetLeaseToken("").ClearLeaseUntil().ClearCleanupArtifacts().SetRetryable(false).Save(ctx)
	return updated, mapEntError(err)
}

func mapDirectUploadTask(task *generated.DirectUploadTask) domain.DirectUploadTask {
	return domain.DirectUploadTask{ID: task.ID, UserID: task.UserID, BucketID: task.BucketID, Status: task.Status,
		ImageID: valueOrZero(task.ImageID), ClientID: task.ClientID, FolderID: task.FolderID,
		APIToken: task.APIToken, Tags: task.Tags, CleanupArtifacts: task.CleanupArtifacts,
		ObjectKey: task.ObjectKey, Filename: task.Filename, MimeType: task.MimeType, DeclaredSize: task.DeclaredSize,
		Checksum: task.Checksum, ReservedBytes: task.ReservedBytes, ProviderUploadID: task.ProviderUploadID,
		UploadURL: task.UploadURL, ExpiresAt: task.ExpiresAt, Attempts: task.Attempts, LeaseToken: task.LeaseToken,
		LeaseUntil: task.LeaseUntil, ErrorCode: task.ErrorCode, Retryable: task.Retryable, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt}
}

func valueOrZero(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}
