package schema

import "testing"

func TestUserFieldsRemainCompatibleWithPlannedRepository(t *testing.T) {
	fields := User{}.Fields()
	want := []string{"username", "password_hash", "auth_version", "role", "bucket_permissions", "permission_codes", "quota_bytes", "created_at", "updated_at"}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		if got := fields[index].Descriptor().Name; got != expected {
			t.Fatalf("field[%d] = %q, want %q", index, got, expected)
		}
	}
	if !fields[0].Descriptor().Unique {
		t.Fatal("username must be unique")
	}
	if quota := fields[6].Descriptor(); !quota.Optional || !quota.Nillable {
		t.Fatal("quota_bytes must distinguish inherit from unlimited")
	}
}

func TestUserHasExternalIdentityEdge(t *testing.T) {
	edges := User{}.Edges()
	for _, edge := range edges {
		if edge.Descriptor().Name == "external_identities" {
			if edge.Descriptor().Unique {
				t.Fatalf("external_identities edge = %#v, want one-to-many ExternalIdentity edge", edge.Descriptor())
			}
			return
		}
	}
	t.Fatal("User must expose external_identities edge")
}
