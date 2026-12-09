package service

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

var guestUsernamePattern = regexp.MustCompile(`(?i)^(guest(?:_|$)|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$)`)

type ChangeAccountCommand struct {
	CurrentPassword string
	NewPassword     string
	NewUsername     string
}

type AccountLifecycleService interface {
	Change(ctx context.Context, principal domain.Principal, rawToken string, command ChangeAccountCommand) error
	Renew(ctx context.Context, rawToken string) (token string, maxAge int, err error)
	ClearSessions(ctx context.Context, principal domain.Principal) error
}

type accountLifecycleService struct {
	repo   repository.AccountLifecycleRepository
	users  repository.UserRepository
	hasher PasswordHasher
	tokens SessionTokenSource
	ttl    time.Duration
	now    func() time.Time
}

func NewAccountLifecycleService(repo repository.AccountLifecycleRepository, users repository.UserRepository, hasher PasswordHasher, tokens SessionTokenSource, ttl time.Duration, now func() time.Time) AccountLifecycleService {
	return &accountLifecycleService{repo: repo, users: users, hasher: hasher, tokens: tokens, ttl: ttl, now: now}
}

func (s *accountLifecycleService) Change(ctx context.Context, principal domain.Principal, rawToken string, command ChangeAccountCommand) error {
	if !principal.CanManage() {
		return domain.Wrap(domain.KindForbidden, "游客或 API 凭据不能修改账户", nil)
	}
	if rawToken == "" {
		return domain.Wrap(domain.KindUnauthorized, "需要有效的登录会话", nil)
	}
	if command.CurrentPassword == "" || len(command.CurrentPassword) > 72 || len(command.NewPassword) > 72 || utf8.RuneCountInString(command.NewUsername) > 50 {
		return domain.Wrap(domain.KindValidation, "请求参数错误", nil)
	}
	account, err := s.users.FindByID(ctx, principal.UserID)
	if domain.IsKind(err, domain.KindNotFound) {
		return domain.Wrap(domain.KindUnauthorized, "用户已不存在", err)
	}
	if err != nil {
		return err
	}
	if s.hasher.Compare(account.PasswordHash, command.CurrentPassword) != nil {
		return domain.Wrap(domain.KindUnauthorized, "当前密码错误", nil)
	}
	if command.NewUsername == "" && command.NewPassword == "" {
		return domain.Wrap(domain.KindValidation, "没有需要更新的内容", nil)
	}
	if command.NewUsername != "" && (command.NewUsername != strings.TrimSpace(command.NewUsername) || utf8.RuneCountInString(command.NewUsername) < 3 || guestUsernamePattern.MatchString(command.NewUsername)) {
		return domain.Wrap(domain.KindValidation, "用户名格式无效或为保留名称", nil)
	}
	params := repository.ChangeAccountParams{
		UserID: account.ID, ExpectedAuthVersion: account.AuthVersion, SessionHash: s.tokens.Hash(rawToken),
		Username: command.NewUsername, Now: s.now(),
	}
	if command.NewPassword != "" {
		if len(command.NewPassword) < 8 {
			return domain.Wrap(domain.KindValidation, "新密码至少 8 个字符", nil)
		}
		params.PasswordHash, err = s.hasher.Hash(command.NewPassword)
		if err != nil {
			return domain.Wrap(domain.KindInternal, "密码处理失败", err)
		}
	}
	return s.repo.Change(ctx, params)
}

func (s *accountLifecycleService) Renew(ctx context.Context, rawToken string) (string, int, error) {
	if rawToken == "" {
		return "", 0, domain.Wrap(domain.KindUnauthorized, "需要有效的登录会话", nil)
	}
	token, hash, err := s.tokens.Generate()
	if err != nil {
		return "", 0, domain.Wrap(domain.KindInternal, "会话令牌生成失败", err)
	}
	now := s.now()
	if err := s.repo.Renew(ctx, s.tokens.Hash(rawToken), hash, now, now.Add(s.ttl)); err != nil {
		return "", 0, err
	}
	return token, int(s.ttl.Seconds()), nil
}

func (s *accountLifecycleService) ClearSessions(ctx context.Context, principal domain.Principal) error {
	if !principal.CanManagePermission(domain.PermissionSettingSecurity) {
		return domain.Wrap(domain.KindForbidden, "无权访问", nil)
	}
	return s.repo.ClearSessions(ctx)
}
