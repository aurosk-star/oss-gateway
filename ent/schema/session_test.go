package schema

import "testing"

func TestSessionSchemaContract(t *testing.T) {
	fields := Session{}.Fields()
	want := []string{"token_hash", "principal_id", "principal_username", "principal_role", "expires_at", "created_at"}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		if got := fields[index].Descriptor().Name; got != expected {
			t.Fatalf("field[%d] = %q, want %q", index, got, expected)
		}
	}
	if !fields[0].Descriptor().Unique {
		t.Fatal("token_hash must be unique")
	}
	edges := Session{}.Edges()
	if len(edges) != 1 {
		t.Fatalf("edge count = %d, want 1", len(edges))
	}
	descriptor := edges[0].Descriptor()
	if descriptor.Name != "user" || !descriptor.Unique || descriptor.Required {
		t.Fatalf("user edge = %#v, want optional unique edge", descriptor)
	}
}
