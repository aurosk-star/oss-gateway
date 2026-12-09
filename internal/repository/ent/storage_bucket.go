package ent

import (
	"context"
	"slices"

	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/directuploadtask"
	"oneimg/ent/image"
	"oneimg/ent/imagereplica"
	"oneimg/ent/localupload"
	"oneimg/ent/privatefile"
	"oneimg/ent/replicatask"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/ent/s3bucket"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type storageBucketRepository struct{ client *generated.Client }

func NewStorageBucketRepository(client *generated.Client) repository.StorageBucketRepository {
	return &storageBucketRepository{client: client}
}

func (r *storageBucketRepository) List(ctx context.Context) ([]domain.StorageBucket, error) {
	rows, err := r.client.StorageBucket.Query().Order(generated.Asc(storagebucket.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.StorageBucket, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapStorageBucket(row))
	}
	return result, nil
}

func (r *storageBucketRepository) Get(ctx context.Context, id int) (domain.StorageBucket, error) {
	row, err := r.client.StorageBucket.Get(ctx, id)
	return mapStorageBucket(row), mapEntError(err)
}

func (r *storageBucketRepository) Create(ctx context.Context, bucket domain.StorageBucket) (domain.StorageBucket, error) {
	row, err := r.client.StorageBucket.Create().SetName(bucket.Name).SetType(bucket.Type).
		SetCapacity(bucket.Capacity).SetConfigCiphertext(bucket.ConfigCiphertext).
		SetPublicBaseURL(bucket.PublicBaseURL).Save(ctx)
	if err != nil {
		return domain.StorageBucket{}, mapEntError(err)
	}
	return mapStorageBucket(row), nil
}

func (r *storageBucketRepository) Update(ctx context.Context, id int, bucket domain.StorageBucket, destinationChanged bool) (domain.StorageBucket, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.StorageBucket{}, mapEntError(err)
	}
	defer tx.Rollback()
	current, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(id)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.StorageBucket{}, mapEntError(err)
	}
	if bucket.Capacity > 0 && (bucket.Capacity < current.Usage || bucket.Capacity-current.Usage < current.Reserved) {
		return domain.StorageBucket{}, domain.Wrap(domain.KindConflict, "容量不能低于当前用量与预留容量", nil)
	}
	if !bucket.UpdatedAt.IsZero() && !bucket.UpdatedAt.Equal(current.UpdatedAt) {
		return domain.StorageBucket{}, domain.Wrap(domain.KindConflict, "存储源已更新，请重新加载后保存", nil)
	}
	if destinationChanged && (current.Usage > 0 || current.Reserved > 0) {
		return domain.StorageBucket{}, domain.Wrap(domain.KindConflict, "存储源仍有对象或预留，无法更改存储位置", nil)
	}
	row, err := tx.StorageBucket.UpdateOne(current).SetName(bucket.Name).
		SetCapacity(bucket.Capacity).SetConfigCiphertext(bucket.ConfigCiphertext).
		SetPublicBaseURL(bucket.PublicBaseURL).Save(ctx)
	if err != nil {
		return domain.StorageBucket{}, mapEntError(err)
	}
	return mapStorageBucket(row), mapEntError(tx.Commit())
}

func (r *storageBucketRepository) SetDisabled(ctx context.Context, id int, disabled bool) error {
	return mapEntError(r.client.StorageBucket.UpdateOneID(id).SetDisabled(disabled).Exec(ctx))
}

