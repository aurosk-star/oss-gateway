package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type seoSettingsRepository struct{ client *generated.Client }

// NewSEOSettingsRepository creates the Ent-backed public SEO settings reader.
func NewSEOSettingsRepository(client *generated.Client) repository.SEOSettingsEditor {
	return &seoSettingsRepository{client: client}
}

func (r *seoSettingsRepository) Get(ctx context.Context) (domain.SEOSettings, error) {
	const singletonID = 1
	setting, err := r.client.SiteSetting.Get(ctx, singletonID)
	if generated.IsNotFound(err) {
		setting, err = r.client.SiteSetting.Create().SetID(singletonID).Save(ctx)
		if generated.IsConstraintError(err) {
			setting, err = r.client.SiteSetting.Get(ctx, singletonID)
		}
	}
	if err != nil {
		return domain.SEOSettings{}, mapEntError(err)
	}
	return mapSEOSettings(setting), nil
}

func mapSEOSettings(value *generated.SiteSetting) domain.SEOSettings {
	return domain.SEOSettings{
		SEOTitle:       value.SeoTitle,
		SEODescription: value.SeoDescription,
		SEOKeywords:    value.SeoKeywords,
		SEOICP:         value.SeoIcp,
		PublicSecurity: value.PublicSecurity,
		SEOIcon:        value.SeoIcon,
	}
}

func (r *seoSettingsRepository) Set(ctx context.Context, changes map[string]string) error {
	if _, err := r.Get(ctx); err != nil {
		return err
	}
	update := r.client.SiteSetting.UpdateOneID(1)
	for key, value := range changes {
		switch key {
		case "seo_title":
			update.SetSeoTitle(value)
		case "seo_description":
			update.SetSeoDescription(value)
		case "seo_keywords":
			update.SetSeoKeywords(value)
		case "seo_icp":
			update.SetSeoIcp(value)
		case "public_security":
			update.SetPublicSecurity(value)
		case "seo_icon":
			update.SetSeoIcon(value)
		default:
			return domain.Wrap(domain.KindValidation, "未知的 SEO 设置项", nil)
		}
	}
	return mapEntError(update.Exec(ctx))
}
