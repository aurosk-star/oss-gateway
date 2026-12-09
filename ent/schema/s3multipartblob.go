package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// A blob is registered before its encrypted file is written. Its row remains
// until the file is removed, even if the referencing upload has been deleted.
type S3MultipartBlob struct{ ent.Schema }

func (S3MultipartBlob) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").NotEmpty().Immutable(),
		field.Int64("stored_size").NonNegative().Default(0).Immutable(),
		field.Time("cleanup_after").Default(time.Now),
	}
}

func (S3MultipartBlob) Edges() []ent.Edge {
	return []ent.Edge{edge.To("part", S3MultipartPart.Type).Unique()}
}

func (S3MultipartBlob) Indexes() []ent.Index {
	return []ent.Index{index.Fields("cleanup_after")}
}
