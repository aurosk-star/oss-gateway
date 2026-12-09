package s3

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	xmlNamespace       = "http://s3.amazonaws.com/doc/2006-03-01/"
	defaultObjectLimit = 128 << 20
)

type Backend interface {
	LookupCredential(ctx context.Context, accessKey string) (Credential, error)
	ListBuckets(ctx context.Context, credential Credential) ([]Bucket, error)
	GetBucket(ctx context.Context, credential Credential, name string) (Bucket, error)
	ListObjects(ctx context.Context, bucket Bucket, opts ListOptions) (ListResult, error)
	HeadObject(ctx context.Context, bucket Bucket, key string) (Object, error)
	GetObject(ctx context.Context, bucket Bucket, key string) (Object, io.ReadSeekCloser, error)
	PutObject(ctx context.Context, bucket Bucket, key string, input PutInput) (Object, error)
	DeleteObject(ctx context.Context, bucket Bucket, key string, conditions Conditions) error
}

type Credential struct {
	OwnerID             int
	BucketID            int
	SecretKey           string
	Read, Write, Delete bool
}

type Bucket struct {
	ID        int
	OwnerID   int
	Name      string
	CreatedAt time.Time
}

type Object struct {
	Key, ETag, ContentType string
	Metadata               map[string]string
	Size                   int64
	LastModified           time.Time
}

type Conditions struct {
	IfMatch, IfNoneMatch string
}

type PutInput struct {
	Receive     func(limit int64, dst io.Writer) error
	ContentType string
	Metadata    map[string]string
	Conditions  Conditions
}

type ListOptions struct {
	Prefix, Delimiter, StartAfter, ContinuationToken string
	MaxKeys                                          int
}

type ListResult struct {
	Objects               []Object
	CommonPrefixes        []string
	NextContinuationToken string
}

type APIError struct {
	Code, Message string
	Status        int
}

func (e APIError) Error() string { return e.Message }

var (
	accessDenied     = APIError{"AccessDenied", "Access Denied.", http.StatusForbidden}
	invalidArgument  = APIError{"InvalidArgument", "Invalid request argument.", http.StatusBadRequest}
	invalidRequest   = APIError{"InvalidRequest", "Invalid request.", http.StatusBadRequest}
	methodNotAllowed = APIError{"MethodNotAllowed", "The specified method is not allowed against this resource.", http.StatusMethodNotAllowed}
	notImplemented   = APIError{"NotImplemented", "The requested operation is not implemented.", http.StatusNotImplemented}
	entityTooLarge   = APIError{"EntityTooLarge", "Your proposed upload exceeds the maximum allowed size.", http.StatusRequestEntityTooLarge}
	internalError    = APIError{"InternalError", "We encountered an internal error. Please try again.", http.StatusInternalServerError}
)

type handler struct {
	backend       Backend
	region        string
	maxObjectSize int64
	transfers     chan struct{}
	requests      atomic.Uint64
}

func NewHandler(backend Backend, region string, maxObjectSize int64) http.Handler {
	if region == "" {
		region = "us-east-1"
	}
	if maxObjectSize <= 0 || maxObjectSize > defaultObjectLimit {
		maxObjectSize = defaultObjectLimit
	}
	return &handler{backend: backend, region: region, maxObjectSize: maxObjectSize, transfers: make(chan struct{}, 4)}
}

type requestTarget struct {
	bucket, key string
	query       url.Values
}

