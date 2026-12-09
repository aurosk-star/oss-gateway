package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// RoleStoragePolicy stores the bucket pool selected for one application role.
// Legacy mode inherits the site defaults. Custom mode uses the explicit list.
type RoleStoragePolicy struct{ ent.Schema }

func (RoleStoragePolicy) Fields() []ent.Field {
	return []ent.Field{
		field.Int("role").Positive().Unique().Immutable(),
		field.String("mode").Default("legacy"),
		field.JSON("bucket_ids", []int{}).Default([]int{}),
		field.Time("created_at").Default(time.Now).Immutable(),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now),
	}
}
