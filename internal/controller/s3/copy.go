package s3

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (h *handler) copyObject(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket, key, source string) error {
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	rawBucket, rawKey, slash := strings.Cut(strings.TrimPrefix(source, "/"), "/")
	if !slash || strings.Contains(rawKey, "?") {
		return invalidArgument
	}
	if rawBucket != bucket.Name {
		return accessDenied
	}
	from, err := url.PathUnescape(rawKey)
	if err != nil || from == "" || len(from) > 1024 || !utf8.ValidString(from) || strings.ContainsFunc(from, unicode.IsControl) {
		return invalidArgument
	}
	for _, condition := range []string{"X-Amz-Copy-Source-If-Match", "X-Amz-Copy-Source-If-None-Match",
		"X-Amz-Copy-Source-If-Modified-Since", "X-Amz-Copy-Source-If-Unmodified-Since"} {
		if r.Header.Get(condition) != "" {
			return notImplemented
		}
	}
	input, err := parsePutInput(r)
	if err != nil {
		return err
	}
	directive := r.Header.Get("X-Amz-Metadata-Directive")
	if directive != "" && directive != "COPY" && directive != "REPLACE" {
		return invalidArgument
	}
	original, data, err := h.backend.GetObject(r.Context(), bucket, from)
	if err != nil {
		return err
	}
	defer data.Close()
	if directive != "REPLACE" {
		input.Metadata = original.Metadata
		input.ContentType = original.ContentType
	}
	input.Receive = func(limit int64, dst io.Writer) error {
		if original.Size > limit {
			return entityTooLarge
		}
		n, err := io.Copy(dst, data)
		if err == nil && n != original.Size {
			return internalError
		}
		return err
	}
	copied, err := h.backend.PutObject(r.Context(), bucket, key, input)
	if err != nil {
		return err
	}
	writeXML(w, http.StatusOK, struct {
		XMLName      xml.Name `xml:"CopyObjectResult"`
		XMLNS        string   `xml:"xmlns,attr"`
		LastModified string
		ETag         string
	}{XMLNS: xmlNamespace, LastModified: copied.LastModified.UTC().Format(time.RFC3339Nano), ETag: quoteETag(copied.ETag)})
	return nil
}
