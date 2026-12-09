package s3

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var presignFields = []string{
	"X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date",
	"X-Amz-Expires", "X-Amz-SignedHeaders", "X-Amz-Signature",
}

func parsePresigned(r *http.Request, region string, now time.Time) (*authorization, error) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return nil, accessDenied
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || query.Get("X-Amz-Algorithm") != signingAlgorithm {
		return nil, accessDenied
	}
	for _, field := range presignFields {
		if len(query[field]) != 1 {
			return nil, malformedAuthorization
		}
	}
	scope := strings.Split(query.Get("X-Amz-Credential"), "/")
	signature := query.Get("X-Amz-Signature")
	at, err := time.Parse(signingTimeLayout, query.Get("X-Amz-Date"))
	if err != nil || len(scope) != 5 || scope[0] == "" || len(scope[0]) > 128 ||
		scope[1] != at.Format("20060102") || scope[2] != region || scope[3] != "s3" || scope[4] != "aws4_request" || !validHexHash(signature) {
		return nil, malformedAuthorization
	}
	seconds, err := strconv.ParseUint(query.Get("X-Amz-Expires"), 10, 32)
	if err != nil || seconds == 0 || seconds > 7*24*60*60 {
		return nil, malformedAuthorization
	}
	if at.After(now.Add(15*time.Minute)) || !now.Before(at.Add(time.Duration(seconds)*time.Second)) {
		return nil, APIError{"AccessDenied", "The presigned request is expired or not yet valid.", http.StatusForbidden}
	}
	signed := strings.Split(query.Get("X-Amz-SignedHeaders"), ";")
	if !slices.Contains(signed, "host") {
		return nil, malformedAuthorization
	}
	for index, name := range signed {
		if !headerToken(name) || name != strings.ToLower(name) || name == "authorization" ||
			(index > 0 && signed[index-1] >= name) {
			return nil, malformedAuthorization
		}
	}
	for name := range r.Header {
		name = strings.ToLower(name)
		if strings.HasPrefix(name, "x-amz-") && !slices.Contains(signed, name) {
			return nil, malformedAuthorization
		}
	}
	return &authorization{accessKey: scope[0], scope: strings.Join(scope[1:], "/"), presigned: true,
		payloadHash: "UNSIGNED-PAYLOAD", wireSignature: signature, signedHeaders: signed, at: at}, nil
}
