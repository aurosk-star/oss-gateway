package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type LoginEvent struct{ ent.Schema }

func (LoginEvent) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Positive().Immutable(),
		field.Enum("method").Values("password", "oidc", "cas").Immutable(),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (LoginEvent) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("login_events").Field("user_id").Unique().Required().Immutable(),
	}
}

func (LoginEvent) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "created_at"), index.Fields("created_at")}
}
