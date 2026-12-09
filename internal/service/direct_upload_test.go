package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func TestCreateDirectUploadRejectsUnauthorizedActorsBeforeDatabaseAccess(t *testing.T) {
	service := NewDirectUploadService(nil, nil, time.Now)
	request := CreateDirectUploadRequest{BucketID: 2, Filename: "image.png", Size: 100}

	for _, actor := range []domain.Principal{
		{UserID: 1, Role: domain.RoleGuest},
		{UserID: 1, Role: domain.RoleUser, APIToken: true},
		{UserID: 0, Role: domain.RoleUser},
	} {
		if _, err := service.Create(context.Background(), actor, request); err == nil {
			t.Fatalf("Create(%+v) unexpectedly succeeded", actor)
		} else if apiError, ok := err.(*DirectUploadError); !ok || apiError.Status != 403 {
			t.Fatalf("Create(%+v) error = %v, want forbidden", actor, err)
		}
	}
}

func TestValidateSignedURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "https URL", url: "https://objects.example.test/upload?signature=abc", want: true},
		{name: "http URL", url: "http://127.0.0.1/upload", want: true},
		{name: "missing host", url: "https:///upload"},
		{name: "embedded credentials", url: "https://user:pass@objects.example.test/upload"},
		{name: "fragment", url: "https://objects.example.test/upload#fragment"},
		{name: "unsupported scheme", url: "file:///tmp/upload"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateSignedURL(test.url)
			if got := err == nil; got != test.want {
				t.Fatalf("validateSignedURL(%q) success = %t, want %t", test.url, got, test.want)
			}
		})
	}
}

func TestDirectUploadErrorCarriesHTTPStatus(t *testing.T) {
	err := directError(422, "checksum_mismatch", "checksum mismatch", false)
	apiError, ok := err.(*DirectUploadError)
	if !ok || apiError.Status != 422 || apiError.Code != "checksum_mismatch" || apiError.Retryable {
		t.Fatalf("direct upload error = %#v", err)
	}
	if got := apiError.Error(); got != "checksum mismatch" {
		t.Fatalf("error message = %q", got)
	}
}

func TestDirectUploadCleanupFailureKeepsReservation(t *testing.T) {
	deleteErr := errors.New("remote storage unavailable")
	for _, operation := range []string{"cancel", "expire"} {
		t.Run(operation, func(t *testing.T) {
			tasks := &directUploadTasksFake{task: testDirectUploadTask()}
			service := NewDirectUploadService(tasks, &directStorageProviderFake{deleteErr: deleteErr}, time.Now)
			var err error
			if operation == "cancel" {
				_, err = service.Cancel(context.Background(), domain.Principal{UserID: 7}, tasks.task.ID)
			} else {
				_, err = service.expire(context.Background(), tasks.task)
			}
			apiError, ok := err.(*DirectUploadError)
			if !ok || apiError.Status != 503 || apiError.Code != "object_cleanup_failed" || !apiError.Retryable {
				t.Fatalf("cleanup error = %#v", err)
			}
			if tasks.releaseCalls != 0 {
				t.Fatalf("reservation released %d times after delete failure", tasks.releaseCalls)
			}
		})
	}
}

func TestDirectUploadCleanupReleasesReservationAfterDeleteOrNotFound(t *testing.T) {
	for _, test := range []struct {
		name      string
		deleteErr error
	}{
		{name: "deleted"},
		{name: "already missing", deleteErr: storage.ErrNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			tasks := &directUploadTasksFake{task: testDirectUploadTask()}
			service := NewDirectUploadService(tasks, &directStorageProviderFake{deleteErr: test.deleteErr}, time.Now)
			response, err := service.Cancel(context.Background(), domain.Principal{UserID: 7}, tasks.task.ID)
			if err != nil {
				t.Fatalf("Cancel() error = %v", err)
			}
			if response.Status != "cancelled" || tasks.releaseCalls != 1 {
				t.Fatalf("response=%+v release calls=%d", response, tasks.releaseCalls)
			}
		})
	}
}

