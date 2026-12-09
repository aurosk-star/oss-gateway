package media

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestGetPublicHTTPSRejectsUnsafeTargets(t *testing.T) {
	for _, raw := range []string{
		"http://objects.example/file",
		"https://127.0.0.1/file",
		"https://user:pass@objects.example/file",
	} {
		target, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := GetPublicHTTPS(t.Context(), target); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("expected an invalid URL error, got %v", err)
		}
	}
}

func TestGetPublicHTTPSDoesNotFollowRedirectsOrAddSensitiveHeaders(t *testing.T) {
	target, err := url.Parse("https://objects.example/path%20with%20spaces?signature=abc%2Bdef")
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	client := *publicHTTPSClient
	client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.Method != http.MethodGet || req.URL.String() != target.String() || len(req.Header) != 0 {
			t.Error("public request changed the signed URL or added headers")
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {"https://other.example/file"}},
			Body:       http.NoBody,
		}, nil
	})
	resp, err := getPublicHTTPS(t.Context(), &client, target)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound || requests != 1 {
		t.Fatalf("response status = %d, requests = %d", resp.StatusCode, requests)
	}
}

func TestGetPublicHTTPSRedactsRequestErrors(t *testing.T) {
	target, err := url.Parse("https://objects.example/path?signature=example")
	if err != nil {
		t.Fatal(err)
	}
	client := *publicHTTPSClient
	client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("could not read %s", req.URL)
	})
	if _, err := getPublicHTTPS(t.Context(), &client, target); err == nil || strings.Contains(err.Error(), "signature") {
		t.Fatalf("GET error = %v, want a redacted transport error", err)
	}
}