func (r *storageBucketRepository) Delete(ctx context.Context, id int) error {
	if _, err := NewAuthSettingsRepository(r.client).Get(ctx); err != nil {
		return err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if id == settings.DefaultStorageID || id == settings.GuestStorageID {
		return domain.Wrap(domain.KindConflict, "存储源仍设为站点或游客默认", nil)
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(id)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	bound, err := tx.S3Bucket.Query().Where(s3bucket.StorageBucketIDEQ(id)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bound {
		return domain.Wrap(domain.KindConflict, "存储源仍绑定 S3 桶", nil)
	}
	imageCount, err := tx.Image.Query().Where(image.BucketIDEQ(id)).Count(ctx)
	if err != nil {
		return mapEntError(err)
	}
	replicaCount, err := tx.ImageReplica.Query().Where(imagereplica.BucketIDEQ(id)).Count(ctx)
	if err != nil {
		return mapEntError(err)
	}
	taskCount, err := tx.ReplicaTask.Query().Where(replicatask.BucketIDEQ(id)).Count(ctx)
	if err != nil {
		return mapEntError(err)
	}
	directCount, err := tx.DirectUploadTask.Query().Where(directuploadtask.BucketIDEQ(id)).Count(ctx)
	if err != nil {
		return mapEntError(err)
	}
	pending, err := tx.LocalUpload.Query().Where(localupload.BucketIDEQ(id)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	files, err := tx.PrivateFile.Query().Where(privatefile.BucketIDEQ(id)).Exist(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bucket.Usage > 0 || bucket.Reserved > 0 || pending || files || imageCount+replicaCount+taskCount+directCount > 0 {
		return domain.Wrap(domain.KindConflict, "存储源仍被图片、文件或后台任务使用", nil)
	}
	policies, err := tx.RoleStoragePolicy.Query().All(ctx)
	if err != nil {
		return mapEntError(err)
	}
	for _, policy := range policies {
		for _, bucketID := range policy.BucketIds {
			if bucketID == id {
				return domain.Wrap(domain.KindConflict, "存储源仍分配给角色", nil)
			}
		}
	}
	users, err := tx.User.Query().Select(user.FieldID, user.FieldBucketPermissions).All(ctx)
	if err != nil {
		return mapEntError(err)
	}
	for _, userRow := range users {
		for _, bucketID := range userRow.BucketPermissions {
			if bucketID == id {
				return domain.Wrap(domain.KindConflict, "存储源仍分配给用户", nil)
			}
		}
	}
	if bucket.ID == domain.LocalBucketID {
		return domain.Wrap(domain.KindForbidden, "默认存储不可删除", nil)
	}
	if err := tx.StorageBucket.DeleteOne(bucket).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *storageBucketRepository) RolePolicies(ctx context.Context) ([]domain.RoleStoragePolicy, error) {
	rows, err := r.client.RoleStoragePolicy.Query().Order(generated.Asc(rolestoragepolicy.FieldRole)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	byRole := make(map[int]domain.RoleStoragePolicy, len(rows))
	for _, row := range rows {
		byRole[row.Role] = domain.RoleStoragePolicy{Role: row.Role, Mode: row.Mode, BucketIDs: row.BucketIds, UpdatedAt: row.UpdatedAt}
	}
	result := make([]domain.RoleStoragePolicy, 0, 3)
	for _, role := range []int{domain.RoleAdmin, domain.RoleUser, domain.RoleGuest} {
		policy, ok := byRole[role]
		if !ok {
			policy = domain.RoleStoragePolicy{Role: role, Mode: "legacy", BucketIDs: []int{}}
		}
		result = append(result, policy)
	}
	return result, nil
}

func (r *storageBucketRepository) SaveRolePolicy(ctx context.Context, policy domain.RoleStoragePolicy) error {
	if _, err := NewAuthSettingsRepository(r.client).Get(ctx); err != nil {
		return err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	settings, err := tx.AuthSetting.Query().Where(authsetting.IDEQ(1)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if policy.Mode == string(domain.RoleStorageLegacy) {
		if _, err := tx.RoleStoragePolicy.Delete().Where(rolestoragepolicy.RoleEQ(policy.Role)).Exec(ctx); err != nil {
			return mapEntError(err)
		}
		return mapEntError(tx.Commit())
	}
	current, err := tx.RoleStoragePolicy.Query().Where(rolestoragepolicy.RoleEQ(policy.Role)).Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return mapEntError(err)
	}

	ids := append([]int{}, policy.BucketIDs...)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 0 {
		buckets, err := tx.StorageBucket.Query().Where(storagebucket.IDIn(ids...)).Order(generated.Asc(storagebucket.FieldID)).ForUpdate().All(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if len(ids) != len(buckets) {
			return domain.Wrap(domain.KindValidation, "包含不存在的存储源", nil)
		}
		for _, bucket := range buckets {
			if settings.MultiStorageSync && bucket.Type == "default" {
				return domain.Wrap(domain.KindValidation, "多存储模式请仅选择远端同步源", nil)
			}
			if bucket.Disabled && (current == nil || current.Mode != string(domain.RoleStorageCustom) || !slices.Contains(current.BucketIds, bucket.ID)) {
				return domain.Wrap(domain.KindValidation, "不能新选择已停用的存储源", nil)
			}
		}
	}
	if current == nil {
		err = tx.RoleStoragePolicy.Create().SetRole(policy.Role).SetMode(policy.Mode).SetBucketIds(ids).Exec(ctx)
	} else {
		err = tx.RoleStoragePolicy.UpdateOne(current).SetMode(policy.Mode).SetBucketIds(ids).Exec(ctx)
	}
	if err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func mapStorageBucket(row *generated.StorageBucket) domain.StorageBucket {
	if row == nil {
		return domain.StorageBucket{}
	}
	return domain.StorageBucket{ID: row.ID, Name: row.Name, Type: row.Type, Disabled: row.Disabled, Capacity: row.Capacity, Usage: row.Usage, Reserved: row.Reserved, PublicBaseURL: row.PublicBaseURL, ConfigCiphertext: row.ConfigCiphertext, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

var _ repository.StorageBucketRepository = (*storageBucketRepository)(nil)