func TestDirectUploadCompleteQueuesPublication(t *testing.T) {
	task := testDirectUploadTask()
	task.ExpiresAt = time.Now().Add(time.Minute)
	tasks := &directUploadTasksFake{task: task}
	provider := &directStorageProviderFake{headObject: DirectStorageObject{Size: task.DeclaredSize}}
	service := NewDirectUploadService(tasks, provider, time.Now)
	response, err := service.Complete(context.Background(), domain.Principal{UserID: task.UserID}, task.ID)
	if err != nil || response.Status != "queued" || response.Upload != nil {
		t.Fatalf("Complete() = %+v, %v", response, err)
	}
}

func TestDirectUploadFallbackFromUnsignedTask(t *testing.T) {
	task := testDirectUploadTask()
	task.Status, task.DeclaredSize = "created", 4
	tasks := &directUploadTasksFake{task: task}
	provider := &directWorkerProviderFake{stored: map[string][]byte{}}
	service := NewDirectUploadService(tasks, provider, time.Now)
	result, err := service.Fallback(t.Context(), domain.Principal{UserID: task.UserID}, task.ID, bytes.NewBufferString("data"))
	if err != nil || result.Status != "queued" || string(provider.stored[task.ObjectKey]) != "data" {
		t.Fatalf("fallback response = %+v, error = %v, objects = %v", result, err, provider.stored)
	}
}

func TestSweepExpiredReleasesOnlyAfterSuccessfulObjectCleanup(t *testing.T) {
	now := time.Now()
	task := testDirectUploadTask()
	task.ExpiresAt = now.Add(-time.Minute)

	for _, test := range []struct {
		name      string
		deleteErr error
		wantCount int
		wantError bool
	}{
		{name: "cleanup failure", deleteErr: errors.New("storage unavailable"), wantError: true},
		{name: "already removed", deleteErr: storage.ErrNotFound, wantCount: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			tasks := &directUploadTasksFake{task: task, expiredTasks: []domain.DirectUploadTask{task}}
			service := NewDirectUploadService(tasks, &directStorageProviderFake{deleteErr: test.deleteErr}, func() time.Time { return now })
			count, err := service.SweepExpired(context.Background())
			if (err != nil) != test.wantError || count != test.wantCount {
				t.Fatalf("SweepExpired() = %d, %v, want %d and error=%t", count, err, test.wantCount, test.wantError)
			}
			if tasks.releaseCalls != test.wantCount {
				t.Fatalf("reservation release count = %d, want %d", tasks.releaseCalls, test.wantCount)
			}
		})
	}
}

func TestSignDoesNotReturnSignedTaskAfterConcurrentCancellation(t *testing.T) {
	task := testDirectUploadTask()
	task.Status = "created"
	task.ExpiresAt = time.Now().Add(time.Hour)
	tasks := &directUploadTasksFake{task: task}
	provider := &directStorageProviderFake{
		signStarted: make(chan struct{}),
		signRelease: make(chan struct{}),
		signResult:  DirectStorageSignResult{UploadURL: "https://storage.example.test/upload", ExpiresAt: time.Now().Add(time.Minute)},
	}
	service := NewDirectUploadService(tasks, provider, time.Now)
	result := make(chan error, 1)
	go func() {
		_, err := service.Sign(context.Background(), domain.Principal{UserID: task.UserID}, task.ID)
		result <- err
	}()
	<-provider.signStarted
	tasks.task.Status = "cancelled"
	close(provider.signRelease)
	if err := <-result; err == nil {
		t.Fatal("Sign() unexpectedly returned a signed task after cancellation")
	} else if apiError, ok := err.(*DirectUploadError); !ok || apiError.Status != 409 || apiError.Code != "task_conflict" {
		t.Fatalf("Sign() error = %v, want task conflict after cancellation", err)
	}
}

type directUploadTasksFake struct {
	task         domain.DirectUploadTask
	expiredTasks []domain.DirectUploadTask
	releaseCalls int
}

func (f *directUploadTasksFake) Reserve(context.Context, repository.DirectUploadReservation) (domain.DirectUploadTask, error) {
	return domain.DirectUploadTask{}, errors.New("unexpected Reserve call")
}

