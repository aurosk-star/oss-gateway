package s3

import (
	"encoding/xml"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (h *handler) serveObject(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket, target requestTarget, canRead bool) error {
	if len(target.query) != 0 {
		return notImplemented
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		return h.readObject(w, r, signature, bucket, target.key)
	case http.MethodPut:
		if r.Header.Get("X-Amz-Tagging") != "" {
			return notImplemented
		}
		if values := r.Header.Values("X-Amz-Copy-Source"); len(values) != 0 {
			if !canRead {
				return accessDenied
			}
			if len(values) != 1 || values[0] == "" {
				return invalidArgument
			}
			return h.copyObject(w, r, signature, bucket, target.key, values[0])
		}
		input, err := parsePutInput(r)
		if err != nil {
			return err
		}
		input.Receive = func(limit int64, dst io.Writer) error {
			return signature.writeBody(r, min(limit, h.maxObjectSize), dst)
		}
		object, err := h.backend.PutObject(r.Context(), bucket, target.key, input)
		if err != nil {
			return err
		}
		w.Header().Set("ETag", quoteETag(object.ETag))
		w.WriteHeader(http.StatusOK)
		return nil
	case http.MethodDelete:
		if _, err := signature.readBody(r, 0); err != nil {
			return err
		}
		if err := h.backend.DeleteObject(r.Context(), bucket, target.key, parseConditions(r)); err != nil {
			if apiError(err).Code != "NoSuchKey" {
				return err
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	default:
		return methodNotAllowed
	}
}

func (h *handler) readObject(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket, key string) error {
	if _, err := signature.readBody(r, 0); err != nil {
		return err
	}
	if strings.Count(r.Header.Get("Range"), ",") != 0 {
		return invalidArgument
	}

	var object Object
	var data io.ReadSeekCloser
	var err error
	if r.Method == http.MethodHead {
		object, err = h.backend.HeadObject(r.Context(), bucket, key)
	} else {
		object, data, err = h.backend.GetObject(r.Context(), bucket, key)
	}
	if err != nil {
		return err
	}
	if data != nil {
		defer data.Close()
	}
	if object.Size < 0 || r.Method == http.MethodGet && data == nil {
		return internalError
	}
	contentType := object.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", quoteETag(object.ETag))
	for name, value := range object.Metadata {
		if headerToken(name) && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl) {
			w.Header().Set("X-Amz-Meta-"+name, value)
		}
	}
	var reader io.ReadSeeker = data
	if r.Method == http.MethodHead {
		reader = &headReader{size: object.Size}
	}
	http.ServeContent(&objectResponse{ResponseWriter: w, request: r}, r, key, object.LastModified, reader)
	return nil
}

// Translate ServeContent errors into the protocol's XML envelope while
// keeping the standard implementation for byte ranges and preconditions.
type objectResponse struct {
	http.ResponseWriter
	request *http.Request
	failed  bool
}

func (w *objectResponse) WriteHeader(status int) {
	if status < 400 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.failed = true
	err := internalError
	switch status {
	case http.StatusPreconditionFailed:
		err = APIError{"PreconditionFailed", "The request precondition did not hold.", status}
	case http.StatusRequestedRangeNotSatisfiable:
		err = APIError{"InvalidRange", "The requested range is not satisfiable.", status}
	}
	w.Header().Del("Content-Length")
	w.Header().Del("Content-Type")
	w.Header().Set("Cache-Control", "private, no-store")
	writeError(w.ResponseWriter, w.request, err)
}

func (w *objectResponse) Write(body []byte) (int, error) {
	if w.failed {
		return len(body), nil
	}
	return w.ResponseWriter.Write(body)
}

// ServeContent only needs the seek operations for HEAD, so it can serve
// the reported size and process conditions without loading the object.
type headReader struct{ size, offset int64 }

func (r *headReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		r.offset = offset
	case io.SeekCurrent:
		r.offset += offset
	case io.SeekEnd:
		r.offset = r.size + offset
	}
	return r.offset, nil
}

func (r *headReader) Read([]byte) (int, error) { return 0, internalError }

func parseConditions(r *http.Request) Conditions {
	return Conditions{IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}
}

func parsePutInput(r *http.Request) (PutInput, error) {
	if acl := r.Header.Get("X-Amz-Acl"); acl != "" && acl != "private" {
		return PutInput{}, APIError{"AccessControlListNotSupported", "The bucket does not allow ACLs.", http.StatusBadRequest}
	}
	if class := r.Header.Get("X-Amz-Storage-Class"); class != "" && class != "STANDARD" {
		return PutInput{}, notImplemented
	}
	contentType := r.Header.Get("Content-Type")
	if contentType != "" {
		if _, _, err := mime.ParseMediaType(contentType); err != nil || len(contentType) > 255 {
			return PutInput{}, invalidArgument
		}
	}
	var total int
	metadata := map[string]string{}
	for header, values := range r.Header {
		name, ok := strings.CutPrefix(strings.ToLower(header), "x-amz-meta-")
		if !ok {
			continue
		}
		value := strings.Join(values, ",")
		total += len(header) + len(value)
		if total > 2048 || !headerToken(name) || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
			return PutInput{}, invalidArgument
		}
		metadata[name] = value
	}
	if len(metadata) == 0 {
		metadata = nil
	}
	return PutInput{ContentType: contentType, Metadata: metadata, Conditions: parseConditions(r)}, nil
}

func quoteETag(etag string) string {
	return "\"" + strings.Trim(etag, "\"") + "\""
}

type deleteRequest struct {
	XMLName xml.Name    `xml:"Delete"`
	Objects []deleteKey `xml:"Object"`
	Quiet   bool
}

type deleteKey struct{ Key, VersionId string }

type deleteFailure struct{ Key, Code, Message string }

type deleteResult struct {
	XMLName xml.Name        `xml:"DeleteResult"`
	XMLNS   string          `xml:"xmlns,attr"`
	Deleted []deleteKey     `xml:"Deleted,omitempty"`
	Errors  []deleteFailure `xml:"Error,omitempty"`
}

const xmlRequestLimit = 2 << 20

func (h *handler) deleteObjects(w http.ResponseWriter, r *http.Request, signature *authorization, bucket Bucket) error {
	body, err := signature.readBody(r, xmlRequestLimit)
	if err != nil {
		return err
	}
	var input deleteRequest
	if err := xml.Unmarshal(body, &input); err != nil || len(input.Objects) == 0 || len(input.Objects) > 1000 {
		return malformedXML
	}
	result := deleteResult{XMLNS: xmlNamespace}
	for _, key := range input.Objects {
		if key.Key == "" || len(key.Key) > 1024 || !utf8.ValidString(key.Key) || strings.ContainsFunc(key.Key, unicode.IsControl) {
			result.Errors = append(result.Errors, deleteFailure{key.Key, invalidArgument.Code, invalidArgument.Message})
			continue
		}
		if key.VersionId != "" {
			result.Errors = append(result.Errors, deleteFailure{key.Key, notImplemented.Code, notImplemented.Message})
			continue
		}
		if err := h.backend.DeleteObject(r.Context(), bucket, key.Key, Conditions{}); err != nil {
			apiErr := apiError(err)
			if apiErr.Code != "NoSuchKey" {
				result.Errors = append(result.Errors, deleteFailure{key.Key, apiErr.Code, apiErr.Message})
				continue
			}
		}
		if !input.Quiet {
			result.Deleted = append(result.Deleted, key)
		}
	}
	writeXML(w, http.StatusOK, result)
	return nil
}
