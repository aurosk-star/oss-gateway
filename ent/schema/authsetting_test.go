package schema

import "testing"

func TestAuthSettingSchemaContract(t *testing.T) {
	fields := AuthSetting{}.Fields()
	want := []string{
		"id", "multi_storage_sync", "guest_storage_id", "default_storage_id", "default_user_quota",
		"max_file_size", "file_upload_max_size", "file_upload_allowed_types", "max_upload_files", "tag_max_length", "random_image_limit", "random_graph", "random_graph_user_ids", "random_graph_tag_ids", "allowed_types",
		"default_path", "referer_white_enable", "referer_allow_empty", "referer_white_list", "encrypted_storage",
		"save_webp", "thumbnail", "compress_image",
		"watermark_enable", "watermark_text", "watermark_pos", "watermark_size", "watermark_color", "watermark_opac",
		"tourist", "start_register", "start_api", "api_token_hash", "pow_verify",
		"verify_method", "turnstile_site_key", "turnstile_secret_ciphertext", "cappow_difficulty",
		"oidc_enable", "oidc_issuer", "oidc_client_id", "oidc_client_secret_ciphertext",
		"oidc_redirect_url", "oidc_scopes", "oidc_username_claim", "oidc_display_name",
		"oidc_auto_provision", "oidc_super_admin_username", "cas_enable", "cas_server_url",
		"cas_service_url", "cas_display_name", "cas_auto_provision", "cas_super_admin_username",
		"session_epoch",
	}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		if got := fields[index].Descriptor().Name; got != expected {
			t.Fatalf("field[%d] = %q, want %q", index, got, expected)
		}
	}
	for _, field := range fields {
		switch field.Descriptor().Name {
		case "oidc_client_secret_ciphertext", "turnstile_secret_ciphertext":
			if !field.Descriptor().Sensitive {
				t.Fatalf("%s must be sensitive", field.Descriptor().Name)
			}
		}
	}
}
