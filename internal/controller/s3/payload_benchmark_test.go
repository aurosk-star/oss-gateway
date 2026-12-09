package s3

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadBodyLength(t *testing.T) {
	for _, tc := range []struct {
		name     string
		declared int64
		limit    int64
		body     string
		want     error
	}{
		{"exact", 3, 3, "abc", nil},
		{"empty", 0, 3, "", nil},
		{"truncated", 3, 3, "ab", incompleteBody},
		{"longer than declared", 2, 3, "abc", incompleteBody},
		{"declared too large", 3, 2, "abc", entityTooLarge},
		{"unknown length", -1, 3, "abc", nil},
		{"unknown oversized", -1, 2, "abc", entityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "/bucket/object", bytes.NewBufferString(tc.body))
			request.ContentLength = tc.declared
			auth := authorization{payloadHash: hashString([]byte(tc.body))}
			actual, err := auth.readBody(request, tc.limit)
			if err != tc.want {
				t.Fatalf("readBody error = %v, want %v", err, tc.want)
			}
			if err == nil && string(actual) != tc.body {
				t.Fatalf("readBody content = %q", actual)
			}
		})
	}
}

func BenchmarkReadKnownLengthPayload(b *testing.B) {
	const size = 32 << 20
	payload := bytes.Repeat([]byte{42}, size)
	auth := authorization{payloadHash: hashString(payload)}
	b.ReportAllocs()
	b.SetBytes(size)
	b.ResetTimer()
	for range b.N {
		request := httptest.NewRequest(http.MethodPut, "/bucket/object", bytes.NewReader(payload))
		data, err := auth.readBody(request, size)
		if err != nil || len(data) != size {
			b.Fatalf("readBody len=%d err=%v", len(data), err)
		}
	}
}
