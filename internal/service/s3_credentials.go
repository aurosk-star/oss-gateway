package service

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type S3Credentials struct {
	repo   repository.S3Credentials
	cipher SecretCipher
	now    func() time.Time
}

func NewS3Credentials(repo repository.S3Credentials, cipher SecretCipher, now func() time.Time) *S3Credentials {
	return &S3Credentials{repo: repo, cipher: cipher, now: now}
}

func (s *S3Credentials) Issue(ctx context.Context, ownerID, bucketID int, label string, read, write, delete bool, expiresAt *time.Time, replaceID int) (domain.S3Credential, error) {
	label = strings.TrimSpace(label)
	if ownerID <= 0 || bucketID <= 0 || replaceID < 0 || label == "" || len(label) > 100 || !utf8.ValidString(label) ||
		strings.ContainsFunc(label, unicode.IsControl) || !(read || write || delete) {
		return domain.S3Credential{}, domain.Wrap(domain.KindValidation, "S3 凭据参数无效", nil)
	}
	now := s.now().UTC()
	if expiresAt != nil && !expiresAt.After(now) {
		return domain.S3Credential{}, domain.Wrap(domain.KindValidation, "S3 凭据有效期须晚于当前时间", nil)
	}
	var keyBytes [12]byte
	var secretBytes [32]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		return domain.S3Credential{}, err
	}
	if _, err := rand.Read(secretBytes[:]); err != nil {
		return domain.S3Credential{}, err
	}
	secret := base64.RawURLEncoding.EncodeToString(secretBytes[:])
	ciphertext, err := s.cipher.Encrypt(secret)
	if err != nil {
		return domain.S3Credential{}, err
	}
	record := repository.S3CredentialRecord{
		S3Credential: domain.S3Credential{
			OwnerID: ownerID, BucketID: bucketID, Label: label,
			AccessKey: "OH" + strings.ToUpper(hex.EncodeToString(keyBytes[:])),
			Read:      read, Write: write, Delete: delete, ExpiresAt: expiresAt, CreatedAt: now,
		},
		SecretCiphertext: ciphertext,
	}
	result, err := s.repo.Create(ctx, record, replaceID)
	if err == nil {
		result.Secret = secret
	}
	return result, err
}

func (s *S3Credentials) Lookup(ctx context.Context, accessKey string) (domain.S3Credential, error) {
	if len(accessKey) != 26 || !strings.HasPrefix(accessKey, "OH") {
		return domain.S3Credential{}, invalidS3Credential()
	}
	record, err := s.repo.Lookup(ctx, accessKey)
	if domain.IsKind(err, domain.KindNotFound) || domain.IsKind(err, domain.KindForbidden) {
		return domain.S3Credential{}, invalidS3Credential()
	}
	if err != nil {
		return domain.S3Credential{}, err
	}
	if record.Revoked || (record.ExpiresAt != nil && !record.ExpiresAt.After(s.now())) {
		return domain.S3Credential{}, invalidS3Credential()
	}
	secret, err := s.cipher.Decrypt(record.SecretCiphertext)
	if err != nil {
		return domain.S3Credential{}, err
	}
	record.Secret = secret
	return record.S3Credential, nil
}

func (s *S3Credentials) List(ctx context.Context, ownerID int) ([]domain.S3Credential, error) {
	return s.repo.List(ctx, ownerID)
}

func (s *S3Credentials) Revoke(ctx context.Context, ownerID, id int) error {
	return s.repo.Revoke(ctx, ownerID, id)
}

func invalidS3Credential() error {
	return domain.Wrap(domain.KindUnauthorized, "S3 凭据无效或已过期", nil)
}
