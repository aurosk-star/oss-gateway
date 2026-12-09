package service

import (
	"context"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

// SEOSettingsService returns the public SEO settings snapshot.
type SEOSettingsService interface {
	SEOSettings(context.Context) (domain.SEOSettings, error)
}

type seoSettingsService struct {
	repository repository.SEOSettingsRepository
}

func NewSEOSettingsService(repository repository.SEOSettingsRepository) SEOSettingsService {
	return &seoSettingsService{repository: repository}
}

func (s *seoSettingsService) SEOSettings(ctx context.Context) (domain.SEOSettings, error) {
	return s.repository.Get(ctx)
}
