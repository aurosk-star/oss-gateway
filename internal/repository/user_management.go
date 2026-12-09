package repository

import "context"

type UserManagementRepository interface {
	UserRepository
	// Nil slices leave the stored field unchanged. An empty slice clears it.
	UpdateUserPermissions(ctx context.Context, id int, buckets []int, codes []string) error
	ResetUserPassword(ctx context.Context, id int, hash string, allowAdmin bool) error
	UpdateUserQuota(ctx context.Context, id int, quota *int64, allowAdmin bool) error
}
