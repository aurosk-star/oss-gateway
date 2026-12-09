package schema

import "testing"

func TestExternalIdentitySchemaContract(t *testing.T) {
	fields := ExternalIdentity{}.Fields()
	want := []string{
		"provider", "issuer", "subject", "identity_key", "disabled", "email",
		"display_name", "last_login_at", "created_at", "updated_at",
	}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		if got := fields[index].Descriptor().Name; got != expected {
			t.Fatalf("field[%d] = %q, want %q", index, got, expected)
		}
	}
	if !fields[3].Descriptor().Unique || !fields[3].Descriptor().Sensitive {
		t.Fatal("identity_key must be unique and sensitive")
	}
	edges := ExternalIdentity{}.Edges()
	if len(edges) != 1 {
		t.Fatalf("edge count = %d, want 1", len(edges))
	}
	descriptor := edges[0].Descriptor()
	if descriptor.Name != "user" || !descriptor.Unique || descriptor.Required {
		t.Fatalf("user edge = %#v, want optional unique edge", descriptor)
	}
}
