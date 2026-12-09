package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

type Folder struct{ ent.Schema }

func (Folder) Fields() []ent.Field {
	return []ent.Field{
		field.Int("user_id").Positive().Immutable(),
		field.String("name").NotEmpty(),
		field.String("name_key").NotEmpty(),
		field.String("description").Default(""),
		field.Bool("deleting").Default(false),
		field.Time("deleted_at").Optional().Nillable(),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}

func (Folder) Indexes() []ent.Index {
	return []ent.Index{index.Fields("user_id", "name_key").Unique()}
}
