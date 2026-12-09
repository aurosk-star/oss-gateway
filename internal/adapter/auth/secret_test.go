package auth

import "testing"

func TestRandomSecretSourceGeneratesRequestedAlphanumericLength(t *testing.T) {
	secret, err := (RandomSecretSource{}).Generate(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) != 12 {
		t.Fatalf("length = %d, want 12", len(secret))
	}
	for _, character := range secret {
		if !((character >= 'A' && character <= 'Z') || (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9')) {
			t.Fatalf("secret contains non-alphanumeric character %q", character)
		}
	}
}
