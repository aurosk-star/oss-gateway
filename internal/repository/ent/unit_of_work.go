package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type unitOfWork struct {
	client *generated.Client
}

// NewUnitOfWork creates an Ent-backed unit of work that shares one transaction
// across all repositories supplied to a callback.
func NewUnitOfWork(client *generated.Client) repository.UnitOfWork {
	return &unitOfWork{client: client}
}

func (u *unitOfWork) WithinTransaction(ctx context.Context, fn func(repository.Repositories) error) error {
	if fn == nil {
		return domain.Wrap(domain.KindValidation, "transaction callback is required", nil)
	}

	tx, err := u.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}

	repos := repository.Repositories{
		Users:              NewUserRepository(tx.Client()),
		ExternalIdentities: NewExternalIdentityRepository(tx.Client()),
		Sessions:           &sessionRepository{client: tx.Client(), inTransaction: true},
	}
	if err := fn(repos); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return mapEntError(err)
	}
	return nil
}
