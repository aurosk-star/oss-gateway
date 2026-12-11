package harbor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func (c *Client) PutFile(ctx context.Context, key, path string, overwrite bool) (Object, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Object{}, ErrLocal
	}
	defer file.Close()
	return c.PutOpenFile(ctx, key, file, overwrite)
}

func (c *Client) PutOpenFile(ctx context.Context, key string, file *os.File, overwrite bool) (Object, error) {
	if err := validateKey(key); err != nil {
		return Object{}, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Object{}, ErrLocal
	}
	size := info.Size()
	if size > MaxObjectBytes {
		return Object{}, ErrInput
	}
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return Object{}, ErrLocal
	}
	object := Object{Key: key, Bytes: size, ContentType: contentType(header[:n])}
	var condition *string
	if !overwrite {
		condition = aws.String("*")
	}
	if size > partBytes {
		object.ETag, err = c.putMultipart(ctx, file, object, condition)
		return object, err
	}
	out, err := c.s3.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &c.bucket, Key: &key, ContentType: &object.ContentType, ContentLength: &size,
		Body: io.NewSectionReader(file, 0, size), IfNoneMatch: condition,
	})
	if err != nil {
		return Object{}, remoteError(err)
	}
	object.ETag = aws.ToString(out.ETag)
	return object, nil
}

func (c *Client) putMultipart(ctx context.Context, file *os.File, object Object, condition *string) (string, error) {
	start, err := c.s3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &c.bucket, Key: &object.Key, ContentType: &object.ContentType}, noRetry)
	if err != nil {
		return "", remoteError(err)
	}
	if aws.ToString(start.UploadId) == "" {
		return "", ErrRemote
	}
	finished := false
	defer func() {
		if !finished {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = c.s3.AbortMultipartUpload(cleanup, &s3.AbortMultipartUploadInput{Bucket: &c.bucket, Key: &object.Key, UploadId: start.UploadId}, noRetry)
		}
	}()
	var parts []types.CompletedPart
	for offset := int64(0); offset < object.Bytes; offset += partBytes {
		size := min(partBytes, object.Bytes-offset)
		number := int32(len(parts) + 1)
		part, err := c.s3.UploadPart(ctx, &s3.UploadPartInput{
			Bucket: &c.bucket, Key: &object.Key, UploadId: start.UploadId, PartNumber: &number,
			Body: io.NewSectionReader(file, offset, size), ContentLength: &size,
		})
		if err != nil {
			return "", remoteError(err)
		}
		if aws.ToString(part.ETag) == "" {
			return "", ErrRemote
		}
		parts = append(parts, types.CompletedPart{PartNumber: &number, ETag: part.ETag, ChecksumCRC64NVME: part.ChecksumCRC64NVME})
	}
	complete := &s3.CompleteMultipartUploadInput{
		Bucket: &c.bucket, Key: &object.Key, UploadId: start.UploadId, IfNoneMatch: condition,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	}
	if ctx.Err() != nil {
		return "", ErrNetwork
	}
	out, err := c.s3.CompleteMultipartUpload(ctx, complete, noRetry)
	if err != nil && completionUncertain(err) {
		out, err = c.s3.CompleteMultipartUpload(ctx, complete, noRetry)
		if err != nil {
			return "", ErrUnknown
		}
	}
	if err != nil {
		return "", remoteError(err)
	}
	finished = true
	return aws.ToString(out.ETag), nil
}

func noRetry(options *s3.Options) {
	options.Retryer = aws.NopRetryer{}
}

func completionUncertain(err error) bool {
	var response *smithyhttp.ResponseError
	if errors.As(err, &response) {
		status := response.HTTPStatusCode()
		return status >= http.StatusInternalServerError || status >= 200 && status < 300
	}
	return true
}

func (c *Client) GetFile(ctx context.Context, key, path string) (Object, error) {
	var object Object
	err := DownloadFile(path, func(file *os.File) error {
		var err error
		object, err = c.GetTo(ctx, key, file)
		return err
	})
	if err != nil {
		return Object{}, err
	}
	return object, nil
}

func (c *Client) GetTo(ctx context.Context, key string, file *os.File) (Object, error) {
	out, err := c.openObject(ctx, key)
	if err != nil {
		return Object{}, err
	}
	defer out.Body.Close()
	if aws.ToInt64(out.ContentLength) > MaxObjectBytes {
		return Object{}, ErrInput
	}
	dst := &downloadWriter{file: file}
	n, err := io.Copy(dst, io.LimitReader(out.Body, MaxObjectBytes+1))
	if err != nil {
		if dst.err != nil {
			return Object{}, ErrLocal
		}
		return Object{}, ErrNetwork
	}
	if n > MaxObjectBytes {
		return Object{}, ErrInput
	}
	if out.ContentLength != nil && n != *out.ContentLength {
		return Object{}, ErrNetwork
	}
	return Object{Key: key, Bytes: n, ETag: aws.ToString(out.ETag), ContentType: aws.ToString(out.ContentType), Modified: out.LastModified}, nil
}

type downloadWriter struct {
	file *os.File
	err  error
}

func (w *downloadWriter) Write(data []byte) (int, error) {
	n, err := w.file.Write(data)
	w.err = err
	return n, err
}

func DownloadFile(path string, write func(*os.File) error) error {
	if path == "" {
		return ErrInput
	}
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return ErrLocal
	}
	defer parent.Close()
	return DownloadInRoot(parent, filepath.Base(path), write)
}

func DownloadInRoot(parent *os.Root, name string, write func(*os.File) error) error {
	if _, err := parent.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return ErrExists
		}
		return ErrLocal
	}
	var nonce [16]byte
	_, _ = rand.Read(nonce[:])
	temporary := ".objectharbor-download-" + hex.EncodeToString(nonce[:])
	file, err := parent.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrLocal
	}
	defer parent.Remove(temporary)
	defer file.Close()
	if err := write(file); err != nil {
		return err
	}
	if file.Close() != nil {
		return ErrLocal
	}
	if err := parent.Link(temporary, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrExists
		}
		return ErrLocal
	}
	return nil
}
