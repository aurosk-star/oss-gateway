package repository

import (
	"context"
	"testing"
	"time"

	"oneimg/internal/domain"
)

type contractUserRepository struct{}

func (contractUserRepository) Count(context.Context) (int, error) { return 0, nil }
func (contractUserRepository) Create(context.Context, CreateUserParams) (domain.User, error) {
	return domain.User{}, nil
}
func (contractUserRepository) FindByUsername(context.Context, string) (domain.User, error) {
	return domain.User{}, nil
}
func (contractUserRepository) UsernameExistsFold(context.Context, string) (bool, error) {
	return false, nil
}
func (contractUserRepository) FindByID(context.Context, int) (domain.User, error) {
	return domain.User{}, nil
}
func (contractUserRepository) List(context.Context, UserListFilter) (UserPage, error) {
	return UserPage{}, nil
}
func (contractUserRepository) Delete(context.Context, int) error                         { return nil }
func (contractUserRepository) UpdateRole(context.Context, int, int) error                { return nil }
func (contractUserRepository) UpdatePassword(context.Context, int, string) error         { return nil }
func (contractUserRepository) UpdateBucketPermissions(context.Context, int, []int) error { return nil }

type contractIdentityRepository struct{}

func (contractIdentityRepository) FindByKey(context.Context, string) (domain.ExternalIdentity, error) {
	return domain.ExternalIdentity{}, nil
}
func (contractIdentityRepository) Create(context.Context, CreateExternalIdentityParams) (domain.ExternalIdentity, error) {
	return domain.ExternalIdentity{}, nil
}
func (contractIdentityRepository) Touch(context.Context, int, string, string, time.Time) error {
	return nil
}

type contractFlowRepository struct{}

func (contractFlowRepository) Save(context.Context, domain.ExternalAuthFlow) error { return nil }
func (contractFlowRepository) Consume(context.Context, string, string) (domain.ExternalAuthFlow, error) {
	return domain.ExternalAuthFlow{}, nil
}
func (contractFlowRepository) DeleteExpired(context.Context, time.Time) error { return nil }

func TestExternalAuthRepositoryContracts(t *testing.T) {
	var _ UserRepository = contractUserRepository{}
	var _ ExternalIdentityRepository = contractIdentityRepository{}
	var _ ExternalAuthFlowRepository = contractFlowRepository{}
	var _ UnitOfWork = contractUnitOfWork{}
}

type contractUnitOfWork struct{}

func (contractUnitOfWork) WithinTransaction(context.Context, func(Repositories) error) error {
	return nil
}
