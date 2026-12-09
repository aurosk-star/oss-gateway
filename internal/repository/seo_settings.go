package repository

import (
	"context"

	"oneimg/internal/domain"
)

// SEOSettingsRepository reads the singleton public SEO settings row.
// Implementations must create the row with upstream defaults when it is absent.
type SEOSettingsRepository interface {
	Get(context.Context) (domain.SEOSettings, error)
}
