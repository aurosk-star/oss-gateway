package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"oneimg/internal/domain"
)

type AuthSetting struct{ ent.Schema }

func (AuthSetting) Fields() []ent.Field {
	return []ent.Field{
		field.Int("id").Default(1).Immutable(),
		field.Bool("multi_storage_sync").Default(false),
		field.Int("guest_storage_id").Default(0),
		field.Int("default_storage_id").Default(1),
		field.Int64("default_user_quota").Default(10 * 1024 * 1024 * 1024),
		field.Int64("max_file_size").Default(10 * 1024 * 1024),
		field.Int64("file_upload_max_size").Default(domain.DefaultFileUploadMaxSize),
		field.String("file_upload_allowed_types").Default(domain.DefaultFileUploadTypes).MaxLen(2048),
		field.Int("max_upload_files").Default(10),
		field.Int("tag_max_length").Default(10),
		field.Int("random_image_limit").Default(20),
		field.Bool("random_graph").Default(false),
		field.JSON("random_graph_user_ids", []int{}).Optional(),
		field.JSON("random_graph_tag_ids", []int{}).Optional(),
		field.String("allowed_types").Default("image/jpeg,image/png,image/gif,image/webp"),
		field.String("default_path").Default("/uploads/{year}/{moon}"),
		field.Bool("referer_white_enable").Default(false),
		field.Bool("referer_allow_empty").Default(true),
		field.String("referer_white_list").Default(""),
		field.Bool("encrypted_storage").Default(false),
		field.Bool("save_webp").Default(true),
		field.Bool("thumbnail").Default(true),
		field.Bool("compress_image").Default(false),
		field.Bool("watermark_enable").Default(false),
		field.String("watermark_text").Default(domain.DefaultWatermarkText).MaxLen(domain.MaxWatermarkTextBytes),
		field.String("watermark_pos").Default(domain.DefaultWatermarkPosition).MaxLen(16),
		field.Int("watermark_size").Default(domain.DefaultWatermarkSize),
		field.String("watermark_color").Default(domain.DefaultWatermarkColor).MaxLen(7),
		field.Float("watermark_opac").Default(domain.DefaultWatermarkOpacity),
		field.Bool("tourist").Default(false),
		field.Bool("start_register").Default(false),
		field.Bool("start_api").Default(false),
		field.String("api_token_hash").Default("").Sensitive(),
		field.Bool("pow_verify").Default(false),
		field.String("verify_method").Default("").MaxLen(16),
		field.String("turnstile_site_key").Default("").MaxLen(512),
		field.String("turnstile_secret_ciphertext").Default("").MaxLen(4096).Sensitive(),
		field.Int("cappow_difficulty").Default(4),
		field.Bool("oidc_enable").Default(false),
		field.String("oidc_issuer").Default("").MaxLen(2048),
		field.String("oidc_client_id").Default("").MaxLen(512),
		field.String("oidc_client_secret_ciphertext").Default("").MaxLen(4096).Sensitive(),
		field.String("oidc_redirect_url").Default("").MaxLen(2048),
		field.String("oidc_scopes").Default("openid profile email").MaxLen(1024),
		field.String("oidc_username_claim").Default("preferred_username").MaxLen(128),
		field.String("oidc_display_name").Default("OIDC 登录").MaxLen(40),
		field.Bool("oidc_auto_provision").Default(true),
		field.String("oidc_super_admin_username").Default("").MaxLen(255),
		field.Bool("cas_enable").Default(false),
		field.String("cas_server_url").Default("").MaxLen(2048),
		field.String("cas_service_url").Default("").MaxLen(2048),
		field.String("cas_display_name").Default("CAS 登录").MaxLen(40),
		field.Bool("cas_auto_provision").Default(true),
		field.String("cas_super_admin_username").Default("").MaxLen(255),
		field.Int("session_epoch").Default(0),
	}
}
