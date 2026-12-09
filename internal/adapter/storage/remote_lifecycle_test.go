package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

func TestWebDAVNestedObjectLifecycle(t *testing.T) {
	mux := &webdav.Handler{Prefix: "/dav", FileSystem: webdav.NewMemFS(), LockSystem: webdav.NewMemLS()}
	server := httptest.NewServer(mux)
	defer server.Close()

	driver, err := NewWebDAV(Config{Type: "webdav", Endpoint: server.URL + "/dav", Username: "name", Password: "password"})
	if err != nil {
		t.Fatal(err)
	}
	checkObjectLifecycle(t, driver)
}

func TestS3AndR2ObjectLifecycle(t *testing.T) {
	for _, name := range []string{"s3", "r2"} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			objects := make(map[string][]byte)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				key := r.URL.Path
				if key != "/photos/folder/deep/example%25.txt" && !strings.HasPrefix(key, "/photos/oss-gateway-probe-") {
					http.NotFound(w, r)
					return
				}
				switch r.Method {
				case http.MethodPut:
					var err error
					objects[key], err = io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
				case http.MethodGet, http.MethodHead:
					object, exists := objects[key]
					if !exists {
						http.NotFound(w, r)
						return
					}
					w.Header().Set("Content-Type", "text/plain")
					_, _ = w.Write(object)
				case http.MethodDelete:
					delete(objects, key)
					w.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()

			driver, err := NewS3(context.Background(), Config{Type: name, Endpoint: server.URL, Bucket: "photos", AccessKey: "example", SecretKey: "sample"})
			if err != nil {
				t.Fatal(err)
			}
			checkObjectLifecycle(t, driver)
			signed, err := driver.(MultipartDriver).Presign(context.Background(), Ref{Key: "test.jpg"}, PutOptions{Size: 4, ContentType: "image/jpeg"}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(signed)
			if err != nil {
				t.Fatal(err)
			}
			region := map[string]string{"s3": "us-east-1", "r2": "auto"}[name]
			if !strings.Contains(u.Query().Get("X-Amz-Credential"), "/"+region+"/s3/") {
				t.Fatalf("unexpected presigning region in %s", u.Query().Get("X-Amz-Credential"))
			}
		})
	}
}

func checkObjectLifecycle(t *testing.T, driver Driver) {
	t.Helper()
	ctx := context.Background()
	ref := Ref{Key: "folder/deep/example%25.txt"}
	value := "remote content"
	if err := driver.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	r := io.LimitReader(strings.NewReader(value), int64(len(value)))
	info, err := driver.Put(ctx, ref, r, PutOptions{Size: int64(len(value)), ContentType: "text/plain"})
	if err != nil || info.Size != int64(len(value)) {
		t.Fatalf("Put() = %#v, %v", info, err)
	}
	head, err := driver.Stat(ctx, ref)
	if err != nil || head.Size != info.Size {
		t.Fatalf("Stat() = %#v, %v", head, err)
	}
	body, err := driver.Get(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	read, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(read) != value {
		t.Fatalf("Get() returned %q, %v", read, err)
	}
	if err := driver.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err := driver.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Stat(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat after Delete error = %v", err)
	}
}
