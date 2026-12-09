package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type SettingsService struct {
	auth         repository.SettingsEditor
	seo          repository.SEOSettingsEditor
	cipher       SecretCipher
	appURL       string
	credentials  repository.APICredentialRepository
	verification *HumanVerification
}

func NewSettingsService(auth repository.SettingsEditor, seo repository.SEOSettingsEditor, cipher SecretCipher, appURL string, credentials repository.APICredentialRepository, verification *HumanVerification) *SettingsService {
	return &SettingsService{auth: auth, seo: seo, cipher: cipher, appURL: appURL, credentials: credentials, verification: verification}
}

type SettingMetadata struct {
	Permission  string  `json:"permission"`
	Type        string  `json:"type,omitempty"`
	Default     float64 `json:"default"`
	Min         int64   `json:"min"`
	Max         int64   `json:"max,omitempty"`
	Description string  `json:"description,omitempty"`
}

type SettingsSnapshot struct {
	Data        map[string]any
	Permissions []string
	Metadata    map[string]SettingMetadata
	Writable    []string
}

type settingField struct {
	permission string
	superOnly  bool
	sensitive  bool
	read       func(*domain.AuthSettings) any
	write      func(*SettingsService, *domain.AuthSettings, json.RawMessage) error
}

func configField[T any](permission string, superOnly bool, target func(*domain.AuthSettings) *T, valid func(T) bool) settingField {
	return settingField{
		permission: permission, superOnly: superOnly,
		read: func(settings *domain.AuthSettings) any { return *target(settings) },
		write: func(_ *SettingsService, settings *domain.AuthSettings, raw json.RawMessage) error {
			var value T
			if err := json.Unmarshal(raw, &value); err != nil || (valid != nil && !valid(value)) {
				return invalidSetting()
			}
			*target(settings) = value
			return nil
		},
	}
}

func secretField(superOnly bool, target func(*domain.AuthSettings) *string) settingField {
	return settingField{
		permission: "setting:security", superOnly: superOnly, sensitive: true,
		read: func(settings *domain.AuthSettings) any { return strings.TrimSpace(*target(settings)) != "" },
		write: func(s *SettingsService, settings *domain.AuthSettings, raw json.RawMessage) error {
			var secret string
			if err := json.Unmarshal(raw, &secret); err != nil || len(secret) > 2048 {
				return invalidSetting()
			}
			secret = strings.TrimSpace(secret)
			if secret == "" || secret == "******" {
				return nil
			}
			encrypted, err := s.cipher.Encrypt(secret)
			if err != nil {
				return domain.Wrap(domain.KindInternal, "设置加密失败", err)
			}
			*target(settings) = encrypted
			return nil
		},
	}
}

func invalidSetting() error {
	return domain.Wrap(domain.KindValidation, "设置值无效", nil)
}

func boundedInt(min, max int) func(int) bool {
	return func(value int) bool { return value >= min && value <= max }
}

func boundedString(max int) func(string) bool {
	return func(value string) bool { return len(value) <= max }
}

func validProviderURL(value string) bool {
	return value == "" || normalizeServer(value) != ""
}

func validMode(value string) bool {
	return value == "" || value == "none" || value == "turnstile" || value == "cappow"
}