func parseTarget(r *http.Request) (requestTarget, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return requestTarget{}, invalidArgument
	}
	for _, values := range query {
		if len(values) != 1 {
			return requestTarget{}, invalidArgument
		}
	}
	// AWS SDK clients include this signed operation name for tracing. Routing
	// uses the actual HTTP operation, as older clients omit the hint.
	query.Del("x-id")
	rawBucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	bucket, err := url.PathUnescape(rawBucket)
	if err != nil || strings.ContainsAny(bucket, "/\\") || rawBucket != bucket {
		return requestTarget{}, invalidArgument
	}
	key, err = url.PathUnescape(key)
	if err != nil || len(key) > 1024 || !utf8.ValidString(key) || strings.ContainsFunc(key, unicode.IsControl) {
		return requestTarget{}, invalidArgument
	}
	if bucket == "" && key != "" {
		return requestTarget{}, invalidArgument
	}
	return requestTarget{bucket, key, query}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestID := fmt.Sprintf("%016X%016X", time.Now().UnixNano(), h.requests.Add(1))
	w.Header().Set("X-Amz-Request-Id", requestID)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")

	signature, err := parseAuthorization(r, h.region, time.Now())
	if err != nil {
		writeError(w, r, err)
		return
	}
	credential, err := h.backend.LookupCredential(r.Context(), signature.accessKey)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := signature.verify(r, credential.SecretKey); err != nil {
		writeError(w, r, err)
		return
	}
	target, err := parseTarget(r)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if signature.presigned {
		if target.bucket == "" || target.key == "" {
			writeError(w, r, accessDenied)
			return
		}
		for _, field := range presignFields {
			target.query.Del(field)
		}
	}
	if target.bucket == "" {
		err = h.listBuckets(w, r, signature, credential, target.query)
	} else {
		var bucket Bucket
		bucket, err = h.backend.GetBucket(r.Context(), credential, target.bucket)
		if err == nil {
			if bucket.ID != credential.BucketID || bucket.OwnerID != credential.OwnerID {
				err = accessDenied
			} else {
				err = h.serveBucket(w, r, signature, credential, bucket, target)
			}
		}
	}
	if err != nil {
		writeError(w, r, err)
	}
}

func (h *handler) serveBucket(w http.ResponseWriter, r *http.Request, signature *authorization, credential Credential, bucket Bucket, target requestTarget) error {
	query := target.query
	action := "read"
	if r.Method == http.MethodDelete || query.Has("delete") {
		action = "delete"
	}
	if r.Method == http.MethodPut || query.Has("uploads") || query.Has("uploadId") {
		action = "write"
	}
	if (action == "read" && !credential.Read) || (action == "write" && !credential.Write) || (action == "delete" && !credential.Delete) {
		return accessDenied
	}

	// Limit both the downloaded response buffering and the request-body buffers.
	if (target.key != "" && (r.Method == http.MethodGet || r.Method == http.MethodPut || r.Method == http.MethodPost)) || query.Has("delete") {
		select {
		case h.transfers <- struct{}{}:
			defer func() { <-h.transfers }()
		default:
			w.Header().Set("Retry-After", "1")
			return APIError{"SlowDown", "Please reduce your request rate.", http.StatusServiceUnavailable}
		}
	}

	if query.Has("uploads") || query.Has("uploadId") || query.Has("partNumber") {
		return h.serveMultipart(w, r, signature, bucket, target)
	}
	if target.key != "" {
		return h.serveObject(w, r, signature, bucket, target, credential.Read)
	}

	w.Header().Set("X-Amz-Bucket-Region", h.region)
	switch {
	case r.Method == http.MethodHead && len(query) == 0:
		if _, err := signature.readBody(r, 0); err != nil {
			return err
		}
		w.WriteHeader(http.StatusOK)
		return nil
	case r.Method == http.MethodGet && query.Has("location") && len(query) == 1:
		if _, err := signature.readBody(r, 0); err != nil {
			return err
		}
		region := h.region
		if region == "us-east-1" {
			region = ""
		}
		writeXML(w, http.StatusOK, locationConstraint{XMLNS: xmlNamespace, Region: region})
		return nil
	case r.Method == http.MethodGet && query.Get("list-type") == "2":
		return h.listObjects(w, r, signature, bucket, query, false)
	case r.Method == http.MethodGet && hasOnlyQuery(query, "prefix", "delimiter", "marker", "max-keys", "encoding-type"):
		return h.listObjects(w, r, signature, bucket, query, true)
	case r.Method == http.MethodPost && query.Has("delete") && len(query) == 1:
		return h.deleteObjects(w, r, signature, bucket)
	default:
		return notImplemented
	}
}

func writeXML(w http.ResponseWriter, status int, document any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(document)
}

type errorDocument struct {
	XMLName   xml.Name `xml:"Error"`
	Code      string
	Message   string
	RequestID string `xml:"RequestId"`
}

func apiError(err error) APIError {
	var pointer *APIError
	if errors.As(err, &pointer) && pointer != nil && pointer.Status >= 400 && pointer.Status <= 599 {
		return *pointer
	}
	var value APIError
	if errors.As(err, &value) && value.Status >= 400 && value.Status <= 599 {
		return value
	}
	return internalError
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	apiErr := apiError(err)
	if r.Method == http.MethodHead {
		w.WriteHeader(apiErr.Status)
		return
	}
	writeXML(w, apiErr.Status, errorDocument{Code: apiErr.Code, Message: apiErr.Message, RequestID: w.Header().Get("X-Amz-Request-Id")})
}
