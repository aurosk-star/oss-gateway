package repository

import (
	"context"
	"oneimg/internal/domain"
)

type StorageBucketRepository interface {
	List(context.Context) ([]domain.StorageBucket, error)
	Get(context.Context, int) (domain.StorageBucket, error)
	Create(context.Context, domain.StorageBucket) (domain.StorageBucket, error)
	Update(context.Context, int, domain.StorageBucket, bool) (domain.StorageBucket, error)
	SetDisabled(context.Context, int, bool) error
	Delete(context.Context, int) error
	RolePolicies(context.Context) ([]domain.RoleStoragePolicy, error)
	SaveRolePolicy(context.Context, domain.RoleStoragePolicy) error
}
