package harbor

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const (
	MaxObjectBytes  = 128 << 20
	partBytes       = 16 << 20
	MaxTextBytes    = 256 << 10
	MaxPageSize     = 100
	MaxLinkLifetime = 7 * 24 * time.Hour
)

var (
	ErrInput    = errors.New("invalid input")
	ErrConfig   = errors.New("invalid configuration or configuration file permissions (required: 0600)")
	ErrAuth     = errors.New("authentication or permission denied")
	ErrConflict = errors.New("object already exists or write condition failed")
	ErrQuota    = errors.New("storage quota exceeded")
	ErrNotFound = errors.New("object or bucket not found")
	ErrNetwork  = errors.New("network request failed")
	ErrRemote   = errors.New("remote operation failed")
	ErrLocal    = errors.New("local file operation failed")
	ErrExists   = errors.New("local destination already exists")
	ErrUnknown  = errors.New("multipart completion outcome unknown; check the object before retrying")
)

func ErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrInput), errors.Is(err, ErrConfig):
		return "invalid_input"
	case errors.Is(err, ErrAuth):
		return "permission_denied"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrQuota):
		return "quota_exceeded"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrNetwork):
		return "network_error"
	case errors.Is(err, ErrLocal), errors.Is(err, ErrExists):
		return "local_io"
	case errors.Is(err, ErrUnknown):
		return "outcome_unknown"
	default:
		return "remote_error"
	}
}

func validKeyText(key string) bool {
	return len(key) <= 1024 && utf8.ValidString(key) && !strings.ContainsFunc(key, func(r rune) bool {
		return unicode.IsControl(r) || r == '\ufffe' || r == '\uffff'
	})
}

func validateKey(key string) error {
	if key == "" || !validKeyText(key) {
		return ErrInput
	}
	return nil
}

func validateLinkLifetime(ttl time.Duration) error {
	if ttl < time.Second || ttl > MaxLinkLifetime || ttl%time.Second != 0 {
		return ErrInput
	}
	return nil
}

func remoteError(err error) error {
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "QuotaExceeded":
			return ErrQuota
		case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "ExpiredToken", "InvalidToken":
			return ErrAuth
		case "PreconditionFailed", "ConditionalRequestConflict", "OperationAborted":
			return ErrConflict
		case "NoSuchKey", "NoSuchBucket", "NotFound":
			return ErrNotFound
		case "InvalidArgument", "EntityTooLarge", "InvalidRequest", "InvalidObjectName", "InvalidRange", "UnsupportedMediaType":
			return ErrInput
		}
	}
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) {
		switch response.HTTPStatusCode() {
		case 401, 403:
			return ErrAuth
		case 404:
			return ErrNotFound
		case 409, 412:
			return ErrConflict
		case 413, 415:
			return ErrInput
		}
		return ErrRemote
	}
	var request *smithyhttp.RequestSendError
	if errors.As(err, &request) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ErrNetwork
	}
	return ErrRemote
}
