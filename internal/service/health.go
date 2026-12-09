package service

import (
	"context"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type HealthService interface {
	Check(context.Context) (domain.Health, error)
}

type healthService struct{ repository repository.HealthRepository }

func NewHealthService(repository repository.HealthRepository) HealthService {
	return &healthService{repository: repository}
}

func (s *healthService) Check(ctx context.Context) (domain.Health, error) {
	if err := s.repository.Ping(ctx); err != nil {
		return domain.Health{}, domain.Wrap(domain.KindUnavailable, "database unavailable", err)
	}
	return domain.Health{Status: "ok", Database: "ok"}, nil
}
