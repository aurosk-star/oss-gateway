package storage

import (
	"net/http"
	"net/url"
	"testing"
)

func TestSignedDeliveryUsesProxyPrefixAndMethod(t *testing.T) {
	driver, err := NewR2(t.Context(), Config{
		Endpoint: "https://objects.example.test", Bucket: "images", AccessKey: "test-access",
		SecretKey: "test-secret", CDNDomain: "https://cdn.example.test/r2", CDNMode: "signed_proxy",
	})
	if err != nil {
		t.Fatal(err)
	}
	signer := driver.(*s3Driver)
	ref := Ref{Key: "uploads/a b.png"}
	signatures := map[string]string{}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		location, err := signer.SignedDeliveryURL(t.Context(), ref, method, "gallery.example.test")
		if err != nil {
			t.Fatal(err)
		}
		got, err := url.Parse(location)
		if err != nil {
			t.Fatal(err)
		}
		if got.Host != "cdn.example.test" || got.EscapedPath() != "/r2/images/uploads/a%20b.png" || got.Query().Get("X-Amz-Expires") != "1800" {
			t.Fatalf("unexpected delivery URL for %s", method)
		}
		signatures[method] = got.Query().Get("X-Amz-Signature")
	}
	if signatures[http.MethodGet] == "" || signatures[http.MethodHead] == "" || signatures[http.MethodGet] == signatures[http.MethodHead] {
		t.Fatal("GET and HEAD must carry distinct signatures")
	}
	location, err := signer.SignedDeliveryURL(t.Context(), ref, http.MethodGet, "cdn.example.test")
	if err != nil || location != "" {
		t.Fatal("same-host CDN introduces a redirect loop")
	}
}
