package repository

import (
	"context"

	"oneimg/internal/domain"
)

type SettingsEditor interface {
	AuthSettingsRepository
	Update(context.Context, func(*domain.AuthSettings) error) error
}

type SEOSettingsEditor interface {
	SEOSettingsRepository
	Set(context.Context, map[string]string) error
}
