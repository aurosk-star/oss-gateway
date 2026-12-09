package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	awsv2 "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
)

var (
	ErrS3InvalidRegion          = errors.New("invalid S3 region")
	ErrS3EndpointBucketMismatch = errors.New("S3 endpoint bucket does not match configuration")
	ErrS3RequestRejected        = errors.New("S3 provider rejected bucket request")
	s3RegionPattern             = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	qiniuEndpointPattern        = regexp.MustCompile(`^(?:(.+)\.)?(s3\.([a-z]{2}-[a-z]+-[0-9]+)\.qiniucs\.com)$`)
)

func s3Endpoint(cfg Config) (endpoint, region string, err error) {
	if cfg.Type == "r2" {
		return cfg.Endpoint, "auto", nil
	}
	region = strings.TrimSpace(cfg.Region)
	if region != "" && !s3RegionPattern.MatchString(region) {
		return "", "", ErrS3InvalidRegion
	}
	endpoint = cfg.Endpoint
	target, err := url.Parse(endpoint)
	if err != nil {
		return "", "", err
	}
	match := qiniuEndpointPattern.FindStringSubmatch(strings.ToLower(strings.TrimSuffix(target.Hostname(), ".")))
	if match != nil && (target.EscapedPath() == "" || target.EscapedPath() == "/") {
		if region == "" {
			region = match[3]
		}
		if match[1] != "" {
			if match[1] != cfg.Bucket {
				return "", "", ErrS3EndpointBucketMismatch
			}
			// Our S3 client uses path-style requests. Use Qiniu's regional service
			// endpoint so the bucket appears only once in the signed request.
			port := target.Port()
			target.Host = match[2]
			if port != "" {
				target.Host = net.JoinHostPort(target.Host, port)
			}
			endpoint = target.String()
		}
	}
	if region == "" {
		region = "us-east-1"
	}
	return endpoint, region, nil
}

type s3Driver struct {
	client       *s3.Client
	presign      *s3.PresignClient
	bucket       string
	signedProxy  string
	cloudflareR2 bool
}

func NewS3(ctx context.Context, cfg Config) (Driver, error) {
	return newS3(ctx, cfg, storageHTTPClient())
}

func newS3(ctx context.Context, cfg Config, clientHTTP *http.Client) (Driver, error) {
	if cfg.Type != "s3" && cfg.Type != "r2" {
		return nil, fmt.Errorf("unsupported S3 storage type")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	endpoint, region, err := s3Endpoint(cfg)
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	host := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	loadOpts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, "")),
		awsconfig.WithRegion(region),
		awsconfig.WithHTTPClient(clientHTTP),
	}
	if endpoint != "" {
		loadOpts = append(loadOpts, awsconfig.WithBaseEndpoint(endpoint))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		o.UsePathStyle = true
		o.RequestChecksumCalculation = awsv2.RequestChecksumCalculationWhenRequired
	})
	driver := &s3Driver{
		client: client, presign: s3.NewPresignClient(client), bucket: cfg.Bucket,
		cloudflareR2: strings.HasSuffix(host, ".r2.cloudflarestorage.com"),
	}
	if cfg.Type == "r2" && cfg.CDNMode == "signed_proxy" {
		driver.signedProxy = cfg.CDNDomain
	}
	return driver, nil
}
func (d *s3Driver) Put(ctx context.Context, ref Ref, r io.Reader, o PutOptions) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	in := &s3.PutObjectInput{Bucket: &d.bucket, Key: &key, Body: r, ContentLength: awsv2.Int64(o.Size), ContentType: awsv2.String(o.ContentType)}
	_, err = d.client.PutObject(ctx, in, func(options *s3.Options) {
		if _, seekable := r.(io.Seeker); !seekable {
			options.APIOptions = append(options.APIOptions, v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware)
		}
	})
	if err != nil {
		return Info{}, s3Error(err)
	}
	return Info{Size: o.Size, ContentType: o.ContentType}, nil
}
func (d *s3Driver) Get(ctx context.Context, ref Ref) (io.ReadCloser, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return nil, err
	}
	out, err := d.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &d.bucket, Key: &key})
	if err != nil {
		return nil, s3Error(err)
	}
	return out.Body, nil
}
func (d *s3Driver) Stat(ctx context.Context, ref Ref) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	out, err := d.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &d.bucket, Key: &key})
	if err != nil {
		return Info{}, s3Error(err)
	}
	return Info{Size: awsv2.ToInt64(out.ContentLength), ContentType: awsv2.ToString(out.ContentType), Modified: awsv2.ToTime(out.LastModified), Metadata: out.Metadata}, nil
}
func (d *s3Driver) Delete(ctx context.Context, ref Ref) error {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return err
	}
	_, err = d.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &d.bucket, Key: &key})
	mapped := s3Error(err)
	if errors.Is(mapped, ErrNotFound) {
		return nil
	}
	return mapped
}
func (d *s3Driver) Probe(ctx context.Context) (probeErr error) {
	ref := Ref{Key: "oss-gateway-probe-" + uuid.NewString() + ".txt"}
	payload := "OSS Gateway storage test " + ref.Key
	result, writeErr := d.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &d.bucket,
		Key:           &ref.Key,
		Body:          strings.NewReader(payload),
		ContentLength: awsv2.Int64(int64(len(payload))),
		ContentType:   awsv2.String("text/plain"),
	}, func(o *s3.Options) {
		// A retried PUT could create another version of the probe object.
		o.Retryer = awsv2.NopRetryer{}
	})
	var responseError *smithyhttp.ResponseError
	if errors.As(writeErr, &responseError) && responseError.HTTPStatusCode() < http.StatusInternalServerError {
		return fmt.Errorf("write S3 probe object: %w", s3ProbeError(writeErr))
	}
	defer func() {
		if err := d.removeProbeObject(ctx, ref.Key, result); err != nil && !errors.Is(err, ErrNotFound) {
			probeErr = errors.Join(probeErr, fmt.Errorf("remove S3 probe object: %w", err))
		}
	}()
	if writeErr != nil {
		return fmt.Errorf("write S3 probe object: %w", s3ProbeError(writeErr))
	}
	reader, err := d.Get(ctx, ref)
	if err != nil {
		return fmt.Errorf("read S3 probe object: %w", s3ProbeError(err))
	}
	if err := verifyProbeReadback(reader, payload); err != nil {
		return fmt.Errorf("verify S3 probe object: %w", err)
	}
	return nil
}

