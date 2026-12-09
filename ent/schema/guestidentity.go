package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// GuestIdentity is a browser-scoped guest owner. Positive sequence IDs are
// exposed as negative user IDs so they can never collide with users.id.
// OwnerKey is a public UUID, while CredentialHash is a one-way digest of the
// httpOnly recovery cookie and is never returned through the API.
type GuestIdentity struct{ ent.Schema }

func (GuestIdentity) Fields() []ent.Field {
	return []ent.Field{
		field.String("owner_key").NotEmpty().MaxLen(36).Unique(),
		field.String("credential_hash").NotEmpty().MaxLen(64).Unique().Sensitive(),
		field.Time("expires_at"),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}

func (GuestIdentity) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("expires_at"),
	}
}
