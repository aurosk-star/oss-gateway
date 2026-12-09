package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// LocalUpload tracks objects written before their image is published.
type LocalUpload struct{ ent.Schema }

func (LocalUpload) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.String("object_key").NotEmpty().Immutable(),
		field.String("thumbnail_key").Default("").Immutable(),
		field.Time("expires_at").Immutable(),
		field.Int("bucket_id").Default(1).Positive().Immutable(),
		field.Int64("original_bytes").Default(0).NonNegative().Immutable(),
		field.Int64("thumbnail_bytes").Default(0).NonNegative().Immutable(),
		field.JSON("metadata", map[string]any{}).Optional(),
		field.Bool("expired").Default(false),
		field.Time("cleanup_after").Optional().Nillable(),
	}
}

func (LocalUpload) Indexes() []ent.Index {
	return []ent.Index{index.Fields("expires_at"), index.Fields("bucket_id")}
}