func (d *s3Driver) removeProbeObject(ctx context.Context, key string, written *s3.PutObjectOutput) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), probeCleanupTimeout)
	defer cancel()
	var versionID *string
	if written != nil {
		versionID = written.VersionId
	} else {
		// The provider may have stored the object before the upload failed.
		// Only delete a confirmed object to avoid creating a delete marker.
		found, err := d.client.HeadObject(cleanup, &s3.HeadObjectInput{Bucket: &d.bucket, Key: &key})
		if err != nil {
			return s3ProbeError(err)
		}
		versionID = found.VersionId
	}
	// Cloudflare R2 returns a version header but rejects versionId on DeleteObject.
	if d.cloudflareR2 {
		versionID = nil
	}
	_, err := d.client.DeleteObject(cleanup, &s3.DeleteObjectInput{Bucket: &d.bucket, Key: &key, VersionId: versionID})
	return s3ProbeError(err)
}

func s3ProbeError(err error) error {
	var responseError *smithyhttp.ResponseError
	if errors.As(err, &responseError) && responseError.HTTPStatusCode() == http.StatusBadRequest {
		return ErrS3RequestRejected
	}
	return s3Error(err)
}
func (d *s3Driver) Presign(ctx context.Context, ref Ref, o PutOptions, ttl time.Duration) (string, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 || ttl > 15*time.Minute {
		ttl = 10 * time.Minute
	}
	out, err := d.presign.PresignPutObject(ctx, &s3.PutObjectInput{Bucket: &d.bucket, Key: &key, ContentType: awsv2.String(o.ContentType), ContentLength: awsv2.Int64(o.Size)}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", err
	}
	return out.URL, nil
}

func NewR2(ctx context.Context, cfg Config) (Driver, error) { cfg.Type = "r2"; return NewS3(ctx, cfg) }

func s3Error(err error) error {
	var apiError smithy.APIError
	if errors.As(err, &apiError) {
		switch apiError.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return ErrNotFound
		case "AccessDenied", "InvalidAccessKeyId":
			return ErrAccessDenied
		}
	}
	var responseError *smithyhttp.ResponseError
	if errors.As(err, &responseError) {
		switch responseError.HTTPStatusCode() {
		case http.StatusNotFound:
			return ErrNotFound
		case http.StatusUnauthorized, http.StatusForbidden:
			return ErrAccessDenied
		}
	}
	return err
}
