package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3credential"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type s3Credentials struct{ client *generated.Client }

func NewS3Credentials(client *generated.Client) repository.S3Credentials {
	return &s3Credentials{client: client}
}

func (r *s3Credentials) Create(ctx context.Context, credential repository.S3CredentialRecord, replaceID int) (domain.S3Credential, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.S3Credential{}, mapEntError(err)
	}
	defer tx.Rollback()
	owner, err := tx.User.Query().Where(user.IDEQ(credential.OwnerID)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.S3Credential{}, mapEntError(err)
	}
	if !s3OwnerPrincipal(owner).CanManagePermission(domain.PermissionSettingAPI) {
		return domain.S3Credential{}, domain.Wrap(domain.KindForbidden, "无权签发 S3 凭据", nil)
	}
	if err := checkCredentialBucket(ctx, tx.Client(), credential.OwnerID, credential.BucketID); err != nil {
		return domain.S3Credential{}, err
	}
	byOwner := s3credential.OwnerIDEQ(credential.OwnerID)
	byBucket := s3credential.BucketIDEQ(credential.BucketID)
	// The owner lock serializes creation and rotation, including the first key.
	latestID, err := tx.S3Credential.Query().Where(byOwner, byBucket).Order(generated.Desc(s3credential.FieldID)).FirstID(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return domain.S3Credential{}, mapEntError(err)
	}
	if latestID != replaceID {
		if replaceID == 0 {
			return domain.S3Credential{}, domain.Wrap(domain.KindConflict, "此桶已有 S3 凭据，请使用轮转。", nil)
		}
		return domain.S3Credential{}, domain.Wrap(domain.KindConflict, "S3 凭据已更新，请确认当前凭据后再轮转。", nil)
	}
	if replaceID != 0 {
		if _, err := tx.S3Credential.Update().Where(byOwner, byBucket, s3credential.RevokedEQ(false)).SetRevoked(true).Save(ctx); err != nil {
			return domain.S3Credential{}, mapEntError(err)
		}
	}
	row, err := tx.S3Credential.Create().SetOwnerID(credential.OwnerID).SetBucketID(credential.BucketID).
		SetLabel(credential.Label).SetAccessKey(credential.AccessKey).SetSecretCiphertext(credential.SecretCiphertext).
		SetAllowRead(credential.Read).SetAllowWrite(credential.Write).SetAllowDelete(credential.Delete).
		SetNillableExpiresAt(credential.ExpiresAt).SetCreatedAt(credential.CreatedAt).Save(ctx)
	if err != nil {
		return domain.S3Credential{}, mapEntError(err)
	}
	return mapS3Credential(row), mapEntError(tx.Commit())
}

func (r *s3Credentials) Lookup(ctx context.Context, accessKey string) (repository.S3CredentialRecord, error) {
	row, err := r.client.S3Credential.Query().Where(s3credential.AccessKeyEQ(accessKey), s3credential.RevokedEQ(false)).Only(ctx)
	if err != nil {
		return repository.S3CredentialRecord{}, mapEntError(err)
	}
	if err := checkCredentialBucket(ctx, r.client, row.OwnerID, row.BucketID); err != nil {
		if err == domain.ErrS3NoSuchBucket {
			err = domain.Wrap(domain.KindNotFound, "S3 桶不可用", err)
		}
		return repository.S3CredentialRecord{}, err
	}
	return repository.S3CredentialRecord{S3Credential: mapS3Credential(row), SecretCiphertext: row.SecretCiphertext}, nil
}

func checkCredentialBucket(ctx context.Context, client *generated.Client, ownerID, id int) error {
	bucket, err := client.S3Bucket.Query().Where(s3bucket.IDEQ(id), s3bucket.OwnerIDEQ(ownerID), s3bucket.EnabledEQ(true)).Only(ctx)
	if generated.IsNotFound(err) {
		return domain.ErrS3NoSuchBucket
	}
	if err != nil {
		return mapEntError(err)
	}
	return checkS3BucketAccess(ctx, client, ownerID, bucket.StorageBucketID)
}

func (r *s3Credentials) List(ctx context.Context, ownerID int) ([]domain.S3Credential, error) {
	rows, err := r.client.S3Credential.Query().Where(s3credential.OwnerIDEQ(ownerID)).
		Order(generated.Desc(s3credential.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.S3Credential, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapS3Credential(row))
	}
	return result, nil
}

func (r *s3Credentials) Revoke(ctx context.Context, ownerID, id int) error {
	return mapEntError(r.client.S3Credential.UpdateOneID(id).Where(s3credential.OwnerIDEQ(ownerID)).SetRevoked(true).Exec(ctx))
}

func mapS3Credential(row *generated.S3Credential) domain.S3Credential {
	return domain.S3Credential{
		ID: row.ID, OwnerID: row.OwnerID, BucketID: row.BucketID, Label: row.Label, AccessKey: row.AccessKey,
		Read: row.AllowRead, Write: row.AllowWrite, Delete: row.AllowDelete, ExpiresAt: row.ExpiresAt,
		Revoked: row.Revoked, CreatedAt: row.CreatedAt,
	}
}
