package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Image struct{ ent.Schema }

func (Image) Fields() []ent.Field {
	return []ent.Field{
		field.String("object_key").NotEmpty().Unique().Immutable(),
		field.String("thumbnail_key").Default("").Immutable(),
		field.String("filename").NotEmpty(),
		field.String("mime_type").NotEmpty(),
		field.String("thumbnail_mime").Default(""),
		field.Int("width").Positive(),
		field.Int("height").Positive(),
		field.Int64("file_size").NonNegative(),
		field.Int64("thumbnail_size").NonNegative(),
		field.Int("user_id").Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.Int("access_bucket_id").Default(0).NonNegative(),
		field.Int("folder_id").Default(0).NonNegative(),
		field.String("md5").Default(""),
		field.String("uuid").Default(""),
		field.String("url").NotEmpty().Unique().Immutable(),
		field.String("thumbnail").Default("").Immutable(),
		field.Bool("deleting").Default(false),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (Image) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("tags", Tag.Type),
		edge.To("replicas", ImageReplica.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Image) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "folder_id"), index.Fields("deleting", "id"), index.Fields("thumbnail")}
}
