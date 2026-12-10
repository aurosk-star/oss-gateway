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
	"oneimg/internal/repository"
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

func TestPrivateFileMetadataStorageRoundTrip(t *testing.T) {
	store, err := media.NewLocalStore(t.TempDir(), "private-file-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	driver := &privateChunkTestDriver{objects: map[string][]byte{}}
	repo := &privateChunkTestRepo{}
	files := NewPrivateFiles(repo, nil, store, privateFileRemoteDriver{driver}, nil, time.Now)
	content := bytes.Repeat([]byte("test content"), (18<<20)/12)
	file, _, encoded, discard, err := files.stage(t.Context(), 2, "test.bin", int64(len(content)), func(dst io.Writer) error {
		_, err := dst.Write(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	defer discard()
	file.ID = 1
	if err := files.putReader(t.Context(), &file, encoded); err != nil {
		t.Fatal(err)
	}
	if len(repo.parts) != 2 || len(driver.objects) != 2 {
		t.Fatalf("recorded %d parts, stored %d documents", len(repo.parts), len(driver.objects))
	}
	file.StorageParts = repo.parts
	_, result, err := files.read(t.Context(), file)
	if err != nil || !bytes.Equal(content, result) {
		t.Fatalf("download differs: %v", err)
	}
	if err := files.clean(t.Context(), file); err != nil || len(driver.objects) != 0 {
		t.Fatalf("cleanup: %v, %d remaining", err, len(driver.objects))
	}
}

type privateChunkTestDriver struct {
	storage.Driver
	objects map[string][]byte
}

func (*privateChunkTestDriver) RequiresDeleteMetadata() bool { return true }
func (d *privateChunkTestDriver) Put(_ context.Context, ref storage.Ref, input io.Reader, opts storage.PutOptions) (storage.Info, error) {
	body, err := io.ReadAll(input)
	if err != nil {
		return storage.Info{}, err
	}
	if len(body) > 16<<20 {
		return storage.Info{}, io.ErrShortWrite
	}
	d.objects[ref.Key] = body
	return storage.Info{Size: int64(len(body)), Metadata: map[string]string{"file_id": ref.Key, "message_id": "42", "chat_id": "chat"}}, nil
}
func (d *privateChunkTestDriver) Get(_ context.Context, ref storage.Ref) (io.ReadCloser, error) {
	body, ok := d.objects[ref.Metadata["file_id"]]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}
func (d *privateChunkTestDriver) Delete(_ context.Context, ref storage.Ref) error {
	delete(d.objects, ref.Metadata["file_id"])
	return nil
}

type privateChunkTestRepo struct {
	repository.PrivateFiles
	parts []domain.PrivateStoragePart
}

func (r *privateChunkTestRepo) RecordStoragePart(_ context.Context, _ int, _ time.Time, part domain.PrivateStoragePart) error {
	r.parts = append(r.parts, part)
	return nil
}
func (*privateChunkTestRepo) FinishCleanup(context.Context, domain.PrivateFile) error { return nil }
