package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type ExternalAuthFlowRepository interface {
	Save(context.Context, domain.ExternalAuthFlow) error
	Consume(context.Context, string, string) (domain.ExternalAuthFlow, error)
	DeleteExpired(context.Context, time.Time) error
}

type CreateExternalIdentityParams struct {
	UserID                                 int
	Provider, Issuer, Subject, IdentityKey string
	Email, DisplayName                     string
}

type ExternalIdentityRepository interface {
	FindByKey(context.Context, string) (domain.ExternalIdentity, error)
	Create(context.Context, CreateExternalIdentityParams) (domain.ExternalIdentity, error)
	Touch(context.Context, int, string, string, time.Time) error
}

type Repositories struct {
	Users              UserRepository
	ExternalIdentities ExternalIdentityRepository
	Sessions           SessionRepository
}

type UnitOfWork interface {
	WithinTransaction(context.Context, func(Repositories) error) error
}
