package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestWebDAV(t *testing.T, handler http.HandlerFunc) Driver {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	driver, err := NewWebDAV(Config{
		Type: "webdav", Endpoint: server.URL + "/dav", Username: "name", Password: "password",
	})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func TestWebDAVStatUsesDepthZeroProperties(t *testing.T) {
	const modified = "Wed, 21 Oct 2015 07:28:00 GMT"
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if r.Method != "PROPFIND" || r.Header.Get("Depth") != "0" || r.URL.EscapedPath() != "/dav/my%20file.txt" ||
			!ok || username != "name" || password != "password" {
			t.Errorf("expected authenticated Depth 0 PROPFIND, got %s %s with Depth %q", r.Method, r.URL.EscapedPath(), r.Header.Get("Depth"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/my%20file.txt</D:href>
<D:propstat><D:prop><D:getcontentlength>999</D:getcontentlength></D:prop><D:status>HTTP/1.1 404 Not Found</D:status></D:propstat>
<D:propstat><D:prop><D:getcontentlength>12</D:getcontentlength></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
<D:propstat><D:prop><D:getcontenttype>text/plain</D:getcontenttype><D:getlastmodified>`+modified+`</D:getlastmodified></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat>
</D:response></D:multistatus>`)
	})

	info, err := driver.Stat(context.Background(), Ref{Key: "my file.txt"})
	wantModified, _ := http.ParseTime(modified)
	if err != nil || info.Size != 12 || info.ContentType != "text/plain" || !info.Modified.Equal(wantModified) {
		t.Fatalf("Stat() = %#v, %v", info, err)
	}
}

func TestWebDAVStatFallsBackToHeadWhenPropfindIsUnsupported(t *testing.T) {
	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			methods := make(chan string, 2)
			driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
				methods <- r.Method
				if r.Method == "PROPFIND" {
					w.WriteHeader(status)
					return
				}
				w.Header().Set("Content-Length", "24")
				w.Header().Set("Content-Type", "image/png")
			})
			info, err := driver.Stat(context.Background(), Ref{Key: "image.png"})
			if err != nil || info.Size != 24 || info.ContentType != "image/png" {
				t.Fatalf("Stat() = %#v, %v", info, err)
			}
			if len(methods) != 2 {
				t.Fatalf("made %d requests, want PROPFIND and HEAD", len(methods))
			}
			if first := <-methods; first != "PROPFIND" {
				t.Fatalf("first request = %s, want PROPFIND", first)
			}
			if second := <-methods; second != http.MethodHead {
				t.Fatalf("fallback request = %s, want HEAD", second)
			}
		})
	}
}

func TestWebDAVStatRejectsOversizePropfind(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" {
			t.Errorf("request = %s, want PROPFIND", r.Method)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, `<multistatus xmlns="DAV:"><response><propstat><prop><getcontentlength>4</getcontentlength></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`)
		_, _ = io.WriteString(w, strings.Repeat(" ", 1<<20))
	})
	if _, err := driver.Stat(context.Background(), Ref{Key: "example.txt"}); err == nil {
		t.Fatal("Stat() accepted an oversized response")
	}
}

func TestWebDAVStatPreservesMissingAndAccessErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{name: "missing", status: http.StatusNotFound, want: ErrNotFound},
		{name: "gone", status: http.StatusGone, want: ErrNotFound},
		{name: "unauthorized", status: http.StatusUnauthorized, want: ErrAccessDenied},
		{name: "forbidden", status: http.StatusForbidden, want: ErrAccessDenied},
		{
			name: "missing in multistatus", status: http.StatusMultiStatus, want: ErrNotFound,
			body: `<multistatus xmlns="DAV:"><response><href>/dav/example.txt</href><status>HTTP/1.1 404 Not Found</status></response></multistatus>`,
		},
		{
			name: "forbidden in multistatus", status: http.StatusMultiStatus, want: ErrAccessDenied,
			body: `<multistatus xmlns="DAV:"><response><href>/dav/example.txt</href><status>HTTP/1.1 403 Forbidden</status></response></multistatus>`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "PROPFIND" {
					t.Errorf("request = %s, want PROPFIND", r.Method)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			})
			if _, err := driver.Stat(context.Background(), Ref{Key: "example.txt"}); !errors.Is(err, tc.want) {
				t.Fatalf("Stat() error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestWebDAVGetFollowsSameOriginRedirect(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		if r.Method != http.MethodGet || !ok || username != "name" || password != "password" || r.Referer() != "" {
			t.Errorf("expected authenticated GET without a referrer at %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/dav/example.txt":
			w.Header().Set("Location", "signed.txt?signature=example")
			w.WriteHeader(http.StatusFound)
		case "/dav/signed.txt":
			if r.URL.RawQuery != "signature=example" {
				t.Error("redirect lost its query")
			}
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "data")
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	body, err := driver.Get(context.Background(), Ref{Key: "example.txt"})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if data, err := io.ReadAll(body); err != nil || string(data) != "data" {
		t.Fatalf("ReadAll() = %q, %v", data, err)
	}
}

func TestWebDAVGetLimitsRedirects(t *testing.T) {
	requests := make(chan struct{}, 10)
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		w.Header().Set("Location", "/dav/example.txt?signature=example")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	if _, err := driver.Get(context.Background(), Ref{Key: "example.txt"}); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatalf("Get() error = %v, want a redacted redirect limit error", err)
	}
	if count := len(requests); count != 6 {
		t.Fatalf("made %d requests, want the initial request and five redirects", count)
	}
}

func TestWebDAVGetRedactsTransportErrorsAfterRedirect(t *testing.T) {
	reachedSignedURL := make(chan struct{}, 2)
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dav/example.txt" {
			w.Header().Set("Location", "/dav/signed.txt?signature=example")
			w.WriteHeader(http.StatusFound)
			return
		}
		reachedSignedURL <- struct{}{}
		panic(http.ErrAbortHandler)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := driver.Get(ctx, Ref{Key: "example.txt"}); err == nil || strings.Contains(err.Error(), "signed.txt") || strings.Contains(err.Error(), "signature") {
		t.Fatalf("Get() error = %v, want a redacted transport error", err)
	}
	if len(reachedSignedURL) == 0 {
		t.Fatal("GET did not follow the redirect")
	}
}

func TestWebDAVGetKeepsFollowingRedirectsThroughPublicRoute(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("missing WebDAV authorization on original request")
		}
		w.Header().Set("Location", "https://objects.example/signed.txt?signature=first%2Bsecond")
		w.WriteHeader(http.StatusFound)
	}).(*webdavDriver)
	var targets []string
	driver.publicGet = func(_ context.Context, target *url.URL) (*http.Response, error) {
		targets = append(targets, target.String())
		switch len(targets) {
		case 1:
			return &http.Response{
				StatusCode: http.StatusTemporaryRedirect,
				Header:     http.Header{"Location": {"/regional/signed.txt?signature=third%2Bfourth"}},
				Body:       http.NoBody,
			}, nil
		case 2:
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("streamed object")),
			}, nil
		default:
			t.Fatalf("unexpected public GET call %d", len(targets))
			return nil, nil
		}
	}
	body, err := driver.Get(t.Context(), Ref{Key: "example.txt"})
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if data, err := io.ReadAll(body); err != nil || string(data) != "streamed object" {
		t.Fatalf("ReadAll() = %q, %v", data, err)
	}
	if len(targets) != 2 || targets[0] != "https://objects.example/signed.txt?signature=first%2Bsecond" ||
		targets[1] != "https://objects.example/regional/signed.txt?signature=third%2Bfourth" {
		t.Fatalf("public targets = %v", targets)
	}
}

func TestWebDAVGetRejectsPublicRedirectBackToLocalOrigin(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dav/example.txt" {
			t.Errorf("redirect reached the original server at %s", r.URL.Path)
			return
		}
		w.Header().Set("Location", "https://objects.example/signed.txt?signature=example")
		w.WriteHeader(http.StatusFound)
	}).(*webdavDriver)
	var publicCalls int
	driver.publicGet = func(_ context.Context, _ *url.URL) (*http.Response, error) {
		publicCalls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {driver.endpoint.String() + "/other.txt"}},
			Body:       http.NoBody,
		}, nil
	}
	if _, err := driver.Get(t.Context(), Ref{Key: "example.txt"}); err == nil || publicCalls != 1 {
		t.Fatalf("Get() error = %v, public calls = %d", err, publicCalls)
	}
}

func TestWebDAVGetRejectsNonPublicHTTPSDestination(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://127.0.0.1/signed.txt?signature=example")
		w.WriteHeader(http.StatusFound)
	})
	if _, err := driver.Get(t.Context(), Ref{Key: "example.txt"}); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatalf("Get() error = %v, want a redacted redirect target error", err)
	}
}

func TestWebDAVGetRedactsPublicRequestFailure(t *testing.T) {
	driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "https://objects.example/signed.txt?signature=example")
		w.WriteHeader(http.StatusFound)
	}).(*webdavDriver)
	driver.publicGet = func(_ context.Context, target *url.URL) (*http.Response, error) {
		return nil, fmt.Errorf("could not read %s", target)
	}
	if _, err := driver.Get(t.Context(), Ref{Key: "example.txt"}); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatalf("Get() error = %v, want a redacted public transport error", err)
	}
}

func TestWebDAVWriteMethodsDoNotFollowRedirects(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(Driver) error
	}{
		{name: http.MethodPut, call: func(driver Driver) error {
			_, err := driver.Put(t.Context(), Ref{Key: "example.txt"}, strings.NewReader("body"), PutOptions{Size: 4})
			return err
		}},
		{name: http.MethodDelete, call: func(driver Driver) error {
			return driver.Delete(t.Context(), Ref{Key: "example.txt"})
		}},
		{name: "MKCOL", call: func(driver Driver) error {
			_, err := driver.Put(t.Context(), Ref{Key: "folder/example.txt"}, strings.NewReader("body"), PutOptions{Size: 4})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.name || r.URL.Path == "/dav/redirected" {
					t.Errorf("unexpected redirected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusOK)
					return
				}
				w.Header().Set("Location", "/dav/redirected")
				w.WriteHeader(http.StatusTemporaryRedirect)
			})
			if err := tc.call(driver); err == nil {
				t.Fatalf("%s succeeded after redirection", tc.name)
			}
		})
	}
}

func TestWebDAVProbeReadsObjectAndCleansUp(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrupt=%t", corrupt), func(t *testing.T) {
			var mu sync.Mutex
			var name, content string
			deleted := make(chan string, 1)
			driver := newTestWebDAV(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.Method {
				case http.MethodPut:
					name = r.URL.Path
					if !strings.HasPrefix(name, "/dav/oss-gateway-probe-") {
						t.Errorf("unexpected probe path %q", name)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read probe write: %v", err)
					}
					content = string(body)
					w.WriteHeader(http.StatusCreated)
				case http.MethodGet:
					switch r.URL.Path {
					case name:
						http.Redirect(w, r, "/dav/readback", http.StatusFound)
					case "/dav/readback":
						if corrupt {
							_, _ = io.WriteString(w, "different content")
						} else {
							_, _ = io.WriteString(w, content)
						}
					default:
						http.NotFound(w, r)
					}
				case http.MethodDelete:
					deleted <- r.URL.Path
					w.WriteHeader(http.StatusNoContent)
				default:
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			})
			if err := driver.Probe(t.Context()); (err != nil) != corrupt {
				t.Fatalf("Probe() error = %v, want failure = %t", err, corrupt)
			}
			select {
			case path := <-deleted:
				if path != name {
					t.Fatalf("deleted %q, want %q", path, name)
				}
			default:
				t.Fatal("probe object was not deleted")
			}
		})
	}
}
