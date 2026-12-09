package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type StorageBucket struct{ ent.Schema }

func (StorageBucket) Fields() []ent.Field {
	return []ent.Field{
		field.Int("id").Positive().Immutable(),
		field.String("name").NotEmpty(),
		field.String("type").NotEmpty(),
		field.Bool("disabled").Default(false),
		field.Int64("capacity").Default(0).NonNegative(),
		field.Int64("usage").Default(0).NonNegative(),
		field.Int64("reserved").Default(0).NonNegative(),
		field.String("config_ciphertext").Default("").Sensitive(),
		field.String("public_base_url").Default(""),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (StorageBucket) Annotations() []schema.Annotation {
	// The built-in local bucket uses the fixed ID 1.
	return []schema.Annotation{entsql.IncrementStart(2)}
}

func (StorageBucket) Edges() []ent.Edge {
	return []ent.Edge{edge.To("checks", StorageCheck.Type).Annotations(entsql.OnDelete(entsql.Cascade))}
}
