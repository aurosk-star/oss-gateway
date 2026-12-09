package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"

	"github.com/google/uuid"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const guestIdentityTTL = 365 * 24 * time.Hour

// GuestLoginResult is the outcome of a guest login. LoginResult carries the
// regular session, while the recovery fields describe the browser-scoped
// guest identity that lets the same owner log in again later.
type GuestLoginResult struct {
	LoginResult
	RecoveryToken string
	Recovered     bool
	ExpiresAt     time.Time
}

// GuestAuthService owns browser-scoped guest identities and the guest session
// they authenticate. It keeps guest owners out of the persistent user table.
type GuestAuthService struct {
	repo       repository.GuestIdentityRepository
	sessions   repository.SessionRepository
	settings   repository.AuthSettingsRepository
	tokens     SessionTokenSource
	sessionTTL time.Duration
	now        func() time.Time
}

func NewGuestAuthService(repo repository.GuestIdentityRepository, sessions repository.SessionRepository, settings repository.AuthSettingsRepository, tokens SessionTokenSource, sessionTTL time.Duration, now func() time.Time) *GuestAuthService {
	if now == nil {
		now = time.Now
	}
	return &GuestAuthService{
		repo:       repo,
		sessions:   sessions,
		settings:   settings,
		tokens:     tokens,
		sessionTTL: sessionTTL,
		now:        now,
	}
}

// Login recovers an existing guest identity from a valid recovery cookie or
// creates a new one when the credential is missing or invalid.
func (s *GuestAuthService) Login(ctx context.Context, recovery string) (GuestLoginResult, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return GuestLoginResult{}, err
	}
	if !settings.Tourist {
		return GuestLoginResult{}, domain.Wrap(domain.KindForbidden, "游客登录未启用", nil)
	}

	now := s.now()
	var (
		identity   domain.GuestIdentity
		credential string
		recovered  bool
	)
	if validGuestCredential(recovery) {
		credential = recovery
		identity, err = s.repo.FindActive(ctx, hashGuestCredential(recovery), now)
		switch {
		case err == nil:
			expiresAt := now.Add(guestIdentityTTL)
			if err := s.repo.Extend(ctx, identity.ID, now, expiresAt); err != nil {
				return GuestLoginResult{}, err
			}
			identity.ExpiresAt = expiresAt
			recovered = true
		case domain.IsKind(err, domain.KindNotFound):
			credential = ""
		default:
			return GuestLoginResult{}, err
		}
	}

	if credential == "" {
		credential, err = newGuestCredential()
		if err != nil {
			return GuestLoginResult{}, domain.Wrap(domain.KindInternal, "guest credential generation failed", err)
		}
		ownerUUID, err := uuid.NewRandom()
		if err != nil {
			return GuestLoginResult{}, domain.Wrap(domain.KindInternal, "guest owner generation failed", err)
		}
		identity, err = s.repo.Create(ctx, ownerUUID.String(), hashGuestCredential(credential), now.Add(guestIdentityTTL))
		if err != nil {
			return GuestLoginResult{}, err
		}
		recovered = false
	}

	rawToken, tokenHash, err := s.tokens.Generate()
	if err != nil {
		return GuestLoginResult{}, domain.Wrap(domain.KindInternal, "session token generation failed", err)
	}
	principal := domain.Principal{UserID: -identity.ID, Username: identity.OwnerKey, Role: domain.RoleGuest}
	if err := s.sessions.Create(ctx, repository.CreateSessionParams{
		TokenHash: tokenHash,
		Principal: principal,
		ExpiresAt: now.Add(s.sessionTTL),
	}); err != nil {
		return GuestLoginResult{}, err
	}

	return GuestLoginResult{
		LoginResult: LoginResult{
			Token: rawToken,
			User:  domain.User{ID: principal.UserID, Username: principal.Username, Role: principal.Role},
		},
		RecoveryToken: credential,
		Recovered:     recovered,
		ExpiresAt:     identity.ExpiresAt,
	}, nil
}

// Verify confirms that a guest session is backed by the still-active persisted
// identity referenced by its negative ID and that the recovery cookie belongs
// to the same owner.
func (s *GuestAuthService) Verify(ctx context.Context, principal domain.Principal, recovery string) error {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return err
	}
	if !settings.Tourist {
		return domain.Wrap(domain.KindForbidden, "游客登录未启用", nil)
	}
	if principal.Role != domain.RoleGuest || principal.UserID >= 0 || principal.Username == "" {
		return domain.Wrap(domain.KindUnauthorized, "游客会话无效", nil)
	}
	if !validGuestCredential(recovery) {
		return domain.Wrap(domain.KindUnauthorized, "游客凭证无效", nil)
	}

	identity, err := s.repo.FindActive(ctx, hashGuestCredential(recovery), s.now())
	if domain.IsKind(err, domain.KindNotFound) {
		return domain.Wrap(domain.KindUnauthorized, "游客身份无效或已过期", nil)
	}
	if err != nil {
		return err
	}
	if identity.ID != -principal.UserID || identity.OwnerKey != principal.Username {
		return domain.Wrap(domain.KindUnauthorized, "游客会话与身份不匹配", nil)
	}
	return nil
}

func validGuestCredential(recovery string) bool {
	if len(recovery) != 43 {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(recovery)
	return err == nil && len(decoded) == 32
}

func hashGuestCredential(recovery string) string {
	digest := sha256.Sum256([]byte(recovery))
	return hex.EncodeToString(digest[:])
}

func newGuestCredential() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
