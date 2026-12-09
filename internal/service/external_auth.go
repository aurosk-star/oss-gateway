package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const externalAuthFlowTTL = 10 * time.Minute

var oidcUsernameClaimPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,127}$`)

// ExternalAuthService coordinates protocol-specific external authentication
// flows while exposing a protocol-neutral service contract to controllers.
type ExternalAuthService interface {
	LoginSettings(context.Context) (domain.LoginSettings, error)
	StartOIDC(context.Context, ExternalStartCommand) (ExternalStartResult, error)
	CompleteOIDC(context.Context, OIDCCallbackCommand) (LoginResult, error)
	StartCAS(context.Context, ExternalStartCommand) (ExternalStartResult, error)
	CompleteCAS(context.Context, CASCallbackCommand) (LoginResult, error)
}

type ExternalStartCommand struct {
	ClientIP string
}

type ExternalStartResult struct {
	RedirectURL, State, FlowCookieSignature string
	ExpiresAt                               time.Time
}

type OIDCCallbackCommand struct {
	State, Code, ProviderError, FlowCookieSignature string
}

type CASCallbackCommand struct {
	State, Ticket, FlowCookieSignature string
}

// ExternalAuthServiceDeps keeps protocol orchestration independent from the
// HTTP and persistence adapters.  The exported field names intentionally match
// the service ports so tests and the composition root can construct the
// service without depending on an adapter package.
type ExternalAuthServiceDeps struct {
	AuthSettingsRepository     repository.AuthSettingsRepository
	ExternalAuthFlowRepository repository.ExternalAuthFlowRepository
	ExternalIdentityRepository repository.ExternalIdentityRepository
	UnitOfWork                 repository.UnitOfWork
	OIDCProvider               OIDCProvider
	CASProvider                CASProvider
	SecretCipher               SecretCipher
	ExternalTokenSource        ExternalTokenSource
	FlowCookieSigner           FlowCookieSigner
	ExternalAuthRateLimiter    ExternalAuthRateLimiter
	SessionTokenSource         SessionTokenSource
	PasswordHasher             PasswordHasher
	SessionTTL                 time.Duration
	AppURL                     string
	Now                        func() time.Time
}

// NewExternalAuthService builds the external authentication orchestration
// service.  A dependency container is used here because the service has a
// number of small security ports and keeping them explicit makes accidental
// adapter coupling difficult.
func NewExternalAuthService(deps ExternalAuthServiceDeps) ExternalAuthService {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &externalAuthService{deps: deps, now: now}
}

// NewExternalAuthServiceWithDeps is a descriptive alias used by composition
// roots that prefer an explicitly named constructor.
func NewExternalAuthServiceWithDeps(deps ExternalAuthServiceDeps) ExternalAuthService {
	return NewExternalAuthService(deps)
}

type externalAuthService struct {
	deps ExternalAuthServiceDeps
	now  func() time.Time
}

func (s *externalAuthService) LoginSettings(ctx context.Context) (domain.LoginSettings, error) {
	settings, err := s.getSettings(ctx)
	if err != nil {
		return domain.LoginSettings{}, err
	}
	result := domain.LoginSettings{
		PowVerify:     settings.PowVerify,
		Tourist:       settings.Tourist,
		StartRegister: settings.StartRegister,
	}
	if settings.OIDCEnable {
		if secret, ok := s.oidcConfig(settings); ok && secret != "" {
			result.OIDCEnabled = true
			result.OIDCDisplayName = displayName(settings.OIDCDisplayName, "OIDC 登录")
		}
	}
	if settings.CASEnable {
		if server, serviceURL, ok := s.casConfig(settings, ""); ok && server != "" && serviceURL != "" {
			result.CASEnabled = true
			result.CASDisplayName = displayName(settings.CASDisplayName, "CAS 登录")
		}
	}
	return result, nil
}

func (s *externalAuthService) StartOIDC(ctx context.Context, command ExternalStartCommand) (ExternalStartResult, error) {
	if err := s.allow("oidc", command.ClientIP); err != nil {
		return ExternalStartResult{}, err
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return ExternalStartResult{}, err
	}
	if !settings.OIDCEnable {
		return ExternalStartResult{}, extError(domain.KindValidation, "OIDC 未配置", nil)
	}
	secret, ok := s.oidcConfig(settings)
	if !ok || secret == "" {
		return ExternalStartResult{}, extError(domain.KindValidation, "OIDC 未配置", nil)
	}
	redirectURL := s.normalizeCallback(settings.OIDCRedirectURL, "/api/auth/oidc/callback", "state", "code", "error", "error_description")
	if redirectURL == "" {
		return ExternalStartResult{}, extError(domain.KindValidation, "OIDC 回调地址无效", nil)
	}
	if err := s.cleanFlows(ctx); err != nil {
		return ExternalStartResult{}, err
	}
	state, nonce, verifier, err := s.newFlowValues()
	if err != nil {
		return ExternalStartResult{}, err
	}
	now := s.now()
	flow := domain.ExternalAuthFlow{
		StateHash:    hashExternalAuthState(state),
		Provider:     "oidc",
		Issuer:       normalizeIssuer(settings.OIDCIssuer),
		ClientID:     strings.TrimSpace(settings.OIDCClientID),
		Nonce:        nonce,
		CodeVerifier: verifier,
		CallbackURL:  redirectURL,
		ExpiresAt:    now.Add(externalAuthFlowTTL),
		CreatedAt:    now,
	}
	config := OIDCConfig{
		Issuer:        flow.Issuer,
		ClientID:      flow.ClientID,
		ClientSecret:  secret,
		RedirectURL:   redirectURL,
		Scopes:        strings.Join(normalizeScopes(settings.OIDCScopes), " "),
		UsernameClaim: strings.TrimSpace(settings.OIDCUsernameClaim),
	}
	if s.deps.OIDCProvider == nil {
		return ExternalStartResult{}, extError(domain.KindInternal, "OIDC 服务不可用", nil)
	}
	authURL, err := s.deps.OIDCProvider.AuthorizationURL(ctx, config, OIDCFlow{State: state, Nonce: nonce, CodeVerifier: verifier})
	if err != nil {
		return ExternalStartResult{}, providerError(err, "OIDC 授权服务不可用")
	}
	if err := s.deps.ExternalAuthFlowRepository.Save(ctx, flow); err != nil {
		return ExternalStartResult{}, mapRepositoryError(err, "登录流程保存失败")
	}
	signature := s.sign(state)
	if signature == "" {
		return ExternalStartResult{}, extError(domain.KindInternal, "登录流程签名服务不可用", nil)
	}
	return ExternalStartResult{RedirectURL: authURL, State: state, FlowCookieSignature: signature, ExpiresAt: flow.ExpiresAt}, nil
}

func (s *externalAuthService) StartCAS(ctx context.Context, command ExternalStartCommand) (ExternalStartResult, error) {
	if err := s.allow("cas", command.ClientIP); err != nil {
		return ExternalStartResult{}, err
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return ExternalStartResult{}, err
	}
	if !settings.CASEnable {
		return ExternalStartResult{}, extError(domain.KindValidation, "CAS 未配置", nil)
	}
	serverURL, serviceBase, ok := s.casConfig(settings, "")
	if !ok {
		return ExternalStartResult{}, extError(domain.KindValidation, "CAS 未配置", nil)
	}
	if err := s.cleanFlows(ctx); err != nil {
		return ExternalStartResult{}, err
	}
	state, err := s.newToken()
	if err != nil {
		return ExternalStartResult{}, err
	}
	serviceURL, err := appendState(serviceBase, state)
	if err != nil {
		return ExternalStartResult{}, extError(domain.KindValidation, "CAS service 地址无效", nil)
	}
	now := s.now()
	flow := domain.ExternalAuthFlow{
		StateHash: hashExternalAuthState(state), Provider: "cas", Issuer: serverURL,
		ServiceURL: serviceURL, ExpiresAt: now.Add(externalAuthFlowTTL), CreatedAt: now,
	}
	if s.deps.CASProvider == nil {
		return ExternalStartResult{}, extError(domain.KindInternal, "CAS 服务不可用", nil)
	}
	loginURL, err := s.deps.CASProvider.LoginURL(CASConfig{ServerURL: serverURL, ServiceURL: serviceURL})
	if err != nil {
		return ExternalStartResult{}, providerError(err, "CAS 登录服务不可用")
	}
	if err := s.deps.ExternalAuthFlowRepository.Save(ctx, flow); err != nil {
		return ExternalStartResult{}, mapRepositoryError(err, "登录流程保存失败")
	}
	signature := s.sign(state)
	if signature == "" {
		return ExternalStartResult{}, extError(domain.KindInternal, "登录流程签名服务不可用", nil)
	}
	return ExternalStartResult{RedirectURL: loginURL, State: state, FlowCookieSignature: signature, ExpiresAt: flow.ExpiresAt}, nil
}

func (s *externalAuthService) CompleteOIDC(ctx context.Context, command OIDCCallbackCommand) (LoginResult, error) {
	if err := validateCallback(command.State, command.FlowCookieSignature, s.deps.FlowCookieSigner); err != nil {
		return LoginResult{}, err
	}
	flow, err := s.consume(ctx, command.State, "oidc")
	if err != nil {
		return LoginResult{}, err
	}
	if command.ProviderError != "" {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 授权失败", nil)
	}
	if strings.TrimSpace(command.Code) == "" || command.Code != strings.TrimSpace(command.Code) || utf8.RuneCountInString(command.Code) > 16384 {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 授权码无效", nil)
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	if !settings.OIDCEnable {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 配置已变更", nil)
	}
	secret, ok := s.oidcConfig(settings)
	if !ok || secret == "" || normalizeIssuer(settings.OIDCIssuer) != flow.Issuer || strings.TrimSpace(settings.OIDCClientID) != flow.ClientID || s.normalizeCallback(settings.OIDCRedirectURL, "/api/auth/oidc/callback", "state", "code", "error", "error_description") != flow.CallbackURL {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 配置已变更", nil)
	}
	if s.deps.OIDCProvider == nil {
		return LoginResult{}, extError(domain.KindInternal, "OIDC 服务不可用", nil)
	}
	profile, err := s.deps.OIDCProvider.Exchange(ctx, OIDCConfig{Issuer: flow.Issuer, ClientID: flow.ClientID, ClientSecret: secret, RedirectURL: flow.CallbackURL, Scopes: strings.Join(normalizeScopes(settings.OIDCScopes), " "), UsernameClaim: strings.TrimSpace(settings.OIDCUsernameClaim)}, OIDCFlow{State: command.State, Nonce: flow.Nonce, CodeVerifier: flow.CodeVerifier}, command.Code)
	if err != nil {
		return LoginResult{}, providerError(err, "OIDC 身份验证失败")
	}
	if profile.Provider != "" && !strings.EqualFold(profile.Provider, "oidc") {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 身份提供方无效", nil)
	}
	if profile.Issuer != "" && profile.Issuer != flow.Issuer {
		return LoginResult{}, extError(domain.KindUnauthorized, "OIDC 身份签发方无效", nil)
	}
	profile.Provider, profile.Issuer = "oidc", flow.Issuer
	if err := validateProfile(profile); err != nil {
		return LoginResult{}, err
	}
	return s.resolveAndSession(ctx, settings.OIDCAutoProvision, settings.OIDCSuperAdminUsername, profile)
}

func (s *externalAuthService) CompleteCAS(ctx context.Context, command CASCallbackCommand) (LoginResult, error) {
	if err := validateCallback(command.State, command.FlowCookieSignature, s.deps.FlowCookieSigner); err != nil {
		return LoginResult{}, err
	}
	flow, err := s.consume(ctx, command.State, "cas")
	if err != nil {
		return LoginResult{}, err
	}
	if strings.TrimSpace(command.Ticket) == "" || command.Ticket != strings.TrimSpace(command.Ticket) || utf8.RuneCountInString(command.Ticket) > 4096 {
		return LoginResult{}, extError(domain.KindUnauthorized, "CAS 票据无效", nil)
	}
	settings, err := s.getSettings(ctx)
	if err != nil {
		return LoginResult{}, err
	}
	serverURL, serviceBase, ok := s.casConfig(settings, "")
	serviceURL, _ := appendState(serviceBase, command.State)
	if !settings.CASEnable || !ok || serverURL != flow.Issuer || serviceURL != flow.ServiceURL {
		return LoginResult{}, extError(domain.KindUnauthorized, "CAS 配置已变更", nil)
	}
	if s.deps.CASProvider == nil {
		return LoginResult{}, extError(domain.KindInternal, "CAS 服务不可用", nil)
	}
	profile, err := s.deps.CASProvider.ValidateTicket(ctx, CASConfig{ServerURL: flow.Issuer, ServiceURL: flow.ServiceURL}, command.Ticket)
	if err != nil {
		return LoginResult{}, providerError(err, "CAS 身份验证失败")
	}
	if profile.Provider != "" && !strings.EqualFold(profile.Provider, "cas") {
		return LoginResult{}, extError(domain.KindUnauthorized, "CAS 身份提供方无效", nil)
	}
	if profile.Issuer != "" && profile.Issuer != flow.Issuer {
		return LoginResult{}, extError(domain.KindUnauthorized, "CAS 身份签发方无效", nil)
	}
	profile.Provider, profile.Issuer = "cas", flow.Issuer
	if err := validateProfile(profile); err != nil {
		return LoginResult{}, err
	}
	return s.resolveAndSession(ctx, settings.CASAutoProvision, settings.CASSuperAdminUsername, profile)
}

func (s *externalAuthService) resolveAndSession(ctx context.Context, autoProvision bool, superAdmin string, profile domain.ExternalIdentityProfile) (result LoginResult, retErr error) {
	if s.deps.UnitOfWork == nil || s.deps.SessionTokenSource == nil {
		return result, extError(domain.KindInternal, "外部认证服务依赖缺失", nil)
	}
	identityKey := externalIdentityKey(profile.Provider, profile.Issuer, profile.Subject)
	var rawToken string
	err := s.deps.UnitOfWork.WithinTransaction(ctx, func(repos repository.Repositories) error {
		identity, err := repos.ExternalIdentities.FindByKey(ctx, identityKey)
		if err == nil {
			if identity.Provider != profile.Provider || identity.Issuer != profile.Issuer || identity.Subject != profile.Subject {
				return extError(domain.KindConflict, "外部身份键冲突", nil)
			}
			if identity.Disabled {
				return extError(domain.KindUnauthorized, "外部身份已被禁用", nil)
			}
			user, findErr := repos.Users.FindByID(ctx, identity.UserID)
			if findErr != nil {
				return extError(domain.KindInternal, "外部身份用户不存在", nil)
			}
			if err := repos.ExternalIdentities.Touch(ctx, identity.ID, limitText(profile.Email, 320), limitText(profile.DisplayName, 255), s.now()); err != nil {
				return mapRepositoryError(err, "外部身份更新失败")
			}
			result.User = user
			return s.createSession(ctx, repos.Sessions, user, &rawToken)
		}
		if !domain.IsKind(err, domain.KindNotFound) {
			return mapRepositoryError(err, "外部身份读取失败")
		}

		if matchesExternalSuperAdmin(profile.Username, superAdmin) {
			user, findErr := repos.Users.FindByID(ctx, 1)
			if findErr != nil || user.ID != 1 || user.Role != domain.RoleAdmin {
				return extError(domain.KindUnauthorized, "本地超级管理员账户无效", nil)
			}
			result.User = user
			return s.createSession(ctx, repos.Sessions, user, &rawToken)
		}
		if !autoProvision {
			return extError(domain.KindForbidden, "外部身份自动创建未启用", nil)
		}
		if s.deps.ExternalTokenSource == nil || s.deps.PasswordHasher == nil {
			return extError(domain.KindInternal, "外部用户凭据服务不可用", nil)
		}
		username, err := s.availableUsername(ctx, repos.Users, profile, identityKey)
		if err != nil {
			return err
		}
		password, err := s.deps.ExternalTokenSource.Generate(32)
		if err != nil {
			return extError(domain.KindInternal, "外部用户凭据生成失败", nil)
		}
		hash, err := s.deps.PasswordHasher.Hash(password)
		if err != nil {
			return extError(domain.KindInternal, "外部用户凭据处理失败", nil)
		}
		user, err := repos.Users.Create(ctx, repository.CreateUserParams{Username: username, PasswordHash: hash, Role: domain.RoleUser})
		if err != nil {
			return mapRepositoryError(err, "外部用户创建失败")
		}
		if _, err := repos.ExternalIdentities.Create(ctx, repository.CreateExternalIdentityParams{UserID: user.ID, Provider: profile.Provider, Issuer: profile.Issuer, Subject: profile.Subject, IdentityKey: identityKey, Email: limitText(profile.Email, 320), DisplayName: limitText(profile.DisplayName, 255)}); err != nil {
			return mapRepositoryError(err, "外部身份绑定失败")
		}
		result.User = user
		return s.createSession(ctx, repos.Sessions, user, &rawToken)
	})
	if err != nil {
		if domain.IsKind(err, domain.KindConflict) {
			// A concurrent first login may have committed the identity after this
			// transaction started. Re-read it once and use that binding.
			if retry, retryErr := s.resolveExistingAfterConflict(ctx, identityKey, profile); retryErr == nil {
				result.User = retry
				if tokenErr := s.createStandaloneSession(ctx, retry, &rawToken); tokenErr == nil {
					result.Token = rawToken
					return result, nil
				}
			} else if !domain.IsKind(retryErr, domain.KindNotFound) {
				return LoginResult{}, retryErr
			}
		}
		return LoginResult{}, err
	}
	result.Token = rawToken
	return result, nil
}

func (s *externalAuthService) createSession(ctx context.Context, sessions repository.SessionRepository, user domain.User, raw *string) error {
	if sessions == nil {
		return extError(domain.KindInternal, "会话服务不可用", nil)
	}
	token, hash, err := s.deps.SessionTokenSource.Generate()
	if err != nil || token == "" || hash == "" {
		return extError(domain.KindInternal, "会话令牌生成失败", nil)
	}
	if err := sessions.Create(ctx, repository.CreateSessionParams{
		TokenHash: hash, Principal: domain.Principal{UserID: user.ID, Username: user.Username, Role: user.Role},
		ExpiresAt: s.now().Add(s.deps.SessionTTL), ExpectedAuthVersion: &user.AuthVersion,
	}); err != nil {
		return mapRepositoryError(err, "会话创建失败")
	}
	*raw = token
	return nil
}

func (s *externalAuthService) createStandaloneSession(ctx context.Context, user domain.User, raw *string) error {
	if s.deps.UnitOfWork == nil {
		return extError(domain.KindInternal, "事务服务不可用", nil)
	}
	return s.deps.UnitOfWork.WithinTransaction(ctx, func(repos repository.Repositories) error {
		return s.createSession(ctx, repos.Sessions, user, raw)
	})
}

func (s *externalAuthService) resolveExistingAfterConflict(ctx context.Context, key string, profile domain.ExternalIdentityProfile) (domain.User, error) {
	var user domain.User
	if s.deps.ExternalIdentityRepository != nil {
		identity, err := s.deps.ExternalIdentityRepository.FindByKey(ctx, key)
		if err != nil {
			return user, err
		}
		if identity.Disabled || identity.Provider != profile.Provider || identity.Issuer != profile.Issuer || identity.Subject != profile.Subject {
			return user, extError(domain.KindUnauthorized, "外部身份无效", nil)
		}
		err = s.deps.UnitOfWork.WithinTransaction(ctx, func(repos repository.Repositories) error {
			var findErr error
			user, findErr = repos.Users.FindByID(ctx, identity.UserID)
			return findErr
		})
		return user, err
	}
	err := s.deps.UnitOfWork.WithinTransaction(ctx, func(repos repository.Repositories) error {
		identity, err := repos.ExternalIdentities.FindByKey(ctx, key)
		if err != nil {
			return err
		}
		if identity.Disabled || identity.Provider != profile.Provider || identity.Issuer != profile.Issuer || identity.Subject != profile.Subject {
			return extError(domain.KindUnauthorized, "外部身份无效", nil)
		}
		user, err = repos.Users.FindByID(ctx, identity.UserID)
		return err
	})
	return user, err
}

func (s *externalAuthService) availableUsername(ctx context.Context, users repository.UserRepository, profile domain.ExternalIdentityProfile, key string) (string, error) {
	base := externalUsernameCandidate(profile)
	if base == "" {
		base = safeExternalUsername("", profile.Provider)
	}
	exists, err := users.UsernameExistsFold(ctx, base)
	if err != nil {
		return "", mapRepositoryError(err, "用户名检查失败")
	}
	if !exists {
		return base, nil
	}
	suffix := "_" + sanitizeExternalUsername(profile.Provider) + "_" + key[:8]
	candidate := truncateExternalUsernameLength(base, externalUsernameMaxLength-len(suffix)) + suffix
	exists, err = users.UsernameExistsFold(ctx, candidate)
	if err != nil {
		return "", mapRepositoryError(err, "用户名检查失败")
	}
	if !exists {
		return candidate, nil
	}
	for i := 2; i <= 100; i++ {
		numberSuffix := fmt.Sprintf("%s_%d", suffix, i)
		candidate = truncateExternalUsernameLength(base, externalUsernameMaxLength-len(numberSuffix)) + numberSuffix
		exists, err = users.UsernameExistsFold(ctx, candidate)
		if err != nil {
			return "", mapRepositoryError(err, "用户名检查失败")
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", extError(domain.KindConflict, "无法生成唯一用户名", nil)
}

func (s *externalAuthService) getSettings(ctx context.Context) (domain.AuthSettings, error) {
	if s.deps.AuthSettingsRepository == nil {
		return domain.AuthSettings{}, extError(domain.KindInternal, "认证配置服务不可用", nil)
	}
	settings, err := s.deps.AuthSettingsRepository.Get(ctx)
	if err != nil {
		return domain.AuthSettings{}, mapRepositoryError(err, "认证配置读取失败")
	}
	return settings, nil
}

func (s *externalAuthService) allow(provider, clientIP string) error {
	if s.deps.ExternalAuthRateLimiter == nil || !s.deps.ExternalAuthRateLimiter.Allow(provider, strings.TrimSpace(clientIP)) {
		return extError(domain.KindUnavailable, "外部认证请求暂不可用", nil)
	}
	return nil
}

func (s *externalAuthService) cleanFlows(ctx context.Context) error {
	if s.deps.ExternalAuthFlowRepository == nil {
		return extError(domain.KindInternal, "登录流程服务不可用", nil)
	}
	if err := s.deps.ExternalAuthFlowRepository.DeleteExpired(ctx, s.now()); err != nil {
		return mapRepositoryError(err, "登录流程清理失败")
	}
	return nil
}

func (s *externalAuthService) newFlowValues() (string, string, string, error) {
	if s.deps.ExternalTokenSource == nil {
		return "", "", "", extError(domain.KindInternal, "随机令牌服务不可用", nil)
	}
	state, err := s.deps.ExternalTokenSource.Generate(32)
	if err != nil || utf8.RuneCountInString(state) < 32 {
		return "", "", "", extError(domain.KindInternal, "随机令牌生成失败", nil)
	}
	nonce, err := s.deps.ExternalTokenSource.Generate(32)
	if err != nil || utf8.RuneCountInString(nonce) < 32 {
		return "", "", "", extError(domain.KindInternal, "随机令牌生成失败", nil)
	}
	verifier, err := s.deps.ExternalTokenSource.Generate(32)
	if err != nil || utf8.RuneCountInString(verifier) < 32 {
		return "", "", "", extError(domain.KindInternal, "随机令牌生成失败", nil)
	}
	return state, nonce, verifier, nil
}

func (s *externalAuthService) newToken() (string, error) {
	if s.deps.ExternalTokenSource == nil {
		return "", extError(domain.KindInternal, "随机令牌服务不可用", nil)
	}
	token, err := s.deps.ExternalTokenSource.Generate(32)
	if err != nil || utf8.RuneCountInString(token) < 32 {
		return "", extError(domain.KindInternal, "随机令牌生成失败", nil)
	}
	return token, nil
}

func (s *externalAuthService) sign(state string) string {
	if s.deps.FlowCookieSigner == nil {
		return ""
	}
	return s.deps.FlowCookieSigner.Sign(state)
}

func (s *externalAuthService) consume(ctx context.Context, state, provider string) (domain.ExternalAuthFlow, error) {
	if s.deps.ExternalAuthFlowRepository == nil {
		return domain.ExternalAuthFlow{}, extError(domain.KindInternal, "登录流程服务不可用", nil)
	}
	hash := hashExternalAuthState(state)
	flow, err := s.deps.ExternalAuthFlowRepository.Consume(ctx, hash, provider)
	if err != nil {
		if domain.IsKind(err, domain.KindNotFound) {
			return domain.ExternalAuthFlow{}, extError(domain.KindUnauthorized, "登录流程无效或已过期", nil)
		}
		return domain.ExternalAuthFlow{}, mapRepositoryError(err, "登录流程消费失败")
	}
	now := s.now()
	if flow.Provider != provider || flow.StateHash != hash || !flow.ExpiresAt.After(now) {
		return domain.ExternalAuthFlow{}, extError(domain.KindUnauthorized, "登录流程无效或已过期", nil)
	}
	return flow, nil
}

func validateCallback(state, signature string, signer FlowCookieSigner) error {
	if signer == nil || state == "" || state != strings.TrimSpace(state) || utf8.RuneCountInString(state) < 32 || utf8.RuneCountInString(state) > 512 || strings.TrimSpace(signature) == "" || !signer.Verify(state, signature) {
		return extError(domain.KindUnauthorized, "登录流程无效", nil)
	}
	return nil
}

func validateProfile(profile domain.ExternalIdentityProfile) error {
	if profile.Provider == "" || profile.Issuer == "" || strings.TrimSpace(profile.Subject) == "" || utf8.RuneCountInString(profile.Subject) > 2048 {
		return extError(domain.KindUnauthorized, "外部身份信息无效", nil)
	}
	return nil
}

func (s *externalAuthService) oidcConfig(settings domain.AuthSettings) (string, bool) {
	issuer := normalizeIssuer(settings.OIDCIssuer)
	if issuer == "" || strings.TrimSpace(settings.OIDCClientID) == "" || utf8.RuneCountInString(settings.OIDCClientID) > 512 || !oidcUsernameClaimPattern.MatchString(strings.TrimSpace(settings.OIDCUsernameClaim)) {
		return "", false
	}
	redirect := s.normalizeCallback(settings.OIDCRedirectURL, "/api/auth/oidc/callback", "state", "code", "error", "error_description")
	if redirect == "" || len(normalizeScopes(settings.OIDCScopes)) == 0 {
		return "", false
	}
	if s.deps.SecretCipher == nil || strings.TrimSpace(settings.OIDCClientSecretCiphertext) == "" {
		return "", false
	}
	secret, err := s.deps.SecretCipher.Decrypt(settings.OIDCClientSecretCiphertext)
	if err != nil || strings.TrimSpace(secret) == "" || utf8.RuneCountInString(secret) > 4096 {
		return "", false
	}
	return secret, true
}

func (s *externalAuthService) casConfig(settings domain.AuthSettings, state string) (string, string, bool) {
	server := normalizeServer(settings.CASServerURL)
	serviceURL := s.normalizeCallback(settings.CASServiceURL, "/api/auth/cas/callback", "state", "ticket")
	if server == "" || serviceURL == "" {
		return "", "", false
	}
	if state != "" {
		serviceURL, _ = appendState(serviceURL, state)
	}
	return server, serviceURL, true
}

func (s *externalAuthService) normalizeCallback(raw, fixedPath string, reserved ...string) string {
	return normalizeConfiguredCallbackForApp(raw, s.deps.AppURL, fixedPath, reserved...)
}

func displayName(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return limitText(value, 40)
	}
	return fallback
}

func normalizeScopes(scopes []string) []string {
	seen := make(map[string]struct{}, len(scopes))
	result := make([]string, 0, len(scopes)+1)
	for _, value := range scopes {
		for _, field := range strings.Fields(value) {
			if len(field) > 128 || strings.ContainsAny(field, `"\\`) {
				return nil
			}
			if _, ok := seen[field]; !ok {
				seen[field] = struct{}{}
				result = append(result, field)
			}
		}
	}
	if len(result) == 0 {
		result = []string{"openid", "profile", "email"}
	}
	if _, ok := seen["openid"]; !ok {
		return nil
	}
	return result
}

