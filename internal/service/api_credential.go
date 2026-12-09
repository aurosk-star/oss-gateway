package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const (
	// apiCredentialRawPrefix identifies OneImg API credentials and keeps them
	// distinguishable from session tokens and other secrets.
	apiCredentialRawPrefix = "oi_"
	// apiCredentialRawLength is the prefix plus the 43-character unpadded
	// base64url encoding of 32 random bytes.
	apiCredentialRawLength = 46
	// apiCredentialHashBytes is the entropy of the generated credential.
	apiCredentialHashBytes = 32
	// apiCredentialScopes is the fixed, comma-separated scope set granted to
	// API credentials.
	apiCredentialScopes = "image:read,upload:write,image:delete"
)

// APICredentialService issues, re-configures and validates the site-wide API
// credential. Issuance validates the browser session in the repository
// transaction that rotates the credential.
type APICredentialService struct {
	repo     repository.APICredentialRepository
	users    repository.UserRepository
	settings repository.AuthSettingsRepository
	now      func() time.Time
}

// NewAPICredentialService constructs the service with the persistence port and
// the clock used for expiry calculations and validation.
func NewAPICredentialService(repo repository.APICredentialRepository, users repository.UserRepository, settings repository.AuthSettingsRepository, now func() time.Time) *APICredentialService {
	return &APICredentialService{repo: repo, users: users, settings: settings, now: now}
}

func (s *APICredentialService) LegacyAllowed(ctx context.Context) (bool, error) {
	exists, err := s.repo.Exists(ctx)
	return !exists, err
}

func (s *APICredentialService) Authenticate(ctx context.Context, raw, scope string) (domain.Principal, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return domain.Principal{}, err
	}
	if !settings.StartAPI {
		return domain.Principal{}, apiCredentialUnauthorized()
	}
	credential, err := s.Validate(ctx, raw)
	if err != nil {
		return domain.Principal{}, err
	}
	if scope == "" || !strings.Contains(","+credential.Scopes+",", ","+scope+",") {
		return domain.Principal{}, domain.Wrap(domain.KindForbidden, "API 凭据无此操作权限", nil)
	}
	owner, err := s.users.FindByID(ctx, credential.OwnerID)
	if domain.IsKind(err, domain.KindNotFound) {
		return domain.Principal{}, apiCredentialUnauthorized()
	}
	if err != nil {
		return domain.Principal{}, err
	}
	return domain.Principal{UserID: owner.ID, Username: owner.Username, Role: domain.RoleUser, APIToken: true, PermissionCodes: strings.Split(credential.Scopes, ",")}, nil
}

// Issue generates a new raw API credential, stores only its SHA256 digest, and
// returns the raw value exactly once. The previous credential for the owner is
// invalidated by the repository.
func (s *APICredentialService) Issue(ctx context.Context, ownerID int, sessionHash, spec string) (raw string, meta domain.APICredential, err error) {
	expiry, err := domain.ParseAPICredentialExpiry(spec)
	if err != nil {
		return "", domain.APICredential{}, err
	}

	buf := make([]byte, apiCredentialHashBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", domain.APICredential{}, domain.Wrap(domain.KindInternal, "API 凭据生成失败", err)
	}
	raw = apiCredentialRawPrefix + base64.RawURLEncoding.EncodeToString(buf)

	now := s.now()
	meta = domain.APICredential{
		OwnerID:    ownerID,
		TokenHash:  apiCredentialHash(raw),
		Scopes:     apiCredentialScopes,
		ExpirySpec: expiry.Spec,
	}
	if !expiry.Never {
		expiresAt := now.Add(expiry.Duration)
		meta.ExpiresAt = &expiresAt
	}
	if err := s.repo.Rotate(ctx, meta, sessionHash, now); err != nil {
		return "", domain.APICredential{}, err
	}
	return raw, meta, nil
}

// UpdateExpiry re-configures the expiry of the owner's active credential
// without rotating the token. A permanent expiry is stored as a nil ExpiresAt.
func (s *APICredentialService) UpdateExpiry(ctx context.Context, ownerID int, spec string) (domain.APICredential, error) {
	expiry, err := domain.ParseAPICredentialExpiry(spec)
	if err != nil {
		return domain.APICredential{}, err
	}

	now := s.now()
	var expiresAt *time.Time
	if !expiry.Never {
		t := now.Add(expiry.Duration)
		expiresAt = &t
	}
	return s.repo.UpdateExpiry(ctx, ownerID, expiresAt, expiry.Spec, now)
}

// Validate resolves a raw credential to its stored metadata. Malformed tokens,
// unknown hashes and expired credentials are all rejected as unauthorized so
// callers cannot distinguish a missing token from a revoked one. Persistence
// failures other than not-found are returned unchanged.
func (s *APICredentialService) Validate(ctx context.Context, raw string) (domain.APICredential, error) {
	if len(raw) != apiCredentialRawLength || !strings.HasPrefix(raw, apiCredentialRawPrefix) {
		return domain.APICredential{}, apiCredentialUnauthorized()
	}

	meta, err := s.repo.FindByHash(ctx, apiCredentialHash(raw))
	if err != nil {
		if domain.IsKind(err, domain.KindNotFound) {
			return domain.APICredential{}, apiCredentialUnauthorized()
		}
		return domain.APICredential{}, err
	}
	if meta.ExpiresAt != nil && !meta.ExpiresAt.After(s.now()) {
		return domain.APICredential{}, apiCredentialUnauthorized()
	}
	return meta, nil
}

// apiCredentialHash returns the lowercase hex SHA256 digest stored for raw.
func apiCredentialHash(raw string) string {
	digest := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(digest[:])
}

func apiCredentialUnauthorized() error {
	return domain.Wrap(domain.KindUnauthorized, "API 凭据无效或已过期", nil)
}