var settingFields = map[string]settingField{
	"tourist":                   configField("setting:security", false, func(s *domain.AuthSettings) *bool { return &s.Tourist }, nil),
	"start_register":            configField("setting:security", false, func(s *domain.AuthSettings) *bool { return &s.StartRegister }, nil),
	"start_api":                 configField("setting:api", false, func(s *domain.AuthSettings) *bool { return &s.StartAPI }, nil),
	"pow_verify":                configField("setting:security", false, func(s *domain.AuthSettings) *bool { return &s.PowVerify }, nil),
	"verify_method":             configField("setting:security", false, func(s *domain.AuthSettings) *string { return &s.VerifyMethod }, validMode),
	"turnstile_site_key":        configField("setting:security", false, func(s *domain.AuthSettings) *string { return &s.TurnstileSiteKey }, func(v string) bool { return v == "" || ValidTurnstileSiteKey(v) }),
	"turnstile_secret_key":      secretField(false, func(s *domain.AuthSettings) *string { return &s.TurnstileSecretCiphertext }),
	"cappow_difficulty":         configField("setting:security", false, func(s *domain.AuthSettings) *int { return &s.CappowDifficulty }, boundedInt(1, MaxCappowDifficulty)),
	"oidc_enable":               configField("setting:security", true, func(s *domain.AuthSettings) *bool { return &s.OIDCEnable }, nil),
	"oidc_issuer":               configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCIssuer }, validProviderURL),
	"oidc_client_id":            configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCClientID }, boundedString(512)),
	"oidc_client_secret":        secretField(true, func(s *domain.AuthSettings) *string { return &s.OIDCClientSecretCiphertext }),
	"oidc_redirect_url":         configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCRedirectURL }, boundedString(2048)),
	"oidc_username_claim":       configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCUsernameClaim }, boundedString(128)),
	"oidc_display_name":         configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCDisplayName }, func(v string) bool { return len([]rune(v)) <= 40 }),
	"oidc_auto_provision":       configField("setting:security", true, func(s *domain.AuthSettings) *bool { return &s.OIDCAutoProvision }, nil),
	"oidc_super_admin_username": configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.OIDCSuperAdminUsername }, boundedString(255)),
	"cas_enable":                configField("setting:security", true, func(s *domain.AuthSettings) *bool { return &s.CASEnable }, nil),
	"cas_server_url":            configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.CASServerURL }, validProviderURL),
	"cas_service_url":           configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.CASServiceURL }, boundedString(2048)),
	"cas_display_name":          configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.CASDisplayName }, func(v string) bool { return len([]rune(v)) <= 40 }),
	"cas_auto_provision":        configField("setting:security", true, func(s *domain.AuthSettings) *bool { return &s.CASAutoProvision }, nil),
	"cas_super_admin_username":  configField("setting:security", true, func(s *domain.AuthSettings) *string { return &s.CASSuperAdminUsername }, boundedString(255)),
	"default_storage":           configField("setting:upload", false, func(s *domain.AuthSettings) *int { return &s.DefaultStorageID }, boundedInt(1, 1<<31-1)),
	"guest_storage":             configField("setting:upload", false, func(s *domain.AuthSettings) *int { return &s.GuestStorageID }, boundedInt(0, 1<<31-1)),
	"multi_storage_sync":        configField("setting:upload", false, func(s *domain.AuthSettings) *bool { return &s.MultiStorageSync }, nil),
	"encrypted_storage":         configField("setting:upload", false, func(s *domain.AuthSettings) *bool { return &s.EncryptedStorage }, nil),
	"save_webp":                 configField("setting:image", false, func(s *domain.AuthSettings) *bool { return &s.SaveWebP }, nil),
	"thumbnail":                 configField("setting:image", false, func(s *domain.AuthSettings) *bool { return &s.Thumbnail }, nil),
	"compress_image":            configField("setting:image", false, func(s *domain.AuthSettings) *bool { return &s.CompressImage }, nil),
	"watermark_enable":          configField("setting:image", false, func(s *domain.AuthSettings) *bool { return &s.Watermark.Enabled }, nil),
	"watermark_text":            configField("setting:image", false, func(s *domain.AuthSettings) *string { return &s.Watermark.Text }, domain.ValidWatermarkText),
	"watermark_pos":             configField("setting:image", false, func(s *domain.AuthSettings) *string { return &s.Watermark.Position }, domain.ValidWatermarkPosition),
	"watermark_size":            configField("setting:image", false, func(s *domain.AuthSettings) *int { return &s.Watermark.Size }, boundedInt(1, 10)),
	"watermark_color":           configField("setting:image", false, func(s *domain.AuthSettings) *string { return &s.Watermark.Color }, domain.ValidWatermarkColor),
	"watermark_opac":            configField("setting:image", false, func(s *domain.AuthSettings) *float64 { return &s.Watermark.Opacity }, func(v float64) bool { return v >= 0 && v <= 1 }),
	"max_file_size":             configField("setting:upload", false, func(s *domain.AuthSettings) *int64 { return &s.MaxFileSize }, func(v int64) bool { return v > 0 && v <= 32*1024*1024 }),
	"file_upload_max_size":      configField("setting:upload", false, func(s *domain.AuthSettings) *int64 { return &s.FileUploadMaxSize }, func(v int64) bool { return v > 0 && v <= domain.MaxFileUploadSize }),
	"file_upload_allowed_types": configField("setting:upload", false, func(s *domain.AuthSettings) *string { return &s.FileUploadAllowedTypes }, domain.ValidFileUploadTypes),
	"default_user_quota":        configField("setting:upload", false, func(s *domain.AuthSettings) *int64 { return &s.DefaultUserQuota }, func(v int64) bool { return v >= 0 && v <= 1<<50 }),
	"max_upload_files":          configField("setting:upload", false, func(s *domain.AuthSettings) *int { return &s.MaxUploadFiles }, boundedInt(1, 50)),
	"tag_max_length":            configField("setting:upload", false, func(s *domain.AuthSettings) *int { return &s.TagMaxLength }, boundedInt(1, 50)),
	"random_graph":              configField("setting:api", false, func(s *domain.AuthSettings) *bool { return &s.RandomGraph }, nil),
	"random_image_limit":        configField("setting:api", false, func(s *domain.AuthSettings) *int { return &s.RandomImageLimit }, boundedInt(1, 100)),
	"allowed_types":             configField("setting:upload", false, func(s *domain.AuthSettings) *string { return &s.AllowedTypes }, boundedString(2048)),
	"default_path": configField("setting:upload", false, func(s *domain.AuthSettings) *string { return &s.DefaultPath }, func(v string) bool {
		return len(v) <= 512 && (v == "/uploads" || strings.HasPrefix(v, "/uploads/")) && !strings.Contains(v, "..") && !strings.ContainsAny(v, "\\\x00?#")
	}),
	"referer_white_enable": configField("setting:security", false, func(s *domain.AuthSettings) *bool { return &s.RefererWhiteEnable }, nil),
	"referer_allow_empty":  configField("setting:security", false, func(s *domain.AuthSettings) *bool { return &s.RefererAllowEmpty }, nil),
	"referer_white_list":   configField("setting:security", false, func(s *domain.AuthSettings) *string { return &s.RefererWhiteList }, boundedString(8192)),
}

