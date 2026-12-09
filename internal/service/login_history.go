package service

import (
	"context"
	"log"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type LoginHistory struct {
	repository repository.LoginHistoryRepository
}

func NewLoginHistory(repo repository.LoginHistoryRepository) *LoginHistory {
	return &LoginHistory{repository: repo}
}

func (history *LoginHistory) List(ctx context.Context, principal domain.Principal) ([]domain.LoginEvent, error) {
	if !principal.CanManage() {
		return nil, domain.Wrap(domain.KindForbidden, "需要账户登录会话", nil)
	}
	return history.repository.List(ctx, principal.UserID, time.Now().UTC())
}

func (history *LoginHistory) record(ctx context.Context, userID int, method string) {
	if userID <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := history.repository.Record(ctx, userID, method, time.Now().UTC()); err != nil {
		log.Printf("successful login history unavailable for account %d", userID)
	}
}

type authWithHistory struct {
	AuthService
	history *LoginHistory
}

func (history *LoginHistory) TrackPassword(auth AuthService) AuthService {
	return authWithHistory{AuthService: auth, history: history}
}

func (auth authWithHistory) Login(ctx context.Context, command LoginCommand) (LoginResult, error) {
	result, err := auth.AuthService.Login(ctx, command)
	if err == nil {
		auth.history.record(ctx, result.User.ID, "password")
	}
	return result, err
}

type externalAuthWithHistory struct {
	ExternalAuthService
	history *LoginHistory
}

func (history *LoginHistory) TrackExternal(auth ExternalAuthService) ExternalAuthService {
	return externalAuthWithHistory{ExternalAuthService: auth, history: history}
}

func (auth externalAuthWithHistory) CompleteOIDC(ctx context.Context, command OIDCCallbackCommand) (LoginResult, error) {
	result, err := auth.ExternalAuthService.CompleteOIDC(ctx, command)
	if err == nil {
		auth.history.record(ctx, result.User.ID, "oidc")
	}
	return result, err
}

func (auth externalAuthWithHistory) CompleteCAS(ctx context.Context, command CASCallbackCommand) (LoginResult, error) {
	result, err := auth.ExternalAuthService.CompleteCAS(ctx, command)
	if err == nil {
		auth.history.record(ctx, result.User.ID, "cas")
	}
	return result, err
}
