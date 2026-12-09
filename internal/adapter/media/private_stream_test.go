package media

import (
	"bytes"
	"io"
	"testing"
)

func TestPrivateStreamAuthenticatesRange(t *testing.T) {
	store, err := NewLocalStore(t.TempDir(), "private-stream-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key := "private-files/example"
	data := bytes.Repeat([]byte("abcdefghij"), 14000)
	var encoded bytes.Buffer
	writer, err := store.EncryptPrivate(&encoded, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	open := func(key string) *io.SectionReader {
		t.Helper()
		reader, err := store.OpenPrivatePlain(bytes.NewReader(encoded.Bytes()), key, int64(len(data)), int64(encoded.Len()))
		if err != nil {
			t.Fatal(err)
		}
		return reader
	}
	const offset = (1 << 16) - 5
	part := make([]byte, 20)
	if _, err := open(key).ReadAt(part, offset); err != nil || !bytes.Equal(part, data[offset:offset+len(part)]) {
		t.Fatalf("cross-segment range returned %q, %v", part, err)
	}
	if _, err := open("private-files/other").ReadAt(part, offset); err == nil {
		t.Fatal("accepted ciphertext from another object")
	}
	encoded.Bytes()[encoded.Len()-1] ^= 1
	if _, err := open(key).ReadAt(part, int64(len(data)-len(part))); err == nil {
		t.Fatal("accepted a corrupted segment")
	}
}
