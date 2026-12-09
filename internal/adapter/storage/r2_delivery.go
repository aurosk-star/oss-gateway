package storage

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// SignedDeliveryURL is for a configured reverse proxy which restores the
// provider's Host and strips the CDN prefix before forwarding the request.
func (d *s3Driver) SignedDeliveryURL(ctx context.Context, ref Ref, method, requestHost string) (string, error) {
	if d.signedProxy == "" {
		return "", nil
	}
	base, err := url.Parse(d.signedProxy)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || strings.EqualFold(base.Host, requestHost) {
		return "", nil
	}
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return "", err
	}
	expiry := s3.WithPresignExpires(30 * time.Minute)
	var signedURL string
	switch method {
	case http.MethodGet:
		request, err := d.presign.PresignGetObject(ctx, &s3.GetObjectInput{
			Bucket: &d.bucket, Key: &key, ResponseCacheControl: aws.String("private, no-store"),
		}, expiry)
		if err != nil {
			return "", err
		}
		signedURL = request.URL
	case http.MethodHead:
		request, err := d.presign.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: &d.bucket, Key: &key}, expiry)
		if err != nil {
			return "", err
		}
		signedURL = request.URL
	default:
		return "", nil
	}
	signed, err := url.Parse(signedURL)
	if err != nil {
		return "", err
	}
	escaped := strings.TrimRight(base.EscapedPath(), "/") + signed.EscapedPath()
	base.Path, err = url.PathUnescape(escaped)
	if err != nil {
		return "", err
	}
	base.RawPath, base.RawQuery = escaped, signed.RawQuery
	return base.String(), nil
}
