package storage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRuntimeDriverBlocksPrivateEndpointByDefault(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	inputs := []Config{
		{Type: "s3", Endpoint: server.URL, Bucket: "images", AccessKey: "key", SecretKey: "secret"},
		{Type: "r2", Endpoint: server.URL, Bucket: "images", AccessKey: "key", SecretKey: "secret"},
		{Type: "webdav", Endpoint: server.URL, Username: "user", Password: "password"},
		{Type: "telegram", Endpoint: server.URL, Token: "token", ChatID: "chat"},
	}
	for _, input := range inputs {
		t.Run(input.Type, func(t *testing.T) {
			driver, err := NewDriver(t.Context(), input, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := driver.Probe(t.Context()); err == nil {
				t.Fatal("private storage endpoint was accepted")
			}
		})
	}
	if count := requests.Load(); count != 0 {
		t.Fatalf("private storage endpoint received %d HTTP requests", count)
	}
}

func TestStorageHTTPClientBoundsResponseHeadersWithoutTimingOutTransfers(t *testing.T) {
	client := storageHTTPClient()
	if client.Timeout != 0 {
		t.Fatalf("client timeout = %s, want no whole-transfer timeout", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("client transport = %T, want *http.Transport", client.Transport)
	}
	if transport.ResponseHeaderTimeout == 0 {
		t.Fatal("response headers have no timeout")
	}
}

func TestOutboundPolicyDoesNotRouteStorageRequestsThroughProxyEnvironment(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:7890")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:7890")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:7890")

	policy, err := NewOutboundPolicy("", "")
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := policy.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("client transport = %T, want *http.Transport", policy.client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("storage requests must use the outbound policy dialer directly")
	}
}

func TestRuntimeStoragePinPreservesHostAndTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "example.com:") || r.TLS.ServerName != "example.com" {
			t.Errorf("Host = %q, TLS server name = %q", r.Host, r.TLS.ServerName)
		}
		if name, password, ok := r.BasicAuth(); !ok || name != "user" || password != "password" {
			t.Error("missing test storage credentials")
		}
		_, _ = io.WriteString(w, "download")
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewOutboundPolicy("example.com:"+port+"=127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	policy.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("DNS used for a pinned private endpoint")
		return nil, errors.New("unexpected DNS lookup")
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	transport := policy.client.Transport.(*http.Transport)
	transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	defer transport.CloseIdleConnections()
	driver, err := policy.NewDriver(t.Context(), Config{
		Type: "webdav", Endpoint: "https://example.com:" + port, Username: "user", Password: "password",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := driver.Get(t.Context(), Ref{Key: "test.txt"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if err := errors.Join(err, reader.Close()); err != nil || string(body) != "download" {
		t.Fatalf("Get = %q, %v", body, err)
	}
}

func TestRuntimeStorageAddressValidation(t *testing.T) {
	policy, err := NewOutboundPolicy("minio.internal:9000=10.0.0.2", "")
	if err != nil {
		t.Fatal(err)
	}
	policy.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host != "mixed.example." {
			t.Errorf("lookup of %q", host)
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("192.168.0.1")}, nil
	}
	if values, err := policy.addresses(t.Context(), "minio.internal", "9000"); err != nil || len(values) != 1 || values[0].String() != "10.0.0.2" {
		t.Fatalf("addresses = %v, %v", values, err)
	}
	for _, endpoint := range []string{"mixed.example:443", "169.254.169.254:80", "198.18.0.249:443", "localhost:80"} {
		if _, err := policy.dialContext(t.Context(), "tcp", endpoint); !errors.Is(err, errStorageEndpointBlocked) {
			t.Errorf("dialContext(%s) = %v", endpoint, err)
		}
	}
}

func TestRuntimeFTPPrivateEndpointRequiresConfiguration(t *testing.T) {
	fixture, _ := startFTPTestServer(t, make(map[string][]byte), nil)
	endpoint := fixture.(*ftpDriver).address
	cfg := Config{Type: "ftp", Endpoint: endpoint, Username: "user", Password: "pass"}
	driver, err := NewDriver(t.Context(), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Probe(t.Context()); !errors.Is(err, errStorageEndpointBlocked) {
		t.Fatalf("default Probe = %v", err)
	}
	policy, err := NewOutboundPolicy(endpoint, "")
	if err != nil {
		t.Fatal(err)
	}
	driver, err = policy.NewDriver(t.Context(), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
}
