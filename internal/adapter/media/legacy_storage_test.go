package media_test

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"oneimg/internal/adapter/media"
)

func TestLocalStoreReadsLegacyEncryptedObject(t *testing.T) {
	const key = "legacy-fixture-secret"
	// Captured from OneImg's securestorage.Encrypt using the fixture key below.
	const fixture = "T05FSU1HRU5DASJQltlr6prcxNlNYv4pa1Ku+n0cawdFrf1x0C0dzbJ0qq6rHkSzmsXeoB74L/RpYA=="
	stored, err := base64.StdEncoding.DecodeString(fixture)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	original := []byte("legacy image content")
	const object = "legacy-image.png"
	if err := os.WriteFile(filepath.Join(root, object), stored, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := media.NewLocalStore(root, key)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if !media.IsEncryptedStored(stored) || bytes.Equal(stored, original) {
		t.Fatal("legacy fixture was not recognized as encrypted")
	}
	got, err := store.Read(t.Context(), object)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("legacy object read = %q, error = %v", got, err)
	}
}
