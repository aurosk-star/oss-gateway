package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type S3MultipartUpload struct{ ent.Schema }

func (S3MultipartUpload) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.Int("owner_id").Positive().Immutable(),
		field.Int("s3_bucket_id").Positive().Immutable(),
		field.String("object_key").NotEmpty().Immutable(),
		field.String("content_type").Default("").Immutable(),
		field.JSON("metadata", map[string]string{}).Optional().Immutable(),
		field.String("status").Default("active"),
		field.Int64("reserved_size").NonNegative().Default(0),
		field.String("fingerprint").Default(""),
		field.String("attempt").Default(""),
		field.Time("lease_until").Optional().Nillable(),
		field.String("result_etag").Default(""),
		field.Int("result_file_id").Optional().Nillable(),
		field.Time("expires_at"),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (S3MultipartUpload) Edges() []ent.Edge {
	return []ent.Edge{edge.To("parts", S3MultipartPart.Type)}
}

func (S3MultipartUpload) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("owner_id", "status"),
		index.Fields("s3_bucket_id", "object_key", "id"),
		index.Fields("expires_at"),
	}
}
