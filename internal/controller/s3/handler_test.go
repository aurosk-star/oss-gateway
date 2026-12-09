package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	testAccessKey = "s3-test-access"
	testSecret    = "local-test-signing-secret"
)

func signTestRequest(t *testing.T, request *http.Request, payloadHash string) {
	t.Helper()
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)
	err := v4.NewSigner().SignHTTP(t.Context(), aws.Credentials{AccessKeyID: testAccessKey, SecretAccessKey: testSecret}, request, payloadHash, "s3", "us-east-1", time.Now(), func(options *v4.SignerOptions) {
		options.DisableURIPathEscaping = true
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAcceptsSDKSignatureAndValidatesPayload(t *testing.T) {
	body := []byte("object contents")
	sum := sha256.Sum256(body)
	request := httptest.NewRequest(http.MethodPut, "http://storage.example.test/bucket/%E4%B8%AD%20%2B%25.txt?b=2&a=1", bytes.NewReader(body))
	signTestRequest(t, request, hex.EncodeToString(sum[:]))
	signature, err := parseAuthorization(request, "us-east-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := signature.verify(request, testSecret); err != nil {
		t.Fatal(err)
	}
	data, err := signature.readBody(request, 100)
	if err != nil || !bytes.Equal(body, data) {
		t.Fatalf("read signed request: %q %v", data, err)
	}
}

func TestReadsDocumentedAWSChunkedTrailer(t *testing.T) {
	data := []byte("Hello world")
	checksum := base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(data)))
	request := httptest.NewRequest(http.MethodPut, "/bucket/sample.txt", bytes.NewBufferString(fmt.Sprintf("%x\r\n%s\r\n0\r\nx-amz-checksum-crc32:%s\r\n\r\n", len(data), data, checksum)))
	request.Header.Set("Content-Encoding", "aws-chunked")
	request.Header.Set("X-Amz-Decoded-Content-Length", "11")
	request.Header.Set("X-Amz-Trailer", "x-amz-checksum-crc32")
	signTestRequest(t, request, "STREAMING-UNSIGNED-PAYLOAD-TRAILER")
	signature, err := parseAuthorization(request, "us-east-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := signature.verify(request, testSecret); err != nil {
		t.Fatal(err)
	}
	body, err := signature.readBody(request, 11)
	if err != nil || !bytes.Equal(body, data) {
		t.Fatalf("read streaming request: %q %v", body, err)
	}
}

func TestMultipartChecksumScopes(t *testing.T) {
	const complete = "<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>&#34;part-etag&#34;</ETag></Part></CompleteMultipartUpload>"
	const keyPath = "/bucket/sample.txt"
	const uploadPath = keyPath + "?uploadId=test-upload"
	for _, tc := range []struct {
		name, method, path, body, header, value, code string
		status                                        int
	}{
		{"AWS CLI initiation", http.MethodPost, keyPath + "?uploads", "", "X-Amz-Checksum-Algorithm", "CRC64NVME", "", http.StatusOK},
		{"explicit checksum type", http.MethodPost, keyPath + "?uploads", "", "X-Amz-Checksum-Type", "FULL_OBJECT", "NotImplemented", http.StatusNotImplemented},
		{"explicit composite algorithm", http.MethodPost, keyPath + "?uploads", "", "X-Amz-Checksum-Algorithm", "SHA256", "NotImplemented", http.StatusNotImplemented},
		{"object checksum in completion header", http.MethodPost, uploadPath, complete, "X-Amz-Checksum-Crc64nvme", "invalid", "NotImplemented", http.StatusNotImplemented},
		{"unsupported part checksum in completion XML", http.MethodPost, uploadPath, strings.Replace(complete, "</Part>", "<ChecksumCRC32>AAAAAA==</ChecksumCRC32></Part>", 1), "", "", "NotImplemented", http.StatusNotImplemented},
		{"invalid CRC64NVME value in completion XML", http.MethodPost, uploadPath, strings.Replace(complete, "</Part>", "<ChecksumCRC64NVME>AAAAAA==</ChecksumCRC64NVME></Part>", 1), "", "", "BadDigest", http.StatusBadRequest},
		{"wrong CRC64NVME value in completion XML", http.MethodPost, uploadPath, strings.Replace(complete, "</Part>", "<ChecksumCRC64NVME>AAAAAAAAAAA=</ChecksumCRC64NVME></Part>", 1), "", "", "BadDigest", http.StatusBadRequest},
		{"wrong XML content checksum", http.MethodPost, uploadPath, complete, "Content-MD5", "AAAAAAAAAAAAAAAAAAAAAA==", "BadDigest", http.StatusBadRequest},
		{"invalid part payload checksum", http.MethodPut, uploadPath + "&partNumber=1", "sample", "X-Amz-Checksum-Crc32", "AAAAAA==", "BadDigest", http.StatusBadRequest},
		{"valid part payload checksum", http.MethodPut, uploadPath + "&partNumber=1", "sample", "X-Amz-Checksum-Crc32", base64.StdEncoding.EncodeToString(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte("sample")))), "", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.header != "" {
				request.Header.Set(tc.header, tc.value)
			}
			signTestRequest(t, request, hashString([]byte(tc.body)))
			response := httptest.NewRecorder()
			NewHandler(sdkBackend{}, "us-east-1", 1024).ServeHTTP(response, request)
			if response.Code != tc.status || tc.code != "" && !strings.Contains(response.Body.String(), "<Code>"+tc.code+"</Code>") {
				t.Fatalf("got status %d and body %q, want status %d and code %q", response.Code, response.Body.String(), tc.status, tc.code)
			}
		})
	}
}

