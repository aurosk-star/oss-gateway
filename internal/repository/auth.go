package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type CreateUserParams struct {
	Username     string
	PasswordHash string
	Role         int
}

type UserListFilter struct {
	Page     int
	Limit    int
	ID       int
	Username string
	Role     int
}

type UserPage struct {
	Total            int
	Users            []domain.User
	UsageByUserID    map[int]int64
	AccessByUserID   map[int]domain.UserAccessSummary
	QuotaByUserID    map[int]domain.UserQuotaSummary
	MultiStorageSync bool
	DefaultUserQuota int64
	CanManageQuota   bool
}

type CreateSessionParams struct {
	TokenHash string
	Principal domain.Principal
	ExpiresAt time.Time
	// ExpectedAuthVersion binds password authentication to the account state
	// against which the password was verified.
	ExpectedAuthVersion *int
}

type UserRepository interface {
	Count(context.Context) (int, error)
	Create(context.Context, CreateUserParams) (domain.User, error)
	FindByUsername(context.Context, string) (domain.User, error)
	UsernameExistsFold(context.Context, string) (bool, error)
	FindByID(context.Context, int) (domain.User, error)
	List(context.Context, UserListFilter) (UserPage, error)
	Delete(context.Context, int) error
	UpdateRole(context.Context, int, int) error
	UpdatePassword(context.Context, int, string) error
	UpdateBucketPermissions(context.Context, int, []int) error
}

type SessionRepository interface {
	Create(context.Context, CreateSessionParams) error
	FindActiveByTokenHash(context.Context, string, time.Time) (domain.Principal, error)
	DeleteByTokenHash(context.Context, string) error
}

type SessionEpochSource interface {
	SessionEpoch(context.Context) (int, error)
}

type sessionEpochContextKey struct{}

func WithSessionEpoch(ctx context.Context, epoch int) context.Context {
	return context.WithValue(ctx, sessionEpochContextKey{}, epoch)
}

func SessionEpochFromContext(ctx context.Context) (int, bool) {
	epoch, ok := ctx.Value(sessionEpochContextKey{}).(int)
	return epoch, ok
}

type AuthSettingsRepository interface {
	Get(context.Context) (domain.AuthSettings, error)
	Save(context.Context, domain.AuthSettings) error
}
