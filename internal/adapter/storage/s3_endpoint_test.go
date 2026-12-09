package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestS3ProbeCleansUpWhenWriteResponseIsUncertain(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, r.Method)
		switch r.Method {
		case http.MethodPut:
			path = r.URL.Path
			w.WriteHeader(http.StatusInternalServerError)
		case http.MethodHead:
			if r.URL.Path != path {
				t.Error("probe did not look up the potentially written object")
			}
			w.Header().Set("X-Amz-Version-Id", "committed-version")
		case http.MethodDelete:
			if r.URL.Path != path || r.URL.Query().Get("versionId") != "committed-version" {
				t.Error("cleanup did not target the potentially written object version")
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	driver, err := NewS3(t.Context(), Config{
		Type: "s3", Endpoint: server.URL, Bucket: "images", AccessKey: "test-key", SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Probe(t.Context()); err == nil {
		t.Error("probe accepted an unconfirmed write")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(methods, []string{"PUT", "HEAD", "DELETE"}) {
		t.Fatalf("probe requests = %v", methods)
	}
}

func TestS3ProbeVerifiesReadbackAndDeletesVersion(t *testing.T) {
	for _, provider := range []string{"s3", "r2"} {
		for _, corrupt := range []bool{false, true} {
			name := provider
			if corrupt {
				name += "/corrupt"
			}
			t.Run(name, func(t *testing.T) {
				var mu sync.Mutex
				var methods []string
				var path string
				var contents []byte
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					methods = append(methods, r.Method)
					switch r.Method {
					case http.MethodPut:
						path = r.URL.Path
						if !strings.HasPrefix(path, "/images/") || path == "/images/" {
							t.Errorf("probe object path = %q", path)
						}
						var err error
						contents, err = io.ReadAll(r.Body)
						if err != nil {
							t.Error(err)
						}
						w.Header().Set("X-Amz-Version-Id", "probe-version")
					case http.MethodGet:
						if r.URL.Path != path || len(contents) == 0 {
							t.Error("probe read did not target the written object")
						}
						if corrupt {
							_, _ = io.WriteString(w, "corrupt")
							return
						}
						_, _ = w.Write(contents)
					case http.MethodDelete:
						if r.URL.Path != path || r.URL.Query().Get("versionId") != "probe-version" {
							t.Error("cleanup did not target the written object version")
						}
						contents = nil
						w.WriteHeader(http.StatusNoContent)
					}
				}))
				defer server.Close()
				driver, err := NewS3(t.Context(), Config{
					Type: provider, Endpoint: server.URL, Bucket: "images", AccessKey: "test-key", SecretKey: "test-secret",
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := driver.Probe(t.Context()); (err != nil) != corrupt {
					t.Fatalf("Probe() = %v, want failure = %t", err, corrupt)
				}
				mu.Lock()
				defer mu.Unlock()
				if strings.Join(methods, " ") != "PUT GET DELETE" || contents != nil {
					t.Fatalf("probe requests = %v, object remains = %t", methods, contents != nil)
				}
			})
		}
	}
}

func TestS3EndpointAndSigningRegion(t *testing.T) {
	for _, tc := range []struct {
		name, provider, endpoint, region, host, signingRegion string
	}{
		{"Qiniu bucket hostname", "s3", "https://images.s3.cn-south-1.qiniucs.com", "", "s3.cn-south-1.qiniucs.com", "cn-south-1"},
		{"Qiniu regional hostname", "s3", "https://s3.ap-southeast-2.qiniucs.com", "", "s3.ap-southeast-2.qiniucs.com", "ap-southeast-2"},
		{"explicit region", "s3", "https://storage.example.com", "eu-central-1", "storage.example.com", "eu-central-1"},
		{"legacy default", "s3", "https://storage.example.com", "", "storage.example.com", "us-east-1"},
		{"R2", "r2", "https://account.r2.cloudflarestorage.com", "", "account.r2.cloudflarestorage.com", "auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver, err := NewS3(t.Context(), Config{
				Type: tc.provider, Endpoint: tc.endpoint, Bucket: "images", Region: tc.region, AccessKey: "test-key", SecretKey: "test-secret",
			})
			if err != nil {
				t.Fatal(err)
			}
			probe := driver.(*s3Driver)
			var content []byte
			probe.client = s3.New(probe.client.Options(), func(options *s3.Options) {
				options.HTTPClient = &http.Client{Transport: s3ProbeTransport(func(req *http.Request) (*http.Response, error) {
					if req.URL.Host != tc.host || !strings.HasPrefix(req.URL.Path, "/images/oss-gateway-probe-") {
						t.Errorf("probe request = %s %s, want an object in https://%s/images", req.Method, req.URL, tc.host)
					}
					if value := req.Header.Get("Authorization"); !strings.Contains(value, "/"+tc.signingRegion+"/s3/aws4_request") {
						t.Errorf("request was not signed for %s", tc.signingRegion)
					}
					response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
					switch req.Method {
					case http.MethodPut:
						var err error
						content, err = io.ReadAll(req.Body)
						if err != nil {
							t.Error(err)
						}
						if tc.name == "R2" {
							response.Header.Set("X-Amz-Version-Id", "r2-object-version")
						}
					case http.MethodGet:
						response.Body = io.NopCloser(strings.NewReader(string(content)))
					case http.MethodDelete:
						response.StatusCode = http.StatusNoContent
						if tc.name == "R2" && req.URL.Query().Has("versionId") {
							t.Error("Cloudflare R2 probe sent an unsupported versionId")
							response.StatusCode = http.StatusNotImplemented
						}
					default:
						t.Errorf("unexpected probe request %s", req.Method)
					}
					return response, nil
				})}
			})
			if err := probe.Probe(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestS3EndpointRejectsMismatchedQiniuBucket(t *testing.T) {
	_, err := NewS3(t.Context(), Config{
		Type: "s3", Endpoint: "https://another.s3.cn-south-1.qiniucs.com", Bucket: "images", AccessKey: "test-key", SecretKey: "test-secret",
	})
	if !errors.Is(err, ErrS3EndpointBucketMismatch) {
		t.Fatalf("NewS3: got %v, want ErrS3EndpointBucketMismatch", err)
	}
}

func TestS3ProbeClassifiesBadRequest(t *testing.T) {
	driver, err := NewS3(context.Background(), Config{
		Type: "s3", Endpoint: "https://storage.example.com", Bucket: "images", AccessKey: "test-key", SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	probe := driver.(*s3Driver)
	probe.client = s3.New(probe.client.Options(), func(options *s3.Options) {
		options.HTTPClient = &http.Client{Transport: s3ProbeTransport(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("provider detail"))}, nil
		})}
	})
	if err := probe.Probe(t.Context()); !errors.Is(err, ErrS3RequestRejected) {
		t.Fatalf("Probe: got %v, want ErrS3RequestRejected", err)
	}
}

type s3ProbeTransport func(*http.Request) (*http.Response, error)

func (transport s3ProbeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}
