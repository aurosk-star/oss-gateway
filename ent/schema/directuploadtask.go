package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// DirectUploadTask tracks a temporary object and its capacity reservation.
type DirectUploadTask struct{ ent.Schema }

func (DirectUploadTask) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Unique().Immutable(),
		field.Int("user_id").Positive().Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.String("client_id").Default(""),
		field.Bool("api_token").Default(false),
		field.Int("folder_id").Default(0).NonNegative(),
		field.JSON("tags", []string{}).Optional(),
		field.JSON("cleanup_artifacts", map[string]int64{}).Optional(),
		field.Int("image_id").Optional().Nillable(),
		field.String("status").Default("created"),
		field.String("object_key").NotEmpty(),
		field.String("filename").NotEmpty(),
		field.String("mime_type").Default("application/octet-stream"),
		field.Int64("declared_size").Positive(),
		field.String("checksum").Default(""),
		field.Int64("reserved_bytes").NonNegative(),
		field.String("provider_upload_id").Default(""),
		field.String("upload_url").Default(""),
		field.Time("expires_at"),
		field.Int("attempts").Default(0).NonNegative(),
		field.String("lease_token").Default(""),
		field.Time("lease_until").Optional().Nillable(),
		field.String("error_code").Default(""),
		field.Bool("retryable").Default(true),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (DirectUploadTask) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "status"), index.Fields("status", "expires_at")}
}
