package service

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/repository"
)

func TestTelegramUploadRecoveryRetainsUncertainWriteReservation(t *testing.T) {
	journal := &pendingUploadJournalFake{
		upload: repository.PendingLocalUpload{
			ID: "uncertain-telegram-upload", Key: "uploads/image.png", BucketID: 9,
			OriginalBytes: 120, ExpiresAt: time.Now().Add(-time.Minute),
			Metadata: map[string]string{"write_pending": "true"},
		},
	}
	driver := &pendingTelegramDriver{}
	images := NewLocalImages(journal, nil, nil, time.Now)
	images.drivers = pendingUploadResolver{driver: driver}

	if err := images.RecoverExpiredUploads(context.Background()); err == nil {
		t.Fatal("recovery should report that an uncertain Telegram write needs reconciliation")
	}
	if journal.forgotten {
		t.Fatal("recovery discarded the uncertain upload journal")
	}
	if driver.deleteCalls != 0 {
		t.Fatalf("recovery attempted deletion without a Telegram message ID: %d", driver.deleteCalls)
	}
	if journal.upload.OriginalBytes != 120 {
		t.Fatalf("recovery lost the reserved object bytes: %d", journal.upload.OriginalBytes)
	}
}

type pendingUploadJournalFake struct {
	repository.LocalImages
	upload    repository.PendingLocalUpload
	forgotten bool
}

func (f *pendingUploadJournalFake) ExpiredUploads(context.Context, time.Time) ([]repository.PendingLocalUpload, error) {
	return []repository.PendingLocalUpload{f.upload}, nil
}

func (*pendingUploadJournalFake) ClaimExpiredUpload(context.Context, string, time.Time) (bool, error) {
	return true, nil
}

func (f *pendingUploadJournalFake) ForgetUpload(context.Context, string) error {
	f.forgotten = true
	return nil
}

type pendingUploadResolver struct{ driver storage.Driver }

func (r pendingUploadResolver) Resolve(context.Context, int) (storage.Driver, error) {
	return r.driver, nil
}

type pendingTelegramDriver struct{ deleteCalls int }

func (*pendingTelegramDriver) Put(context.Context, storage.Ref, io.Reader, storage.PutOptions) (storage.Info, error) {
	return storage.Info{}, nil
}

func (*pendingTelegramDriver) Get(context.Context, storage.Ref) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (*pendingTelegramDriver) Stat(context.Context, storage.Ref) (storage.Info, error) {
	return storage.Info{}, nil
}

func (d *pendingTelegramDriver) Delete(context.Context, storage.Ref) error {
	d.deleteCalls++
	return nil
}

func (*pendingTelegramDriver) Probe(context.Context) error { return nil }

func (*pendingTelegramDriver) RequiresDeleteMetadata() bool { return true }
