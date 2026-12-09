package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type ImageReplica struct{ ent.Schema }

func (ImageReplica) Fields() []ent.Field {
	return []ent.Field{
		field.Int("image_id").Positive().Immutable(),
		field.Int("bucket_id").Positive().Immutable(),
		field.String("status").Default("success"),
		field.String("url").NotEmpty(),
		field.String("thumbnail").Default(""),
		field.String("object_key").Default(""),
		field.String("thumbnail_key").Default(""),
		field.JSON("metadata", map[string]any{}).Default(map[string]any{}),
		field.Int64("file_size").NonNegative(),
		field.Int64("thumbnail_size").NonNegative(),
		field.Bool("original_deleted").Default(false),
		field.Bool("thumbnail_deleted").Default(false),
	}
}

func (ImageReplica) Edges() []ent.Edge {
	return []ent.Edge{edge.From("image", Image.Type).Ref("replicas").Field("image_id").Unique().Required().Immutable()}
}

func (ImageReplica) Indexes() []ent.Index {
	return []ent.Index{index.Fields("image_id", "bucket_id").Unique(), index.Fields("bucket_id")}
}