var seoKeys = []string{"seo_title", "seo_description", "seo_keywords", "seo_icp", "public_security", "seo_icon"}

var settingPermissions = []string{"setting:list", "setting:upload", "setting:image", "setting:security", "setting:notification", "setting:api", "setting:seo"}

var numericSettingMetadata = map[string]SettingMetadata{
	"watermark_size":       {Type: "integer", Default: domain.DefaultWatermarkSize, Min: 1, Max: 10, Permission: "setting:image", Description: "占图片短边的百分比"},
	"watermark_opac":       {Type: "number", Default: domain.DefaultWatermarkOpacity, Min: 0, Max: 1, Permission: "setting:image", Description: "0 为完全透明，1 为完全不透明"},
	"file_upload_max_size": {Type: "integer", Default: domain.DefaultFileUploadMaxSize, Min: 1, Max: domain.MaxFileUploadSize, Permission: "setting:upload", Description: "单个私有文件上传上限（字节）"},
	"max_upload_files":     {Type: "integer", Default: 10, Min: 1, Max: 50, Permission: "setting:upload", Description: "每次请求最多上传文件数"},
	"tag_max_length":       {Type: "integer", Default: 10, Min: 1, Max: 50, Permission: "setting:upload", Description: "标签最多 Unicode 字符数"},
	"random_image_limit":   {Type: "integer", Default: 20, Min: 1, Max: 100, Permission: "setting:api", Description: "随机图片接口每次最多返回数量"},
	"default_user_quota":   {Type: "integer", Default: 10 << 30, Min: 0, Max: 1 << 50, Permission: "setting:upload", Description: "单账号默认上传配额（字节，0 表示不限）"},
}

