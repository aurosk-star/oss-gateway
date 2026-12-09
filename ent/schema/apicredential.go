package schema

import (
	"regexp"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// APICredential stores the single site-wide API credential. Exactly one row
// exists, identified by ID 1; rotating the credential updates that row in
// place. Only the lowercase SHA256 hash of the raw token is persisted.
type APICredential struct{ ent.Schema }

// tokenHashPattern enforces the lowercase hexadecimal SHA256 digest format.
var tokenHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (APICredential) Fields() []ent.Field {
	return []ent.Field{
		// The ID field is the primary key and therefore already unique.
		field.Int("id").Default(1),
		field.Int("owner_id").Positive(),
		field.String("token_hash").NotEmpty().MaxLen(64).Match(tokenHashPattern).Unique().Sensitive(),
		field.String("scopes").Default(""),
		field.Time("expires_at").Optional().Nillable(),
		field.String("expiry_spec").Default(""),
		field.Bool("revoked").Default(false),
		field.Time("created_at").Default(time.Now).Immutable(),
	}
}
