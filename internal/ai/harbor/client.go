package harbor

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

var bucketName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

type Client struct {
	s3     *s3.Client
	bucket string
}

func NewClient(cfg Config) (*Client, error) {
	_, ipErr := netip.ParseAddr(cfg.Bucket)
	if !validEndpoint(cfg.Endpoint) || len(cfg.Bucket) < 3 || len(cfg.Bucket) > 63 || !bucketName.MatchString(cfg.Bucket) || ipErr == nil || strings.TrimSpace(cfg.AccessKey) == "" || strings.TrimSpace(cfg.SecretKey) == "" || strings.ContainsFunc(cfg.AccessKey, unicode.IsControl) || strings.ContainsFunc(cfg.SecretKey, unicode.IsControl) {
		return nil, ErrConfig
	}
	if cfg.Region == "" {
		cfg.Region = DefaultRegion
	}
	if cfg.Region != DefaultRegion {
		return nil, ErrConfig
	}
	httpClient := &http.Client{
		Timeout:       5 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	sdk := s3.New(s3.Options{
		Region:                     cfg.Region,
		BaseEndpoint:               aws.String(strings.TrimSuffix(cfg.Endpoint, "/")),
		UsePathStyle:               true,
		Credentials:                credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		HTTPClient:                 httpClient,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &Client{s3: sdk, bucket: cfg.Bucket}, nil
}

type Object struct {
	Key         string     `json:"key"`
	Bytes       int64      `json:"bytes"`
	ETag        string     `json:"etag,omitempty"`
	ContentType string     `json:"content_type,omitempty"`
	Modified    *time.Time `json:"modified,omitempty"`
}

type Page struct {
	Objects   []Object `json:"objects"`
	NextToken string   `json:"next_token,omitempty"`
}

func (c *Client) List(ctx context.Context, prefix, token string, limit int) (Page, error) {
	if limit == 0 {
		limit = MaxPageSize
	}
	if limit < 1 || limit > MaxPageSize || !validKeyText(prefix) || len(token) > 4096 {
		return Page{}, ErrInput
	}
	in := &s3.ListObjectsV2Input{Bucket: &c.bucket, Prefix: &prefix, MaxKeys: aws.Int32(int32(limit))}
	if token != "" {
		in.ContinuationToken = &token
	}
	out, err := c.s3.ListObjectsV2(ctx, in)
	if err != nil {
		return Page{}, remoteError(err)
	}
	page := Page{Objects: make([]Object, 0, len(out.Contents)), NextToken: aws.ToString(out.NextContinuationToken)}
	for _, object := range out.Contents {
		page.Objects = append(page.Objects, Object{Key: aws.ToString(object.Key), Bytes: aws.ToInt64(object.Size), ETag: aws.ToString(object.ETag), Modified: object.LastModified})
	}
	return page, nil
}

func (c *Client) Stat(ctx context.Context, key string) (Object, error) {
	if err := validateKey(key); err != nil {
		return Object{}, err
	}
	out, err := c.s3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &c.bucket, Key: &key})
	if err != nil {
		return Object{}, remoteError(err)
	}
	return Object{Key: key, Bytes: aws.ToInt64(out.ContentLength), ETag: aws.ToString(out.ETag), ContentType: aws.ToString(out.ContentType), Modified: out.LastModified}, nil
}

type Text struct {
	Key       string `json:"key"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (c *Client) ReadText(ctx context.Context, key string, limit int) (Text, error) {
	if limit == 0 {
		limit = MaxTextBytes
	}
	if limit < 1 || limit > MaxTextBytes {
		return Text{}, ErrInput
	}
	out, err := c.openObject(ctx, key)
	if err != nil {
		return Text{}, err
	}
	defer out.Body.Close()
	mimeType, params, parseErr := mime.ParseMediaType(aws.ToString(out.ContentType))
	if parseErr != nil || !isTextType(mimeType) {
		return Text{}, ErrInput
	}
	charset := strings.ToLower(params["charset"])
	if charset != "" && charset != "utf-8" && charset != "us-ascii" {
		return Text{}, ErrInput
	}
	data, err := io.ReadAll(io.LimitReader(out.Body, int64(limit+utf8.UTFMax)))
	if err != nil {
		return Text{}, ErrNetwork
	}
	truncated := len(data) > limit
	length := 0
	for length < len(data) && length < limit {
		r, size := utf8.DecodeRune(data[length:])
		if r == utf8.RuneError && size == 1 || unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' || charset == "us-ascii" && r > unicode.MaxASCII {
			return Text{}, ErrInput
		}
		if length+size > limit {
			break
		}
		length += size
	}
	return Text{Key: key, Text: string(data[:length]), Truncated: truncated}, nil
}

func isTextType(value string) bool {
	return strings.HasPrefix(value, "text/") || value == "application/json" || value == "application/xml" ||
		strings.HasSuffix(value, "+json") || strings.HasSuffix(value, "+xml")
}

func (c *Client) openObject(ctx context.Context, key string) (*s3.GetObjectOutput, error) {
	if err := validateKey(key); err != nil {
		return nil, err
	}
	object, err := c.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &c.bucket, Key: &key})
	if err != nil {
		return nil, remoteError(err)
	}
	return object, nil
}

func (c *Client) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if validateKey(key) != nil || validateLinkLifetime(ttl) != nil {
		return "", ErrInput
	}
	req, err := s3.NewPresignClient(c.s3).PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &c.bucket, Key: &key}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", remoteError(err)
	}
	return req.URL, nil
}

func contentType(header []byte) string {
	detected := http.DetectContentType(header)
	if bytes.HasPrefix(header, []byte{0xef, 0xbb, 0xbf}) {
		return "text/plain; charset=utf-8"
	}
	return detected
}
