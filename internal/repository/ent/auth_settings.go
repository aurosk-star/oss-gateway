package ent

import (
	"context"
	"strings"

	entsql "entgo.io/ent/dialect/sql"

	generated "oneimg/ent"
	"oneimg/ent/storagebucket"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type authSettingsRepository struct{ client *generated.Client }

func NewAuthSettingsRepository(client *generated.Client) repository.SettingsEditor {
	return &authSettingsRepository{client: client}
}

func (r *authSettingsRepository) Get(ctx context.Context) (domain.AuthSettings, error) {
	settings, err := r.client.AuthSetting.Get(ctx, 1)
	if generated.IsNotFound(err) {
		settings, err = r.client.AuthSetting.Create().SetID(1).Save(ctx)
		if generated.IsConstraintError(err) {
			settings, err = r.client.AuthSetting.Get(ctx, 1)
		}
	}
	if err != nil {
		return domain.AuthSettings{}, mapEntError(err)
	}
	return mapAuthSettings(settings), nil
}

func (r *authSettingsRepository) Save(ctx context.Context, settings domain.AuthSettings) error {
	return r.Update(ctx, func(value *domain.AuthSettings) error { *value = settings; return nil })
}

func (r *authSettingsRepository) Update(ctx context.Context, change func(*domain.AuthSettings) error) error {
	if _, err := r.Get(ctx); err != nil {
		return err
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	current, err := tx.AuthSetting.Query().Where(func(s *entsql.Selector) {
		s.Where(entsql.EQ(s.C("id"), 1))
		s.ForUpdate()
	}).Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	settings := mapAuthSettings(current)
	if err := change(&settings); err != nil {
		return err
	}
	for _, target := range []struct{ previous, next int }{
		{current.DefaultStorageID, settings.DefaultStorageID},
		{current.GuestStorageID, settings.GuestStorageID},
	} {
		if target.next <= 0 || target.previous == target.next {
			continue
		}
		bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(target.next)).ForShare().Only(ctx)
		if generated.IsNotFound(err) || err == nil && bucket.Disabled {
			return domain.Wrap(domain.KindValidation, "存储源不存在或已停用", nil)
		}
		if err != nil {
			return mapEntError(err)
		}
	}
	_, err = tx.AuthSetting.UpdateOne(current).
		SetMultiStorageSync(settings.MultiStorageSync).
		SetGuestStorageID(settings.GuestStorageID).
		SetDefaultStorageID(settings.DefaultStorageID).
		SetDefaultUserQuota(settings.DefaultUserQuota).
		SetMaxFileSize(settings.MaxFileSize).
		SetFileUploadMaxSize(settings.FileUploadMaxSize).
		SetFileUploadAllowedTypes(settings.FileUploadAllowedTypes).
		SetMaxUploadFiles(settings.MaxUploadFiles).
		SetTagMaxLength(settings.TagMaxLength).
		SetRandomImageLimit(settings.RandomImageLimit).
		SetRandomGraph(settings.RandomGraph).
		SetRandomGraphUserIds(settings.RandomGraphUserIDs).
		SetRandomGraphTagIds(settings.RandomGraphTagIDs).
		SetAllowedTypes(settings.AllowedTypes).
		SetDefaultPath(settings.DefaultPath).
		SetRefererWhiteEnable(settings.RefererWhiteEnable).
		SetRefererAllowEmpty(settings.RefererAllowEmpty).
		SetRefererWhiteList(settings.RefererWhiteList).
		SetEncryptedStorage(settings.EncryptedStorage).
		SetSaveWebp(settings.SaveWebP).
		SetThumbnail(settings.Thumbnail).
		SetCompressImage(settings.CompressImage).
		SetWatermarkEnable(settings.Watermark.Enabled).
		SetWatermarkText(settings.Watermark.Text).
		SetWatermarkPos(settings.Watermark.Position).
		SetWatermarkSize(settings.Watermark.Size).
		SetWatermarkColor(settings.Watermark.Color).
		SetWatermarkOpac(settings.Watermark.Opacity).
		SetTourist(settings.Tourist).
		SetStartRegister(settings.StartRegister).
		SetStartAPI(settings.StartAPI).
		SetAPITokenHash(settings.APITokenHash).
		SetPowVerify(settings.PowVerify).
		SetVerifyMethod(settings.VerifyMethod).
		SetTurnstileSiteKey(settings.TurnstileSiteKey).
		SetTurnstileSecretCiphertext(settings.TurnstileSecretCiphertext).
		SetCappowDifficulty(settings.CappowDifficulty).
		SetOidcEnable(settings.OIDCEnable).
		SetOidcIssuer(settings.OIDCIssuer).
		SetOidcClientID(settings.OIDCClientID).
		SetOidcClientSecretCiphertext(settings.OIDCClientSecretCiphertext).
		SetOidcRedirectURL(settings.OIDCRedirectURL).
		SetOidcScopes(strings.Join(settings.OIDCScopes, " ")).
		SetOidcUsernameClaim(settings.OIDCUsernameClaim).
		SetOidcDisplayName(settings.OIDCDisplayName).
		SetOidcAutoProvision(settings.OIDCAutoProvision).
		SetOidcSuperAdminUsername(settings.OIDCSuperAdminUsername).
		SetCasEnable(settings.CASEnable).
		SetCasServerURL(settings.CASServerURL).
		SetCasServiceURL(settings.CASServiceURL).
		SetCasDisplayName(settings.CASDisplayName).
		SetCasAutoProvision(settings.CASAutoProvision).
		SetCasSuperAdminUsername(settings.CASSuperAdminUsername).
		Save(ctx)
	if err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func mapAuthSettings(value *generated.AuthSetting) domain.AuthSettings {
	return domain.AuthSettings{
		MultiStorageSync: value.MultiStorageSync, GuestStorageID: value.GuestStorageID,
		DefaultStorageID: value.DefaultStorageID, DefaultUserQuota: value.DefaultUserQuota,
		MaxFileSize: value.MaxFileSize, MaxUploadFiles: value.MaxUploadFiles,
		FileUploadMaxSize: value.FileUploadMaxSize, FileUploadAllowedTypes: value.FileUploadAllowedTypes,
		TagMaxLength: value.TagMaxLength, RandomImageLimit: value.RandomImageLimit,
		RandomGraph: value.RandomGraph, RandomGraphUserIDs: value.RandomGraphUserIds, RandomGraphTagIDs: value.RandomGraphTagIds,
		AllowedTypes: value.AllowedTypes, DefaultPath: value.DefaultPath,
		RefererWhiteEnable: value.RefererWhiteEnable, RefererAllowEmpty: value.RefererAllowEmpty, RefererWhiteList: value.RefererWhiteList,
		EncryptedStorage: value.EncryptedStorage,
		SaveWebP:         value.SaveWebp, Thumbnail: value.Thumbnail, CompressImage: value.CompressImage,
		Watermark: domain.ImageWatermark{
			Enabled: value.WatermarkEnable, Text: value.WatermarkText, Position: value.WatermarkPos,
			Size: value.WatermarkSize, Color: value.WatermarkColor, Opacity: value.WatermarkOpac,
		},

		Tourist: value.Tourist, StartRegister: value.StartRegister, StartAPI: value.StartAPI,
		APITokenHash: value.APITokenHash, PowVerify: value.PowVerify,
		VerifyMethod: value.VerifyMethod, TurnstileSiteKey: value.TurnstileSiteKey,
		TurnstileSecretCiphertext: value.TurnstileSecretCiphertext, CappowDifficulty: value.CappowDifficulty,
		OIDCEnable: value.OidcEnable, OIDCIssuer: value.OidcIssuer, OIDCClientID: value.OidcClientID,
		OIDCClientSecretCiphertext: value.OidcClientSecretCiphertext, OIDCRedirectURL: value.OidcRedirectURL,
		OIDCScopes: strings.Fields(value.OidcScopes), OIDCUsernameClaim: value.OidcUsernameClaim,
		OIDCDisplayName: value.OidcDisplayName, OIDCAutoProvision: value.OidcAutoProvision,
		OIDCSuperAdminUsername: value.OidcSuperAdminUsername, CASEnable: value.CasEnable,
		CASServerURL: value.CasServerURL, CASServiceURL: value.CasServiceURL, CASDisplayName: value.CasDisplayName,
		CASAutoProvision: value.CasAutoProvision, CASSuperAdminUsername: value.CasSuperAdminUsername,
	}
}
