package service

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
)

func TestPrivateFileTypePolicyUsesDetectedMIME(t *testing.T) {
	cases := []struct {
		name, mime, content, policy string
		allowed                     bool
	}{
		{"PDF", "application/pdf", "%PDF-1.7\n", "application/pdf,video/*", true},
		{"ZIP", "application/zip", "PK\x03\x04", "application/pdf,application/zip", true},
		{"MP4", "video/mp4", "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom", "video/*", true},
		{"unexpected type", "text/html", "<html>data</html>", "application/pdf,video/*", false},
		{"all types", "text/plain", "data", "*", true},
		{"empty list", "application/pdf", "%PDF-1.7\n", "", false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := detectPrivateFileMIME(bytes.NewBufferString(test.content).Bytes())
			if got != test.mime || domain.FileTypeAllowed(test.policy, got) != test.allowed {
				t.Fatalf("MIME %q, allowed %t", got, domain.FileTypeAllowed(test.policy, got))
			}
		})
	}
}

func TestPrivateFileRemoteStorageUsesCiphertext(t *testing.T) {
	store, err := media.NewLocalStore(t.TempDir(), "private-file-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	driver := &privateFileMemoryDriver{}
	files := NewPrivateFiles(nil, nil, store, privateFileRemoteDriver{driver}, nil, time.Now)
	content := []byte("%PDF-1.7\nTest file\n")
	encoded, err := store.EncodeStored(content)
	if err != nil {
		t.Fatal(err)
	}
	file := domain.PrivateFile{BucketID: 2, Key: "private-files/test-object", Size: int64(len(content)), StoredSize: int64(len(encoded))}
	if err := files.put(t.Context(), file, encoded); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(driver.body, content) || !media.IsEncryptedStored(driver.body) || driver.options.Public ||
		driver.options.ContentType != "application/octet-stream" {
		t.Fatal("remote store received a public or plaintext attachment")
	}
	if _, result, err := files.read(t.Context(), file); err != nil || !bytes.Equal(result, content) {
		t.Fatalf("server download differs from upload: %v", err)
	}
	driver.body[len(driver.body)-1] ^= 1
	if _, _, err := files.read(t.Context(), file); !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("corrupted ciphertext download error = %v", err)
	}
}

type privateFileMemoryDriver struct {
	storage.Driver
	body    []byte
	options storage.PutOptions
}

func (d *privateFileMemoryDriver) Put(_ context.Context, _ storage.Ref, contents io.Reader, options storage.PutOptions) (storage.Info, error) {
	d.options = options
	var err error
	d.body, err = io.ReadAll(contents)
	return storage.Info{Size: int64(len(d.body))}, err
}

func (d *privateFileMemoryDriver) Get(context.Context, storage.Ref) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(d.body)), nil
}

type privateFileRemoteDriver struct{ storage.Driver }

func (r privateFileRemoteDriver) Resolve(context.Context, int) (storage.Driver, error) {
	return r.Driver, nil
}

func (r privateFileRemoteDriver) ResolveForDelete(ctx context.Context, id int) (storage.Driver, error) {
	return r.Resolve(ctx, id)
}
