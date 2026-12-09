package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type StorageCheck struct{ ent.Schema }

func (StorageCheck) Fields() []ent.Field {
	return []ent.Field{
		field.Int("bucket_id").Positive().Immutable(),
		field.Time("slot").Immutable(),
		field.Time("checked_at").Optional().Nillable(),
		field.Time("lease_until").Optional().Nillable(),
		field.String("lease_token").Default(""),
		field.Bool("success").Default(false),
		field.Int("duration_ms").Default(0).NonNegative(),
		field.String("message").Default("").MaxLen(255),
	}
}

func (StorageCheck) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("bucket", StorageBucket.Type).Ref("checks").Field("bucket_id").Required().Unique().Immutable(),
	}
}

func (StorageCheck) Indexes() []ent.Index {
	return []ent.Index{index.Fields("bucket_id", "slot").Unique(), index.Fields("slot")}
}
