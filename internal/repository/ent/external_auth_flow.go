package ent

import (
	"context"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/externalauthflow"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type externalAuthFlowRepository struct{ client *generated.Client }

// NewExternalAuthFlowRepository creates an Ent-backed external authentication flow repository.
func NewExternalAuthFlowRepository(client *generated.Client) repository.ExternalAuthFlowRepository {
	return &externalAuthFlowRepository{client: client}
}

func (r *externalAuthFlowRepository) Save(ctx context.Context, flow domain.ExternalAuthFlow) error {
	_, err := r.client.ExternalAuthFlow.Create().
		SetStateHash(flow.StateHash).
		SetProvider(flow.Provider).
		SetIssuer(flow.Issuer).
		SetClientID(flow.ClientID).
		SetNonce(flow.Nonce).
		SetCodeVerifier(flow.CodeVerifier).
		SetCallbackURL(flow.CallbackURL).
		SetServiceURL(flow.ServiceURL).
		SetExpiresAt(flow.ExpiresAt).
		SetCreatedAt(flow.CreatedAt).
		Save(ctx)
	return mapEntError(err)
}

func (r *externalAuthFlowRepository) Consume(ctx context.Context, stateHash, provider string) (domain.ExternalAuthFlow, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.ExternalAuthFlow{}, mapEntError(err)
	}
	rollback := func(original error) (domain.ExternalAuthFlow, error) {
		_ = tx.Rollback()
		return domain.ExternalAuthFlow{}, mapEntError(original)
	}

	now := time.Now()
	value, err := tx.ExternalAuthFlow.Query().
		Where(
			externalauthflow.StateHashEQ(stateHash),
			externalauthflow.ProviderEQ(provider),
			externalauthflow.ExpiresAtGT(now),
		).
		Only(ctx)
	if err != nil {
		return rollback(err)
	}
	if err := tx.ExternalAuthFlow.DeleteOneID(value.ID).Exec(ctx); err != nil {
		return rollback(err)
	}
	if err := tx.Commit(); err != nil {
		return rollback(err)
	}
	return mapExternalAuthFlow(value), nil
}

func (r *externalAuthFlowRepository) DeleteExpired(ctx context.Context, before time.Time) error {
	_, err := r.client.ExternalAuthFlow.Delete().
		Where(externalauthflow.ExpiresAtLT(before)).
		Exec(ctx)
	return mapEntError(err)
}

func mapExternalAuthFlow(value *generated.ExternalAuthFlow) domain.ExternalAuthFlow {
	return domain.ExternalAuthFlow{
		StateHash:    value.StateHash,
		Provider:     value.Provider,
		Issuer:       value.Issuer,
		ClientID:     value.ClientID,
		Nonce:        value.Nonce,
		CodeVerifier: value.CodeVerifier,
		CallbackURL:  value.CallbackURL,
		ServiceURL:   value.ServiceURL,
		ExpiresAt:    value.ExpiresAt,
		CreatedAt:    value.CreatedAt,
	}
}