func (s *SettingsService) Get(ctx context.Context, principal domain.Principal, keys []string) (SettingsSnapshot, error) {
	if !principal.CanManagePermission("setting:list") {
		return SettingsSnapshot{}, domain.Wrap(domain.KindForbidden, "无权查看设置", nil)
	}
	auth, err := s.auth.Get(ctx)
	if err != nil {
		return SettingsSnapshot{}, err
	}
	result := SettingsSnapshot{Data: map[string]any{}, Metadata: map[string]SettingMetadata{}, Permissions: []string{}, Writable: []string{}}
	selected := make(map[string]bool, len(keys))
	for _, key := range keys {
		selected[key] = true
	}
	includes := func(key string) bool { return len(keys) == 0 || selected[key] }
	allowed := func(permission string) bool {
		return principal.Role == domain.RoleAdmin || principal.CanManagePermission(permission)
	}
	for _, permission := range settingPermissions {
		if allowed(permission) {
			result.Permissions = append(result.Permissions, permission)
		}
	}
	for key, field := range settingFields {
		if !allowed(field.permission) || (field.superOnly && !principal.IsSuperAdmin()) {
			continue
		}
		if includes(key) && settingsWritable(principal, field.permission, field.superOnly) {
			result.Writable = append(result.Writable, key)
		}
		if metadata, ok := numericSettingMetadata[key]; ok {
			result.Metadata[key] = metadata
		}
		if field.sensitive {
			configuredKey := key + "_configured"
			if len(keys) == 0 || selected[key] || selected[configuredKey] {
				result.Data[configuredKey] = field.read(&auth)
			}
			continue
		}
		if len(keys) == 0 || selected[key] {
			result.Data[key] = field.read(&auth)
		}
	}
	if allowed("setting:security") && includes("verify_method_effective") {
		method, _ := s.verification.PublicSettings(auth)
		result.Data["verify_method_effective"] = method
	}
	if allowed("setting:api") && (includes("api_credentials") || includes("api_token_configured")) {
		if err := s.addCredentialMetadata(ctx, principal, auth, result.Data, includes); err != nil {
			return SettingsSnapshot{}, err
		}
	}
	if allowed("setting:security") && principal.IsSuperAdmin() && (len(keys) == 0 || selected["oidc_scopes"]) {
		result.Data["oidc_scopes"] = strings.Join(auth.OIDCScopes, " ")
		result.Writable = append(result.Writable, "oidc_scopes")
	}
	if principal.IsSuperAdmin() {
		external := externalAuthService{deps: ExternalAuthServiceDeps{AppURL: s.appURL}}
		for key, value := range map[string]string{
			"oidc_redirect_url_effective": external.normalizeCallback(auth.OIDCRedirectURL, "/api/auth/oidc/callback", "state", "code", "error", "error_description"),
			"cas_service_url_effective":   external.normalizeCallback(auth.CASServiceURL, "/api/auth/cas/callback", "state", "ticket"),
		} {
			if value != "" && (len(keys) == 0 || selected[key]) {
				result.Data[key] = value
			}
		}
	}
	if allowed("setting:seo") {
		seo, err := s.seo.Get(ctx)
		if err != nil {
			return SettingsSnapshot{}, err
		}
		values := []string{seo.SEOTitle, seo.SEODescription, seo.SEOKeywords, seo.SEOICP, seo.PublicSecurity, seo.SEOIcon}
		for i, key := range seoKeys {
			if len(keys) == 0 || selected[key] {
				result.Data[key] = values[i]
				if settingsWritable(principal, "setting:seo", false) {
					result.Writable = append(result.Writable, key)
				}
			}
		}
	}
	slices.Sort(result.Writable)
	return result, nil
}

func settingsWritable(principal domain.Principal, permission string, superOnly bool) bool {
	if superOnly {
		return principal.IsSuperAdmin()
	}
	return principal.CanManagePermission(permission)
}

func (s *SettingsService) Update(ctx context.Context, principal domain.Principal, key string, raw json.RawMessage) error {
	return s.UpdateBatch(ctx, principal, map[string]json.RawMessage{key: raw})
}