type sdkBackend struct {
	Backend
	MultipartBackend
}

func (sdkBackend) LookupCredential(context.Context, string) (Credential, error) {
	return Credential{OwnerID: 1, BucketID: 1, SecretKey: testSecret, Read: true, Write: true, Delete: true}, nil
}

var sampleBucket = Bucket{ID: 1, OwnerID: 1, Name: "bucket", CreatedAt: time.Unix(1711000000, 0)}

func (sdkBackend) GetBucket(context.Context, Credential, string) (Bucket, error) {
	return sampleBucket, nil
}

func (sdkBackend) ListBuckets(context.Context, Credential) ([]Bucket, error) {
	return []Bucket{sampleBucket}, nil
}

func (sdkBackend) ListObjects(_ context.Context, _ Bucket, options ListOptions) (ListResult, error) {
	if options.Prefix != "nested/" || options.Delimiter != "/" || options.MaxKeys != 1 {
		return ListResult{}, fmt.Errorf("unexpected list arguments")
	}
	return ListResult{CommonPrefixes: []string{"nested/资料/"}, NextContinuationToken: "next"}, nil
}

var sampleObject = Object{
	Key: "nested/中文 + %.txt", Size: 6, ETag: "file-etag",
	ContentType: "text/plain", LastModified: time.Unix(1711000100, 0),
}

func (sdkBackend) PutObject(_ context.Context, _ Bucket, key string, input PutInput) (Object, error) {
	var data bytes.Buffer
	if err := input.Receive(128<<20, &data); err != nil {
		return Object{}, err
	}
	if key != sampleObject.Key || data.String() != "sample" || input.Metadata["source"] != "sdk" {
		return Object{}, fmt.Errorf("unexpected upload")
	}
	return sampleObject, nil
}

func (sdkBackend) GetObject(context.Context, Bucket, string) (Object, io.ReadSeekCloser, error) {
	return sampleObject, sampleReader{strings.NewReader("sample")}, nil
}

type sampleReader struct{ *strings.Reader }

func (sampleReader) Close() error { return nil }

func (sdkBackend) HeadObject(context.Context, Bucket, string) (Object, error) {
	return sampleObject, nil
}

func (sdkBackend) DeleteObject(context.Context, Bucket, string, Conditions) error { return nil }

func (sdkBackend) CreateMultipart(context.Context, Bucket, string, PutInput) (string, error) {
	return "test-upload", nil
}

func (sdkBackend) UploadPart(_ context.Context, _ Bucket, _, uploadID string, number int, receive func(io.Writer) error) (Part, error) {
	var data bytes.Buffer
	if err := receive(&data); err != nil {
		return Part{}, err
	}
	if uploadID != "test-upload" || number != 1 || data.String() != "sample" {
		return Part{}, fmt.Errorf("unexpected part")
	}
	return Part{Number: 1, ETag: "part-etag", Size: 6}, nil
}

func (sdkBackend) CompleteMultipart(_ context.Context, _ Bucket, _, uploadID string, parts []CompletedPart, _ Conditions) (Object, error) {
	if uploadID != "test-upload" || len(parts) != 1 || parts[0].Number != 1 || parts[0].ETag != `"part-etag"` {
		return Object{}, fmt.Errorf("unexpected multipart completion")
	}
	digest := MultipartChecksum()
	_, _ = io.WriteString(digest, "sample")
	if err := ValidateMultipartChecksum(parts[0].ChecksumCRC64NVME, digest); err != nil {
		return Object{}, err
	}
	return sampleObject, nil
}

