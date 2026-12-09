package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

type User struct{ ent.Schema }

func (User) Fields() []ent.Field {
	return []ent.Field{
		field.String("username").NotEmpty().MaxLen(255).Unique(),
		field.String("password_hash").NotEmpty().Sensitive(),
		field.Int("auth_version").Default(0),
		field.Int("role").Default(3),
		field.JSON("bucket_permissions", []int{}).Default([]int{}),
		field.JSON("permission_codes", []string{}).Optional().Default([]string{}),
		field.Int64("quota_bytes").Optional().Nillable(),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (User) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("sessions", Session.Type),
		edge.To("external_identities", ExternalIdentity.Type).Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("login_events", LoginEvent.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
