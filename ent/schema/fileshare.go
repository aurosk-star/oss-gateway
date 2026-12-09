package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type FileShare struct{ ent.Schema }

func (FileShare) Fields() []ent.Field {
	return []ent.Field{
		field.Int("file_id").Positive().Immutable(),
		field.String("token_hash").Unique().Sensitive().Match(tokenHashPattern).MaxLen(64).Immutable(),
		field.Time("expires_at").Immutable(),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (FileShare) Edges() []ent.Edge {
	return []ent.Edge{edge.From("file", PrivateFile.Type).Field("file_id").Ref("shares").Required().Unique().Immutable()}
}

func (FileShare) Indexes() []ent.Index {
	return []ent.Index{index.Fields("file_id", "expires_at"), index.Fields("expires_at")}
}
