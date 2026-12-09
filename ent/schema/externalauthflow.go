package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ExternalAuthFlow struct{ ent.Schema }

func (ExternalAuthFlow) Fields() []ent.Field {
	return []ent.Field{
		field.String("state_hash").NotEmpty().MaxLen(64).Unique().Sensitive(),
		field.String("provider").NotEmpty().MaxLen(16),
		field.String("issuer").Default("").MaxLen(2048),
		field.String("client_id").Default("").MaxLen(512),
		field.String("nonce").Default("").MaxLen(128).Sensitive(),
		field.String("code_verifier").Default("").MaxLen(128).Sensitive(),
		field.String("callback_url").Default("").MaxLen(2048),
		field.String("service_url").Default("").MaxLen(2048),
		field.Time("expires_at"),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (ExternalAuthFlow) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("provider"),
		index.Fields("expires_at"),
	}
}