func normalizeIssuer(raw string) string { return normalizeServer(raw) }

func normalizeServer(raw string) string {
	u, ok := parseSafeURL(raw, false)
	if !ok {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String()
}

func normalizeConfiguredCallback(raw, fixedPath string, reserved ...string) string {
	return normalizeConfiguredCallbackForApp(raw, "", fixedPath, reserved...)
}

func normalizeConfiguredCallbackForApp(raw, appURL, fixedPath string, reserved ...string) string {
	if appURL != strings.TrimSpace(appURL) {
		return ""
	}
	var app *url.URL
	if appURL != "" {
		parsed, ok := parseSafeURL(appURL, false)
		if !ok {
			return ""
		}
		app = parsed
	}
	if strings.TrimSpace(raw) == "" {
		if app == nil {
			return ""
		}
		derived := *app
		derived.Path = strings.TrimRight(derived.Path, "/") + fixedPath
		derived.RawPath = ""
		raw = derived.String()
	}
	u, ok := parseSafeURL(raw, true)
	if !ok {
		return ""
	}
	expectedPath := fixedPath
	if app != nil {
		if !strings.EqualFold(u.Scheme, app.Scheme) || !strings.EqualFold(u.Host, app.Host) {
			return ""
		}
		expectedPath = strings.TrimRight(app.Path, "/") + fixedPath
	}
	if expectedPath != "" && u.Path != expectedPath {
		return ""
	}
	query := u.Query()
	for _, key := range reserved {
		if _, exists := query[key]; exists {
			return ""
		}
	}
	u.RawPath = ""
	return u.String()
}

func parseSafeURL(raw string, allowQuery bool) (*url.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if raw != trimmed || trimmed == "" || len(trimmed) > 4096 {
		return nil, false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (!allowQuery && (u.RawQuery != "" || u.ForceQuery)) {
		return nil, false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, false
	}
	return u, true
}

func isLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || (net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback())
}

func appendState(raw, state string) (string, error) {
	u, ok := parseSafeURL(raw, true)
	if !ok || state == "" {
		return "", errors.New("invalid service URL")
	}
	q := u.Query()
	if _, exists := q["state"]; exists {
		return "", errors.New("service URL already contains state")
	}
	q.Set("state", state)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func hashExternalAuthState(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

func limitText(value string, max int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}

func truncateExternalUsernameLength(value string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func extError(kind domain.Kind, message string, cause error) error {
	return domain.Wrap(kind, message, cause)
}

func mapRepositoryError(err error, message string) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Kind {
		case domain.KindConflict:
			return extError(domain.KindConflict, message, nil)
		case domain.KindNotFound:
			return extError(domain.KindNotFound, message, nil)
		case domain.KindUnavailable:
			return extError(domain.KindUnavailable, message, nil)
		case domain.KindUnauthorized:
			return extError(domain.KindUnauthorized, message, nil)
		case domain.KindValidation:
			return extError(domain.KindValidation, message, nil)
		}
	}
	return extError(domain.KindInternal, message, nil)
}

func providerError(err error, message string) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		switch de.Kind {
		case domain.KindUnavailable:
			return extError(domain.KindUnavailable, message, nil)
		case domain.KindUnauthorized:
			// Preserve only the coarse, non-sensitive OIDC token-exchange class.
			// Adapter errors are already sanitized at this boundary; never forward
			// a provider response or credential-bearing detail.
			safeMessage := strings.ToLower(err.Error())
			if strings.Contains(safeMessage, "oidc") && (strings.Contains(safeMessage, "token exchange") || strings.Contains(safeMessage, "token response") || strings.Contains(safeMessage, "token 交换")) {
				return extError(domain.KindUnauthorized, "OIDC token exchange failed", nil)
			}
			return extError(domain.KindUnauthorized, message, nil)
		case domain.KindValidation:
			return extError(domain.KindValidation, message, nil)
		}
	}
	return extError(domain.KindUnavailable, message, nil)
}
