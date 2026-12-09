package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type LoginCommand struct {
	Username string
	Password string
}

type LoginResult struct {
	Token string
	User  domain.User
}

type RegisterCommand struct {
	Username string
	Password string
}

type AuthService interface {
	EnsureDefaultAdmin(context.Context, string, string) error
	Login(context.Context, LoginCommand) (LoginResult, error)
	LoginGuest(context.Context, string) (LoginResult, error)
	Register(context.Context, RegisterCommand) (domain.User, error)
	LoginSettings(context.Context) (domain.AuthSettings, error)
	AuthenticateAPI(context.Context, string) (domain.Principal, error)
	Authenticate(context.Context, string) (domain.Principal, error)
	Logout(context.Context, string) error
}

type authService struct {
	users    repository.UserRepository
	sessions repository.SessionRepository
	settings repository.AuthSettingsRepository
	hasher   PasswordHasher
	tokens   SessionTokenSource
	ttl      time.Duration
	now      func() time.Time
}

func NewAuthService(users repository.UserRepository, sessions repository.SessionRepository, settings repository.AuthSettingsRepository, hasher PasswordHasher, tokens SessionTokenSource, ttl time.Duration, now func() time.Time) AuthService {
	return &authService{users: users, sessions: sessions, settings: settings, hasher: hasher, tokens: tokens, ttl: ttl, now: now}
}

func (s *authService) EnsureDefaultAdmin(ctx context.Context, username, password string) error {
	count, err := s.users.Count(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	hash, err := s.hasher.Hash(password)
	if err != nil {
		return domain.Wrap(domain.KindInternal, "password hashing failed", err)
	}
	_, err = s.users.Create(ctx, repository.CreateUserParams{Username: username, PasswordHash: hash, Role: domain.RoleAdmin})
	return err
}

func (s *authService) LoginSettings(ctx context.Context) (domain.AuthSettings, error) {
	return s.settings.Get(ctx)
}

func (s *authService) Register(ctx context.Context, command RegisterCommand) (domain.User, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return domain.User{}, err
	}
	if !settings.StartRegister {
		return domain.User{}, domain.Wrap(domain.KindForbidden, "暂未开放注册", nil)
	}
	if err := validateNewAccount(command.Username, command.Password); err != nil {
		return domain.User{}, err
	}
	hash, err := s.hasher.Hash(command.Password)
	if err != nil {
		return domain.User{}, domain.Wrap(domain.KindInternal, "密码加密失败", err)
	}
	created, err := s.users.Create(ctx, repository.CreateUserParams{Username: command.Username, PasswordHash: hash, Role: domain.RoleUser})
	if domain.IsKind(err, domain.KindConflict) {
		return domain.User{}, domain.Wrap(domain.KindValidation, "用户名已存在", err)
	}
	return created, err
}

func (s *authService) LoginGuest(ctx context.Context, fingerprint string) (LoginResult, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	if !settings.Tourist {
		return LoginResult{}, domain.Wrap(domain.KindForbidden, "游客登录未启用", nil)
	}
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return LoginResult{}, domain.Wrap(domain.KindValidation, "游客指纹不能为空", nil)
	}
	digest := sha256.Sum256([]byte(fingerprint))
	guestID := int(binary.BigEndian.Uint32(digest[:4]) & 0x7fffffff)
	if guestID < 3 {
		guestID += 3
	}
	principal := domain.Principal{UserID: guestID, Username: fingerprint, Role: domain.RoleGuest}
	rawToken, tokenHash, err := s.tokens.Generate()
	if err != nil {
		return LoginResult{}, domain.Wrap(domain.KindInternal, "session token generation failed", err)
	}
	if err := s.sessions.Create(ctx, repository.CreateSessionParams{TokenHash: tokenHash, Principal: principal, ExpiresAt: s.now().Add(s.ttl)}); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Token: rawToken, User: domain.User{ID: guestID, Username: fingerprint, Role: domain.RoleGuest}}, nil
}

func (s *authService) AuthenticateAPI(ctx context.Context, rawToken string) (domain.Principal, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return domain.Principal{}, err
	}
	if !settings.StartAPI || settings.APITokenHash == "" || s.hasher.Compare(settings.APITokenHash, strings.TrimSpace(rawToken)) != nil {
		return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "API Token 无效", nil)
	}
	admin, err := s.users.FindByID(ctx, 1)
	if err != nil {
		return domain.Principal{}, err
	}
	return domain.Principal{UserID: admin.ID, Username: admin.Username, Role: admin.Role}, nil
}

func (s *authService) Login(ctx context.Context, command LoginCommand) (LoginResult, error) {
	if strings.TrimSpace(command.Username) == "" || command.Password == "" {
		return LoginResult{}, domain.Wrap(domain.KindUnauthorized, "用户名或密码错误", nil)
	}
	user, err := s.users.FindByUsername(ctx, strings.TrimSpace(command.Username))
	if err != nil {
		return LoginResult{}, domain.Wrap(domain.KindUnauthorized, "用户名或密码错误", err)
	}
	if err := s.hasher.Compare(user.PasswordHash, command.Password); err != nil {
		return LoginResult{}, domain.Wrap(domain.KindUnauthorized, "用户名或密码错误", err)
	}
	rawToken, tokenHash, err := s.tokens.Generate()
	if err != nil {
		return LoginResult{}, domain.Wrap(domain.KindInternal, "session token generation failed", err)
	}
	principal := domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role}
	if err := s.sessions.Create(ctx, repository.CreateSessionParams{
		TokenHash: tokenHash, Principal: principal, ExpiresAt: s.now().Add(s.ttl), ExpectedAuthVersion: &user.AuthVersion,
	}); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Token: rawToken, User: user}, nil
}

func (s *authService) Authenticate(ctx context.Context, rawToken string) (domain.Principal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "用户未登录", nil)
	}
	principal, err := s.sessions.FindActiveByTokenHash(ctx, s.tokens.Hash(rawToken), s.now())
	if err != nil {
		return domain.Principal{}, domain.Wrap(domain.KindUnauthorized, "会话无效或已过期", err)
	}
	return principal, nil
}

func (s *authService) Logout(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return s.sessions.DeleteByTokenHash(ctx, s.tokens.Hash(rawToken))
}
