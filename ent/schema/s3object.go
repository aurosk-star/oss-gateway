package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type S3Object struct{ ent.Schema }

func (S3Object) Fields() []ent.Field {
	return []ent.Field{
		field.Int("s3_bucket_id").Positive().Immutable(),
		field.String("key").NotEmpty().MaxLen(1024).Immutable(),
		field.Int("file_id").Positive().Unique(),
		field.String("etag").NotEmpty().MaxLen(64),
		field.String("content_type").Default("").MaxLen(255),
		field.JSON("metadata", map[string]string{}).Optional(),
	}
}

func (S3Object) Indexes() []ent.Index {
	return []ent.Index{index.Fields("s3_bucket_id", "key").Unique()}
}
