package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	"oneimg/internal/domain"
)

type PrivateFile struct{ ent.Schema }

func (PrivateFile) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Positive().Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.String("object_key").NotEmpty().Unique().Immutable(),
		field.String("filename").NotEmpty().MaxLen(255).Immutable(),
		field.String("mime_type").NotEmpty().MaxLen(255).Immutable(),
		field.Int64("file_size").NonNegative().Immutable(),
		field.Int64("stored_size").Positive().Immutable(),
		field.JSON("storage_parts", []domain.PrivateStoragePart{}).Optional().Sensitive(),
		field.Enum("status").Values("pending", "ready", "deleting").Default("pending"),
		field.Time("cleanup_after").Optional().Nillable(),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (PrivateFile) Edges() []ent.Edge {
	return []ent.Edge{edge.To("shares", FileShare.Type).Annotations(entsql.OnDelete(entsql.Cascade))}
}

func (PrivateFile) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("user_id", "status", "id"),
		index.Fields("bucket_id", "status"),
		index.Fields("status", "cleanup_after"),
	}
}