func (f *directUploadTasksFake) Get(context.Context, int, string) (domain.DirectUploadTask, error) {
	return f.task, nil
}

func (f *directUploadTasksFake) List(context.Context, int, int) ([]domain.DirectUploadTask, error) {
	return nil, errors.New("unexpected List call")
}

func (f *directUploadTasksFake) DeferCleanup(context.Context, string, time.Time) error { return nil }

func (f *directUploadTasksFake) Expired(context.Context, time.Time, int) ([]domain.DirectUploadTask, error) {
	return f.expiredTasks, nil
}

func (f *directUploadTasksFake) SetSigned(context.Context, int, string, string, string, string, time.Time, bool) (domain.DirectUploadTask, error) {
	return domain.DirectUploadTask{}, domain.Wrap(domain.KindConflict, "state changed", nil)
}

func (f *directUploadTasksFake) Retry(context.Context, int, string) (domain.DirectUploadTask, error) {
	return domain.DirectUploadTask{}, errors.New("unexpected Retry call")
}

func (f *directUploadTasksFake) BeginCleanup(_ context.Context, _ int, _ string, status string, _ time.Time) (domain.DirectUploadTask, error) {
	f.task.Status = status
	return f.task, nil
}

func (f *directUploadTasksFake) BeginFallback(context.Context, int, string, time.Time, time.Duration) (domain.DirectUploadTask, error) {
	return f.task, nil
}

func (f *directUploadTasksFake) EndFallback(_ context.Context, _ domain.DirectUploadTask, status string) (domain.DirectUploadTask, error) {
	f.task.Status = status
	return f.task, nil
}

func (f *directUploadTasksFake) Expire(_ context.Context, _ int, _ string, _ time.Time) (domain.DirectUploadTask, error) {
	f.releaseCalls++
	if f.task.Status == "cancelling" {
		f.task.Status = "cancelled"
	} else {
		f.task.Status = "expired"
	}
	return f.task, nil
}

func (f *directUploadTasksFake) Queue(_ context.Context, _ int, _ string, _ time.Time) (domain.DirectUploadTask, error) {
	f.task.Status = "queued"
	return f.task, nil
}

func (f *directUploadTasksFake) Claim(context.Context, time.Time, time.Duration) (domain.DirectUploadTask, error) {
	return domain.DirectUploadTask{}, repository.ErrDirectUploadEmpty
}

func (f *directUploadTasksFake) Publish(context.Context, domain.DirectUploadTask, domain.LocalImage, bool) (domain.DirectUploadTask, error) {
	return domain.DirectUploadTask{}, errors.New("unexpected Publish call")
}

func (f *directUploadTasksFake) FinishCleanup(context.Context, string, string) error {
	return nil
}

func (f *directUploadTasksFake) Fail(context.Context, string, string, string, bool, time.Time) error {
	return nil
}

type directStorageProviderFake struct {
	deleteErr   error
	headObject  DirectStorageObject
	headErr     error
	signStarted chan struct{}
	signRelease chan struct{}
	signResult  DirectStorageSignResult
}

func (f *directStorageProviderFake) Sign(context.Context, DirectStorageSignRequest) (DirectStorageSignResult, error) {
	if f.signStarted != nil {
		close(f.signStarted)
		<-f.signRelease
		return f.signResult, nil
	}
	return DirectStorageSignResult{}, errors.New("unexpected Sign call")
}

func (f *directStorageProviderFake) Head(context.Context, DirectStorageObjectRequest) (DirectStorageObject, error) {
	return f.headObject, f.headErr
}

func (f *directStorageProviderFake) Get(context.Context, DirectStorageObjectRequest) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(nil)), nil
}

func (f *directStorageProviderFake) Delete(context.Context, DirectStorageObjectRequest) error {
	return f.deleteErr
}

func testDirectUploadTask() domain.DirectUploadTask {
	return domain.DirectUploadTask{ID: "task-1", UserID: 7, BucketID: 2, Status: "signed", ObjectKey: "direct/7/file.png", Filename: "file.png", MimeType: "image/png", DeclaredSize: 100, ReservedBytes: 100}
}