func TestAWSGoSDKRequests(t *testing.T) {
	server := httptest.NewTLSServer(NewHandler(sdkBackend{}, "us-east-1", 1024))
	defer server.Close()
	client := sdk.New(sdk.Options{
		BaseEndpoint: aws.String(server.URL), Region: "us-east-1", UsePathStyle: true, HTTPClient: server.Client(),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: testAccessKey, SecretAccessKey: testSecret}, nil
		}),
	})
	ctx := t.Context()
	bucket := aws.String("bucket")
	key := aws.String(sampleObject.Key)
	buckets, err := client.ListBuckets(ctx, &sdk.ListBucketsInput{})
	if err != nil || len(buckets.Buckets) != 1 || aws.ToString(buckets.Buckets[0].Name) != "bucket" {
		t.Fatalf("list buckets: %v, %v", buckets, err)
	}
	list, err := client.ListObjectsV2(ctx, &sdk.ListObjectsV2Input{Bucket: bucket, Prefix: aws.String("nested/"), Delimiter: aws.String("/"), MaxKeys: aws.Int32(1), EncodingType: types.EncodingTypeUrl})
	if err != nil || !aws.ToBool(list.IsTruncated) || len(list.CommonPrefixes) != 1 || aws.ToString(list.NextContinuationToken) != "next" {
		t.Fatalf("list objects: %v, %v", list, err)
	}
	legacyList, err := client.ListObjects(ctx, &sdk.ListObjectsInput{Bucket: bucket, Prefix: aws.String("nested/"), Delimiter: aws.String("/"), MaxKeys: aws.Int32(1)})
	if err != nil || !aws.ToBool(legacyList.IsTruncated) || aws.ToString(legacyList.NextMarker) != "nested/资料/" {
		t.Fatalf("list objects with a marker: %v, %v", legacyList, err)
	}
	put, err := client.PutObject(ctx, &sdk.PutObjectInput{Bucket: bucket, Key: key, Body: bytes.NewBufferString("sample"), Metadata: map[string]string{"source": "sdk"}, ContentLength: aws.Int64(6)})
	if err != nil || aws.ToString(put.ETag) != `"file-etag"` {
		t.Fatalf("put object: %v, %v", put, err)
	}
	head, err := client.HeadObject(ctx, &sdk.HeadObjectInput{Bucket: bucket, Key: key})
	if err != nil || aws.ToInt64(head.ContentLength) != 6 {
		t.Fatalf("head object: %v, %v", head, err)
	}
	got, err := client.GetObject(ctx, &sdk.GetObjectInput{Bucket: bucket, Key: key, Range: aws.String("bytes=1-3"), ChecksumMode: types.ChecksumModeEnabled})
	if err != nil {
		t.Fatalf("get object: %v", err)
	}
	defer got.Body.Close()
	rangeBytes, err := io.ReadAll(got.Body)
	if err != nil || string(rangeBytes) != "amp" || aws.ToString(got.ContentRange) != "bytes 1-3/6" {
		t.Fatalf("get object range: %q, %v", rangeBytes, err)
	}
	start, err := client.CreateMultipartUpload(ctx, &sdk.CreateMultipartUploadInput{Bucket: bucket, Key: key})
	if err != nil || aws.ToString(start.UploadId) != "test-upload" {
		t.Fatalf("create multipart upload: %v, %v", start, err)
	}
	part, err := client.UploadPart(ctx, &sdk.UploadPartInput{Bucket: bucket, Key: key, UploadId: start.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewBufferString("sample"), ContentLength: aws.Int64(6)})
	if err != nil || aws.ToString(part.ETag) != `"part-etag"` || aws.ToString(part.ChecksumCRC64NVME) == "" {
		t.Fatalf("upload part: %v, %v", part, err)
	}
	finish, err := client.CompleteMultipartUpload(ctx, &sdk.CompleteMultipartUploadInput{Bucket: bucket, Key: key, UploadId: start.UploadId, MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{{ETag: part.ETag, PartNumber: aws.Int32(1), ChecksumCRC64NVME: part.ChecksumCRC64NVME}}}})
	if err != nil || aws.ToString(finish.ETag) != `"file-etag"` {
		t.Fatalf("complete multipart upload: %v, %v", finish, err)
	}
	deleted, err := client.DeleteObjects(ctx, &sdk.DeleteObjectsInput{Bucket: bucket, Delete: &types.Delete{Objects: []types.ObjectIdentifier{{Key: key}}}})
	if err != nil || len(deleted.Deleted) != 1 || aws.ToString(deleted.Deleted[0].Key) != sampleObject.Key {
		t.Fatalf("delete objects: %v, %v", deleted, err)
	}
}
