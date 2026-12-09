package schema

import "testing"

func TestExternalAuthFlowSchemaContract(t *testing.T) {
	fields := ExternalAuthFlow{}.Fields()
	want := []string{
		"state_hash", "provider", "issuer", "client_id", "nonce", "code_verifier",
		"callback_url", "service_url", "expires_at", "created_at",
	}
	if len(fields) != len(want) {
		t.Fatalf("field count = %d, want %d", len(fields), len(want))
	}
	for index, expected := range want {
		if got := fields[index].Descriptor().Name; got != expected {
			t.Fatalf("field[%d] = %q, want %q", index, got, expected)
		}
	}
	if !fields[0].Descriptor().Unique || !fields[0].Descriptor().Sensitive {
		t.Fatal("state_hash must be unique and sensitive")
	}
}
