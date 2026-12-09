package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ExternalIdentity struct{ ent.Schema }

func (ExternalIdentity) Fields() []ent.Field {
	return []ent.Field{
		field.String("provider").NotEmpty().MaxLen(16),
		field.String("issuer").NotEmpty().MaxLen(2048),
		field.String("subject").NotEmpty().MaxLen(2048),
		field.String("identity_key").NotEmpty().MaxLen(64).Unique().Sensitive(),
		field.Bool("disabled").Default(false),
		field.String("email").Default("").MaxLen(320),
		field.String("display_name").Default("").MaxLen(255),
		field.Time("last_login_at").Optional(),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (ExternalIdentity) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("external_identities").Unique(),
	}
}

func (ExternalIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("provider", "issuer", "subject").Unique(),
		index.Fields("disabled"),
	}
}
