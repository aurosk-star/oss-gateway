package ent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	generated "oneimg/ent"
	"oneimg/ent/folder"
	"oneimg/ent/guestidentity"
	"oneimg/ent/image"
	"oneimg/ent/imagereplica"
	"oneimg/ent/localupload"
	"oneimg/ent/replicatask"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type localImages struct{ client *generated.Client }

func NewLocalImages(client *generated.Client) repository.LocalImages {
	return &localImages{client: client}
}

func EnsureLocalBucket(ctx context.Context, client *generated.Client) error {
	if exists, err := client.StorageBucket.Query().Where(storagebucket.IDEQ(domain.LocalBucketID)).Exist(ctx); err != nil || exists {
		return mapEntError(err)
	}
	_, err := client.StorageBucket.Create().SetID(domain.LocalBucketID).SetName("本地存储").SetType("default").Save(ctx)
	if generated.IsConstraintError(err) {
		if exists, lookupErr := client.StorageBucket.Query().Where(storagebucket.IDEQ(domain.LocalBucketID)).Exist(ctx); lookupErr == nil && exists {
			return nil
		}
	}
	return mapEntError(err)
}

func (r *localImages) Buckets(ctx context.Context) ([]domain.LocalBucket, error) {
	rows, err := r.client.StorageBucket.Query().Order(generated.Asc(storagebucket.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.LocalBucket, 0, len(rows))
	for _, row := range rows {
		result = append(result, domain.LocalBucket{ID: row.ID, Name: row.Name, Type: row.Type, Disabled: row.Disabled})
	}
	return result, nil
}

func (r *localImages) Tags(ctx context.Context) ([]repository.UploadTag, error) {
	var tags []repository.UploadTag
	err := r.client.Tag.Query().Select("id", "name").Scan(ctx, &tags)
	if tags == nil {
		tags = []repository.UploadTag{}
	}
	return tags, mapEntError(err)
}

func (r *localImages) ValidateFolder(ctx context.Context, ownerID, folderID int) error {
	return validateLocalFolder(ctx, r.client.Folder, ownerID, folderID, false)
}

func validateLocalFolder(ctx context.Context, folders *generated.FolderClient, ownerID, folderID int, lock bool) error {
	if folderID == 0 {
		return nil
	}
	if ownerID <= 0 {
		return domain.Wrap(domain.KindForbidden, "游客不可使用文件夹", nil)
	}
	query := folders.Query().Where(folder.IDEQ(folderID), folder.UserIDEQ(ownerID), folder.DeletedAtIsNil(), folder.DeletingEQ(false))
	if lock {
		query.ForUpdate()
	}
	_, err := query.Only(ctx)
	if generated.IsNotFound(err) {
		return domain.Wrap(domain.KindNotFound, "文件夹不存在", err)
	}
	return mapEntError(err)
}

func (r *localImages) Publish(ctx context.Context, uploadID string, actor domain.Principal, file domain.LocalImage, tags []int) (domain.LocalImage, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	defer tx.Rollback()
	upload, err := tx.LocalUpload.Query().Where(localupload.IDEQ(uploadID), localupload.ExpiredEQ(false)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.LocalImage{}, domain.Wrap(domain.KindUnavailable, "上传已超时，请重试", err)
	}
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	if !upload.ExpiresAt.After(time.Now()) || upload.ObjectKey != file.Key || upload.ThumbnailKey != file.ThumbnailKey || (upload.BucketID != file.BucketID && uploadReservation(upload) > 0) {
		return domain.LocalImage{}, domain.Wrap(domain.KindUnavailable, "上传已超时，请重试", nil)
	}
	settings, err := tx.AuthSetting.Get(ctx, 1)
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	if err := lockOwnerQuota(ctx, tx, actor, settings, file.Size); err != nil {
		return domain.LocalImage{}, err
	}

	if err := validateLocalFolder(ctx, tx.Folder, actor.UserID, file.FolderID, true); err != nil {
		return domain.LocalImage{}, err
	}

	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(file.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	if bucket.Disabled {
		return domain.LocalImage{}, domain.Wrap(domain.KindForbidden, "存储源不可用", nil)
	}
	originalSize, thumbnailSize := file.Size, file.ThumbnailSize
	if bucket.Type != "default" {
		role, grants, policy, err := actorStoragePolicy(ctx, tx.Client(), actor)
		if err != nil {
			return domain.LocalImage{}, err
		}
		if settings.MultiStorageSync || !domain.StoragePoolAllows(role, grants, mapAuthSettings(settings), policy, mapStorageBucket(bucket), false) {
			return domain.LocalImage{}, domain.Wrap(domain.KindForbidden, "存储源不可用", nil)
		}
		originalSize, thumbnailSize = upload.OriginalBytes, upload.ThumbnailBytes
		if originalSize <= 0 || uploadReservation(upload) > bucket.Reserved {
			return domain.LocalImage{}, domain.Wrap(domain.KindConflict, "上传容量预留已变化", nil)
		}
		bucket.Reserved -= uploadReservation(upload)
	}
	size := originalSize + thumbnailSize
	if !replicaFits(bucket, size) {
		return domain.LocalImage{}, domain.Wrap(domain.KindForbidden, "存储源容量不足", repository.ErrImageQuota)
	}
	row, err := tx.Image.Create().
		SetObjectKey(file.Key).SetThumbnailKey(file.ThumbnailKey).SetFilename(file.Filename).
		SetMimeType(file.MIME).SetThumbnailMime(file.ThumbnailMIME).SetWidth(file.Width).SetHeight(file.Height).
		SetFileSize(file.Size).SetThumbnailSize(file.ThumbnailSize).
		SetUserID(file.OwnerID).SetBucketID(file.BucketID).SetFolderID(file.FolderID).
		SetMd5(file.MD5).SetUUID(file.OwnerName).SetURL(file.URL).SetThumbnail(file.ThumbnailURL).
		SetCreatedAt(file.CreatedAt).AddTagIDs(tags...).Save(ctx)
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	err = tx.ImageReplica.Create().SetImageID(row.ID).SetBucketID(row.BucketID).
		SetURL(row.URL).SetThumbnail(row.Thumbnail).SetObjectKey(row.ObjectKey).SetThumbnailKey(row.ThumbnailKey).
		SetFileSize(originalSize).SetThumbnailSize(thumbnailSize).
		SetMetadata(replicaMetadataPayload(ReplicaMetadata(upload.Metadata, false), ReplicaMetadata(upload.Metadata, true))).Exec(ctx)
	if err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddUsage(size).SetReserved(bucket.Reserved).Exec(ctx); err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	syncTargets := 0
	if settings.MultiStorageSync {
		syncTargets, err = enqueueImageCopies(ctx, tx, row, actor, settings)
		if err != nil {
			return domain.LocalImage{}, err
		}
	}
	if err := tx.LocalUpload.DeleteOne(upload).Exec(ctx); err != nil {
		return domain.LocalImage{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		// A server-side commit rejection is definitive. A lost connection may
		// conceal a successful commit, so the caller verifies publication.
		var serverError *pgconn.PgError
		if errors.As(err, &serverError) {
			return domain.LocalImage{}, mapEntError(err)
		}
		return domain.LocalImage{}, domain.Wrap(domain.KindInternal, "无法确认图片发布结果", errors.Join(repository.ErrImageCommitUncertain, err))
	}
	published := mapLocalImage(row)
	published.SyncTargets = syncTargets
	published.StorageType = bucket.Type
	return published, nil
}

func enqueueImageCopies(ctx context.Context, tx *generated.Tx, row *generated.Image, actor domain.Principal, settings *generated.AuthSetting) (int, error) {
	targets, err := imageCopyTargets(ctx, tx.Client(), actor, mapAuthSettings(settings), true)
	if err != nil {
		return 0, err
	}
	for _, target := range targets {
		if err := enqueueImageOperation(ctx, tx, row.ID, target.ID, domain.ReplicaTaskCopy); err != nil {
			return 0, err
		}
	}
	return len(targets), nil
}

func imageCopyTargets(ctx context.Context, client *generated.Client, actor domain.Principal, cfg domain.AuthSettings, lock bool) ([]*generated.StorageBucket, error) {
	role, grants, policy, err := actorStoragePolicy(ctx, client, actor)
	if err != nil {
		return nil, err
	}
	candidates := append([]int(nil), grants...)
	if role == domain.RoleGuest {
		candidates = append(candidates, cfg.EffectiveGuestStorageID())
	}
	if policy.Mode == string(domain.RoleStorageCustom) {
		candidates = append(candidates, policy.BucketIDs...)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	query := client.StorageBucket.Query().Where(storagebucket.IDIn(candidates...), storagebucket.DisabledEQ(false),
		storagebucket.TypeIn("s3", "r2", "webdav", "ftp", "telegram")).
		Order(generated.Asc(storagebucket.FieldID))
	if lock {
		query.ForUpdate()
	}
	targets, err := query.All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	allowed := targets[:0]
	for _, target := range targets {
		if domain.StoragePoolAllows(role, grants, cfg, policy, mapStorageBucket(target), false) {
			allowed = append(allowed, target)
		}
	}
	return allowed, nil
}

func actorStoragePolicy(ctx context.Context, client *generated.Client, actor domain.Principal) (int, []int, domain.RoleStoragePolicy, error) {
	role := actor.Role
	var grants []int
	if role != domain.RoleGuest {
		owner, err := client.User.Get(ctx, actor.UserID)
		if err != nil {
			return 0, nil, domain.RoleStoragePolicy{}, mapEntError(err)
		}
		role = owner.Role
		grants = owner.BucketPermissions
	}
	var policy domain.RoleStoragePolicy
	assignment, err := client.RoleStoragePolicy.Query().Where(rolestoragepolicy.RoleEQ(role)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return 0, nil, domain.RoleStoragePolicy{}, mapEntError(err)
	}
	if assignment != nil {
		policy = domain.RoleStoragePolicy{Role: role, Mode: assignment.Mode, BucketIDs: assignment.BucketIds}
	}
	return role, grants, policy, nil
}

func enqueueImageOperation(ctx context.Context, tx *generated.Tx, imageID, bucketID int, operation string) error {
	key := fmt.Sprintf("%s:%d:%d", operation, imageID, bucketID)
	exists, err := tx.ReplicaTask.Query().Where(replicatask.IdempotencyKeyEQ(key)).Exist(ctx)
	if err != nil || exists {
		return mapEntError(err)
	}
	return mapEntError(tx.ReplicaTask.Create().SetImageID(imageID).SetBucketID(bucketID).
		SetOperation(operation).SetIdempotencyKey(key).Exec(ctx))
}

func lockOwnerQuota(ctx context.Context, tx *generated.Tx, actor domain.Principal, settings *generated.AuthSetting, size int64) error {
	if actor.Role == domain.RoleGuest {
		exists, err := tx.GuestIdentity.Query().Where(guestidentity.IDEQ(-actor.UserID), guestidentity.OwnerKeyEQ(actor.Username)).Exist(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if actor.UserID >= 0 || !exists || !settings.Tourist {
			return domain.Wrap(domain.KindForbidden, "游客身份无效", nil)
		}
		return nil
	}
	owner, err := tx.User.Query().Where(user.IDEQ(actor.UserID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return domain.Wrap(domain.KindUnauthorized, "用户不存在", err)
	}
	if err != nil {
		return mapEntError(err)
	}
	if owner.Role == domain.RoleAdmin && !actor.APIToken {
		return nil
	}
	return checkDirectOwnerQuota(ctx, tx, owner, settings, size, "", actor.APIToken)
}

func (r *localImages) FindByID(ctx context.Context, id int) (domain.LocalImage, error) {
	row, err := r.client.Image.Get(ctx, id)
	return mapLocalImage(row), mapEntError(err)
}

func (r *localImages) FindByPath(ctx context.Context, path string) (domain.LocalImage, error) {
	row, err := r.client.Image.Query().Where(image.Or(image.URLEQ(path), image.ThumbnailEQ(path))).Only(ctx)
	return mapLocalImage(row), mapEntError(err)
}

func (r *localImages) BeginDeletion(ctx context.Context, id int) (domain.LocalImageDeletion, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.LocalImageDeletion{}, mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.Image.Query().Where(image.IDEQ(id)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.LocalImageDeletion{}, mapEntError(err)
	}
	replicas, err := row.QueryReplicas().All(ctx)
	if err != nil {
		return domain.LocalImageDeletion{}, domain.Wrap(domain.KindInternal, "图片副本记录不可用", err)
	}
	var canonical *generated.ImageReplica
	for _, replica := range replicas {
		if replica.BucketID == row.BucketID {
			canonical = replica
			break
		}
	}
	if canonical == nil {
		return domain.LocalImageDeletion{}, domain.Wrap(domain.KindInternal, "图片副本记录不可用", nil)
	}
	bucket, err := tx.StorageBucket.Get(ctx, row.BucketID)
	if err != nil {
		return domain.LocalImageDeletion{}, mapEntError(err)
	}
	remoteCanonical := bucket.Type != "default"
	if !row.Deleting {
		if err := tx.Image.UpdateOne(row).SetDeleting(true).Exec(ctx); err != nil {
			return domain.LocalImageDeletion{}, mapEntError(err)
		}
		row.Deleting = true
	}
	if err := tx.ReplicaTask.Update().Where(replicatask.ImageIDEQ(id), replicatask.OperationEQ(domain.ReplicaTaskCopy),
		replicatask.StatusIn(domain.ReplicaPending, domain.ReplicaRunning)).
		SetStatus(domain.ReplicaCanceled).SetLeaseToken("").ClearLeaseUntil().Exec(ctx); err != nil {
		return domain.LocalImageDeletion{}, mapEntError(err)
	}
	for _, replica := range replicas {
		if replica.Status == domain.ReplicaDeleted {
			continue
		}
		if err := tx.ImageReplica.UpdateOne(replica).SetStatus(domain.ReplicaDeleting).Exec(ctx); err != nil {
			return domain.LocalImageDeletion{}, mapEntError(err)
		}
		if replica.ID != canonical.ID || remoteCanonical {
			if err := enqueueImageOperation(ctx, tx, id, replica.BucketID, domain.ReplicaTaskDelete); err != nil {
				return domain.LocalImageDeletion{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.LocalImageDeletion{}, mapEntError(err)
	}
	return domain.LocalImageDeletion{
		Image: mapLocalImage(row), ReplicaID: canonical.ID, RemoteCanonical: remoteCanonical,
		OriginalDeleted: canonical.OriginalDeleted, ThumbnailDeleted: canonical.ThumbnailDeleted,
	}, nil
}

func (r *localImages) MarkArtifactDeleted(ctx context.Context, replicaID int, thumbnail bool) error {
	update := r.client.ImageReplica.Update().Where(imagereplica.IDEQ(replicaID))
	if thumbnail {
		update.SetThumbnailDeleted(true)
	} else {
		update.SetOriginalDeleted(true)
	}
	_, err := update.Save(ctx)
	return mapEntError(err)
}

func (r *localImages) FinishDeletion(ctx context.Context, id int) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.Image.Query().Where(image.IDEQ(id)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return mapEntError(err)
	}
	replica, err := row.QueryReplicas().Where(imagereplica.BucketIDEQ(row.BucketID)).Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if !row.Deleting || !replica.OriginalDeleted || !replica.ThumbnailDeleted {
		return domain.Wrap(domain.KindConflict, "图片仍在删除中", nil)
	}
	if err := markReplicaDeleted(ctx, tx, replica); err != nil {
		return err
	}
	if err := finishImageDeletionTx(ctx, tx, row); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func mapLocalImage(row *generated.Image) domain.LocalImage {
	if row == nil {
		return domain.LocalImage{}
	}
	return domain.LocalImage{
		ID: row.ID, OwnerID: row.UserID, BucketID: row.BucketID, FolderID: row.FolderID,
		Filename: row.Filename, MIME: row.MimeType, ThumbnailMIME: row.ThumbnailMime,
		Key: row.ObjectKey, ThumbnailKey: row.ThumbnailKey, URL: row.URL, ThumbnailURL: row.Thumbnail,
		Size: row.FileSize, ThumbnailSize: row.ThumbnailSize, Width: row.Width, Height: row.Height,
		MD5: row.Md5, OwnerName: row.UUID, CreatedAt: row.CreatedAt, Deleting: row.Deleting,
	}
}
