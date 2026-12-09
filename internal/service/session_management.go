package service

import (
	"context"
	"regexp"
	"strings"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

// RevokeScope selects which browser sessions a self-service revocation ends.
type RevokeScope string

const (
	RevokeScopeAll    RevokeScope = "all"
	RevokeScopeOthers RevokeScope = "others"
)

// accountSessionListLimit mirrors the upstream list cap.
const accountSessionListLimit = 100

var accountSessionIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SessionManagementService owns the browser account-session list and
// revocation use cases. It is deliberately separate from AuthService so the
// login/logout contract does not grow for this slice.
type SessionManagementService interface {
	List(ctx context.Context, principal domain.Principal, currentToken string) ([]domain.AccountSession, error)
	Revoke(ctx context.Context, principal domain.Principal, currentToken, sessionID string) error
	RevokeScope(ctx context.Context, principal domain.Principal, currentToken string, scope RevokeScope) (replacementToken string, maxAge int, err error)
}

type sessionManagementService struct {
	sessions repository.AccountSessionRepository
	tokens   SessionTokenSource
	now      func() time.Time
	ttl      time.Duration
}

func NewSessionManagementService(sessions repository.AccountSessionRepository, tokens SessionTokenSource, now func() time.Time, sessionTTL time.Duration) SessionManagementService {
	if now == nil {
		now = time.Now
	}
	return &sessionManagementService{sessions: sessions, tokens: tokens, now: now, ttl: sessionTTL}
}

func (s *sessionManagementService) List(ctx context.Context, principal domain.Principal, currentToken string) ([]domain.AccountSession, error) {
	if principal.UserID <= 0 {
		return nil, domain.Wrap(domain.KindUnauthorized, "未登录", nil)
	}
	// Guest principals carry a synthetic positive ID, while their sessions have
	// no user edge. Never query the account scope with that synthetic ID: a hash
	// collision with a real account must not expose another user's sessions.
	if principal.Role == domain.RoleGuest {
		return []domain.AccountSession{}, nil
	}
	if s.sessions == nil {
		return nil, domain.Wrap(domain.KindInternal, "获取会话失败", nil)
	}
	items, err := s.sessions.ListActiveByUser(ctx, principal.UserID, s.now(), accountSessionListLimit)
	if err != nil {
		return nil, domain.Wrap(domain.KindInternal, "获取会话失败", err)
	}
	if items == nil {
		items = []domain.AccountSession{}
	}
	currentID := s.currentSessionID(currentToken)
	for index := range items {
		items[index].Current = currentID != "" && items[index].ID == currentID
	}
	return items, nil
}

func (s *sessionManagementService) Revoke(ctx context.Context, principal domain.Principal, currentToken, sessionID string) error {
	if principal.UserID <= 0 || principal.Role == domain.RoleGuest {
		return domain.Wrap(domain.KindForbidden, "需要已登录账户会话", nil)
	}
	if !accountSessionIDPattern.MatchString(sessionID) {
		return domain.Wrap(domain.KindValidation, "会话ID无效", nil)
	}
	if strings.TrimSpace(currentToken) == "" {
		return domain.Wrap(domain.KindUnauthorized, "未登录", nil)
	}
	if sessionID == s.currentSessionID(currentToken) {
		return domain.Wrap(domain.KindValidation, "请使用退出登录结束当前会话", nil)
	}
	if s.sessions == nil {
		return domain.Wrap(domain.KindInternal, "撤销会话失败", nil)
	}
	removed, err := s.sessions.DeleteByIDForUser(ctx, sessionID, principal.UserID)
	if err != nil {
		return domain.Wrap(domain.KindInternal, "撤销会话失败", err)
	}
	if !removed {
		return domain.Wrap(domain.KindNotFound, "会话不存在", nil)
	}
	return nil
}

func (s *sessionManagementService) RevokeScope(ctx context.Context, principal domain.Principal, currentToken string, scope RevokeScope) (string, int, error) {
	if principal.UserID <= 0 || principal.Role == domain.RoleGuest {
		return "", 0, domain.Wrap(domain.KindForbidden, "游客请使用退出登录", nil)
	}
	if scope != RevokeScopeAll && scope != RevokeScopeOthers {
		return "", 0, domain.Wrap(domain.KindValidation, "scope 必须为 all 或 others", nil)
	}
	currentID := s.currentSessionID(currentToken)
	if currentID == "" {
		return "", 0, domain.Wrap(domain.KindUnauthorized, "未登录", nil)
	}
	if s.sessions == nil {
		return "", 0, domain.Wrap(domain.KindInternal, "撤销会话失败", nil)
	}
	now := s.now()
	if scope == RevokeScopeAll {
		return "", 0, s.sessions.RevokeByUser(ctx, principal.UserID, currentID, now, "", time.Time{})
	}
	token, hash, err := s.tokens.Generate()
	if err != nil {
		return "", 0, domain.Wrap(domain.KindInternal, "会话令牌生成失败", err)
	}
	if err := s.sessions.RevokeByUser(ctx, principal.UserID, currentID, now, hash, now.Add(s.ttl)); err != nil {
		return "", 0, err
	}
	return token, int(s.ttl.Seconds()), nil
}

func (s *sessionManagementService) currentSessionID(rawToken string) string {
	if s.tokens == nil || strings.TrimSpace(rawToken) == "" {
		return ""
	}
	return s.tokens.Hash(strings.TrimSpace(rawToken))
}
