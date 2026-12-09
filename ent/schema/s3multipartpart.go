package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type S3MultipartPart struct{ ent.Schema }

func (S3MultipartPart) Fields() []ent.Field {
	return []ent.Field{
		field.String("upload_id").NotEmpty().Immutable(),
		field.Int("number").Min(1).Max(10000).Immutable(),
		field.Int64("size").NonNegative(),
		field.String("etag").NotEmpty(),
		field.Bytes("ciphertext").Sensitive(),
		field.String("blob_id").Optional().Nillable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (S3MultipartPart) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("upload", S3MultipartUpload.Type).Ref("parts").Field("upload_id").Unique().Required().Immutable(),
		edge.From("blob", S3MultipartBlob.Type).Ref("part").Field("blob_id").Unique(),
	}
}

func (S3MultipartPart) Indexes() []ent.Index {
	return []ent.Index{index.Fields("upload_id", "number").Unique()}
}
