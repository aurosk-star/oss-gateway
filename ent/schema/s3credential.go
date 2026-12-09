package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type S3Credential struct{ ent.Schema }

func (S3Credential) Fields() []ent.Field {
	return []ent.Field{
		field.Int("owner_id").Positive().Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.String("label").NotEmpty().MaxLen(100).Immutable(),
		field.String("access_key").NotEmpty().MaxLen(32).Unique().Immutable(),
		field.String("secret_ciphertext").NotEmpty().Sensitive().Immutable(),
		field.Bool("allow_read"),
		field.Bool("allow_write"),
		field.Bool("allow_delete"),
		field.Time("expires_at").Optional().Nillable().Immutable(),
		field.Bool("revoked").Default(false),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (S3Credential) Indexes() []ent.Index {
	return []ent.Index{index.Fields("owner_id")}
}