func (s *SettingsService) UpdateBatch(ctx context.Context, principal domain.Principal, changes map[string]json.RawMessage) error {
	if !principal.CanManage() {
		return domain.Wrap(domain.KindForbidden, "无权修改设置", nil)
	}
	if len(changes) == 0 || len(changes) > len(settingFields)+len(seoKeys)+1 {
		return invalidSetting()
	}

	keys := slices.Sorted(maps.Keys(changes))
	seo := make(map[string]string)
	for _, key := range keys {
		raw := changes[key]
		if len(raw) == 0 || string(raw) == "null" {
			return invalidSetting()
		}
		switch {
		case slices.Contains(seoKeys, key):
			if !settingsWritable(principal, "setting:seo", false) {
				return domain.Wrap(domain.KindForbidden, "无权修改设置", nil)
			}
			var value string
			if err := json.Unmarshal(raw, &value); err != nil || len(value) > 8192 {
				return invalidSetting()
			}
			seo[key] = value
		case key == "oidc_scopes":
			if !principal.IsSuperAdmin() {
				return domain.Wrap(domain.KindForbidden, "该设置项仅超级管理员可修改", nil)
			}
		default:
			field, ok := settingFields[key]
			if !ok {
				return domain.Wrap(domain.KindValidation, fmt.Sprintf("未知的设置项 %q", key), nil)
			}
			if !settingsWritable(principal, field.permission, field.superOnly) {
				return domain.Wrap(domain.KindForbidden, "无权修改设置", nil)
			}
		}
	}
	if len(seo) > 0 {
		if len(seo) != len(changes) {
			return domain.Wrap(domain.KindValidation, "站点信息需要单独保存", nil)
		}
		return s.seo.Set(ctx, seo)
	}

	return s.auth.Update(ctx, func(settings *domain.AuthSettings) error {
		for _, key := range keys {
			if err := s.writeAuthSetting(settings, key, changes[key]); err != nil {
				return err
			}
		}
		external := externalAuthService{deps: ExternalAuthServiceDeps{AppURL: s.appURL, SecretCipher: s.cipher}}
		for _, key := range keys {
			switch key {
			case "oidc_enable":
				if settings.OIDCEnable {
					if _, ready := external.oidcConfig(*settings); !ready {
						return invalidSetting()
					}
				}
			case "cas_enable":
				if settings.CASEnable {
					if _, _, ready := external.casConfig(*settings, ""); !ready {
						return invalidSetting()
					}
				}
			case "oidc_redirect_url":
				if external.normalizeCallback(settings.OIDCRedirectURL, "/api/auth/oidc/callback", "state", "code", "error", "error_description") == "" {
					return invalidSetting()
				}
			case "cas_service_url":
				if external.normalizeCallback(settings.CASServiceURL, "/api/auth/cas/callback", "state", "ticket") == "" {
					return invalidSetting()
				}
			}
		}
		return nil
	})
}

func (s *SettingsService) writeAuthSetting(settings *domain.AuthSettings, key string, raw json.RawMessage) error {
	if key != "oidc_scopes" {
		return settingFields[key].write(s, settings, raw)
	}
	var scopes string
	if err := json.Unmarshal(raw, &scopes); err != nil || len(scopes) > 1024 {
		return invalidSetting()
	}
	values := normalizeScopes(strings.Fields(scopes))
	if len(values) == 0 {
		return invalidSetting()
	}
	settings.OIDCScopes = values
	return nil
}

func (s *SettingsService) addCredentialMetadata(ctx context.Context, principal domain.Principal, auth domain.AuthSettings, data map[string]any, includes func(string) bool) error {
	current, err := s.credentials.Current(ctx)
	if err != nil && !domain.IsKind(err, domain.KindNotFound) {
		return err
	}
	visible := err == nil && (principal.Role == domain.RoleAdmin || current.OwnerID == principal.UserID)
	if includes("api_token_configured") {
		data["api_token_configured"] = visible && (current.ExpiresAt == nil || current.ExpiresAt.After(time.Now()))
		if principal.IsSuperAdmin() && !visible && auth.APITokenHash != "" {
			managed, err := s.credentials.Exists(ctx)
			if err != nil {
				return err
			}
			data["api_token_configured"] = !managed
		}
	}
	if includes("api_credentials") {
		items := []map[string]any{}
		if visible {
			expiresAt := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
			if current.ExpiresAt != nil {
				expiresAt = *current.ExpiresAt
			}
			items = append(items, map[string]any{
				"owner_id": current.OwnerID, "scopes": current.Scopes, "expires_at": expiresAt,
				"never_expires": current.ExpiresAt == nil, "expiry_spec": current.ExpirySpec, "created_at": current.CreatedAt,
			})
		}
		data["api_credentials"] = items
	}
	return nil
}
