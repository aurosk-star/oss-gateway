package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ReplicaTask is the durable outbox for storage copy and deletion operations.
// lease_token and operation_version reject a late worker completion.
type ReplicaTask struct{ ent.Schema }

func (ReplicaTask) Fields() []ent.Field {
	return []ent.Field{
		field.Int("image_id").Positive().Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.String("operation").NotEmpty().Immutable(),
		field.String("idempotency_key").NotEmpty().Unique().Immutable(),
		field.String("status").Default("pending"),
		field.Int("attempts").Default(0).NonNegative(),
		field.Time("next_attempt_at").Default(time.Now),
		field.String("lease_token").Default(""),
		field.Time("lease_until").Optional().Nillable(),
		field.Int("operation_version").Default(1).Positive(),
		field.String("last_error").Default(""),
		field.JSON("cleanup_artifacts", map[string]any{}).Optional().Sensitive(),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (ReplicaTask) Indexes() []ent.Index {
	return []ent.Index{index.Fields("status", "next_attempt_at"), index.Fields("image_id", "bucket_id")}
}
