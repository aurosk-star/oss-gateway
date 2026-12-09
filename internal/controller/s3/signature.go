package s3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	signingAlgorithm  = "AWS4-HMAC-SHA256"
	emptyPayloadHash  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	signingTimeLayout = "20060102T150405Z"
)

var (
	signatureMismatch      = APIError{"SignatureDoesNotMatch", "The request signature does not match.", http.StatusForbidden}
	malformedAuthorization = APIError{"AuthorizationHeaderMalformed", "The authorization header is malformed.", http.StatusBadRequest}
)

type authorization struct {
	accessKey, scope, payloadHash, wireSignature string
	signedHeaders                                []string
	presigned                                    bool
	at                                           time.Time
	signingKey                                   []byte
}

func parseAuthorization(r *http.Request, region string, now time.Time) (*authorization, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) == 0 {
		return parsePresigned(r, region, now)
	}
	if len(headers) != 1 || !strings.HasPrefix(headers[0], signingAlgorithm+" ") {
		return nil, accessDenied
	}
	fields := make(map[string]string, 3)
	for _, piece := range strings.Split(strings.TrimPrefix(headers[0], signingAlgorithm+" "), ",") {
		key, value, found := strings.Cut(strings.TrimSpace(piece), "=")
		if !found || fields[key] != "" || value == "" {
			return nil, malformedAuthorization
		}
		fields[key] = value
	}
	scope := strings.Split(fields["Credential"], "/")
	if len(fields) != 3 || len(scope) != 5 || scope[0] == "" || len(scope[0]) > 128 || scope[2] != region || scope[3] != "s3" || scope[4] != "aws4_request" || !validHexHash(fields["Signature"]) {
		return nil, malformedAuthorization
	}
	at, err := time.Parse(signingTimeLayout, r.Header.Get("X-Amz-Date"))
	if err != nil || len(r.Header.Values("X-Amz-Date")) != 1 || at.Format("20060102") != scope[1] {
		return nil, malformedAuthorization
	}
	if at.Before(now.Add(-15*time.Minute)) || at.After(now.Add(15*time.Minute)) {
		return nil, APIError{"RequestTimeTooSkewed", "The difference between the request time and the server time is too large.", http.StatusForbidden}
	}
	signed := strings.Split(fields["SignedHeaders"], ";")
	hasHost, hasDate := false, false
	for index, name := range signed {
		if !headerToken(name) || strings.ToLower(name) != name || (index > 0 && signed[index-1] >= name) || name == "authorization" {
			return nil, malformedAuthorization
		}
		hasHost = hasHost || name == "host"
		hasDate = hasDate || name == "x-amz-date"
	}
	if !hasHost || !hasDate || len(r.Header.Values("X-Amz-Content-Sha256")) > 1 || r.Header.Get("X-Amz-Security-Token") != "" {
		return nil, malformedAuthorization
	}
	for name := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "x-amz-") && name != "x-amz-content-sha256" && !slices.Contains(signed, name) {
			return nil, malformedAuthorization
		}
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		payloadHash = emptyPayloadHash
	}
	if !validHexHash(payloadHash) && payloadHash != "UNSIGNED-PAYLOAD" &&
		payloadHash != "STREAMING-UNSIGNED-PAYLOAD-TRAILER" &&
		payloadHash != "STREAMING-AWS4-HMAC-SHA256-PAYLOAD" &&
		payloadHash != "STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER" {
		return nil, invalidArgument
	}
	return &authorization{
		accessKey: scope[0], scope: strings.Join(scope[1:], "/"),
		payloadHash: payloadHash, wireSignature: fields["Signature"],
		signedHeaders: signed, at: at,
	}, nil
}

func headerToken(name string) bool {
	if name == "" {
		return false
	}
	for _, char := range name {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", char) {
			continue
		}
		return false
	}
	return true
}

func validHexHash(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && strings.ToLower(value) == value
}

func (a *authorization) verify(r *http.Request, secret string) error {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return invalidArgument
	}
	if a.presigned {
		query.Del("X-Amz-Signature")
	}
	for key := range query {
		sort.Strings(query[key])
	}
	var headers strings.Builder
	for _, name := range a.signedHeaders {
		values := r.Header.Values(name)
		switch name {
		case "host":
			values = []string{r.Host}
		case "content-length":
			if r.ContentLength < 0 {
				return malformedAuthorization
			}
			values = []string{strconv.FormatInt(r.ContentLength, 10)}
		case "transfer-encoding":
			values = r.TransferEncoding
		}
		if len(values) == 0 {
			return malformedAuthorization
		}
		headers.WriteString(name)
		headers.WriteByte(':')
		for index, value := range values {
			if index > 0 {
				headers.WriteByte(',')
			}
			headers.WriteString(strings.Join(strings.Fields(value), " "))
		}
		headers.WriteByte('\n')
	}
	canonical := strings.Join([]string{
		r.Method, r.URL.EscapedPath(), strings.ReplaceAll(query.Encode(), "+", "%20"),
		headers.String(), strings.Join(a.signedHeaders, ";"), a.payloadHash,
	}, "\n")
	signingKey := signHMAC([]byte("AWS4"+secret), a.at.Format("20060102"))
	for _, scope := range strings.Split(a.scope, "/")[1:] {
		signingKey = signHMAC(signingKey, scope)
	}
	a.signingKey = signingKey
	message := strings.Join([]string{signingAlgorithm, a.at.Format(signingTimeLayout), a.scope, hashString([]byte(canonical))}, "\n")
	if !a.matches(message, a.wireSignature) {
		return signatureMismatch
	}
	return nil
}

func hashString(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func signHMAC(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(message))
	return mac.Sum(nil)
}

func (a *authorization) matches(message, signature string) bool {
	decoded, err := hex.DecodeString(signature)
	return err == nil && hmac.Equal(decoded, signHMAC(a.signingKey, message))
}
