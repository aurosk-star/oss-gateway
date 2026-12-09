package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type S3Bucket struct{ ent.Schema }

func (S3Bucket) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").NotEmpty().MaxLen(63).Unique().Immutable(),
		field.Int("owner_id").Positive().Immutable(),
		field.Int("storage_bucket_id").Positive().Immutable(),
		field.Bool("enabled").Default(true),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (S3Bucket) Indexes() []ent.Index {
	return []ent.Index{index.Fields("owner_id", "enabled"), index.Fields("storage_bucket_id")}
}
