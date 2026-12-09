package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrNotFound     = errors.New("storage object not found")
	ErrInvalidKey   = errors.New("invalid storage object key")
	ErrAccessDenied = errors.New("storage access denied")
)

type Ref struct {
	Key      string
	Metadata map[string]string
}
type PutOptions struct {
	Size                  int64
	ContentType, FileName string
	Public                bool
	Encrypted             bool
}
type Info struct {
	Size        int64
	ContentType string
	Modified    time.Time
	Metadata    map[string]string
}
type Driver interface {
	Put(context.Context, Ref, io.Reader, PutOptions) (Info, error)
	Get(context.Context, Ref) (io.ReadCloser, error)
	Stat(context.Context, Ref) (Info, error)
	Delete(context.Context, Ref) error
	Probe(context.Context) error
}

const MetadataEncrypted = "oneimg_encrypted"
const probeCleanupTimeout = 3 * time.Second

func verifyProbeReadback(reader io.ReadCloser, want string) error {
	data, readErr := io.ReadAll(io.LimitReader(reader, int64(len(want)+1)))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return err
	}
	if string(data) != want {
		return errors.New("probe returned unexpected data")
	}
	return nil
}

// StoredObjectReader preserves the bytes and metadata of an at-rest object.
type StoredObjectReader interface {
	GetStored(context.Context, Ref) (io.ReadCloser, Info, error)
}

type MultipartDriver interface {
	Driver
	Presign(context.Context, Ref, PutOptions, time.Duration) (string, error)
}

func ValidateKey(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "\\\x00\r\n?#") || strings.HasPrefix(raw, "//") {
		return "", ErrInvalidKey
	}
	key := strings.TrimPrefix(raw, "/")
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." || strings.Contains(part, ":") {
			return "", ErrInvalidKey
		}
	}
	return key, nil
}

func ValidateEndpoint(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("invalid storage endpoint")
	}
	return nil
}

func storageHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

type Config struct {
	Type          string `json:"type"`
	Endpoint      string `json:"endpoint"`
	Bucket        string `json:"bucket"`
	Region        string `json:"region"`
	AccessKey     string `json:"access_key"`
	SecretKey     string `json:"secret_key"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	Root          string `json:"root"`
	Token         string `json:"token"`
	ChatID        string `json:"chat_id"`
	PublicBaseURL string `json:"public_base_url"`
	CDNDomain     string `json:"cdn_domain"`
	CDNMode       string `json:"cdn_mode"`
}

func (c Config) Validate() error {
	switch c.Type {
	case "default":
		if c.Root == "" {
			return fmt.Errorf("local root is required")
		}
	case "s3", "r2":
		if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
			return fmt.Errorf("object storage bucket and credentials are required")
		}
		if err := ValidateEndpoint(c.Endpoint); err != nil {
			return err
		}
		if c.Type == "s3" {
			if _, _, err := s3Endpoint(c); err != nil {
				return err
			}
		}
	case "webdav":
		if c.Username == "" || c.Password == "" {
			return fmt.Errorf("webdav credentials are required")
		}
		if err := ValidateEndpoint(c.Endpoint); err != nil {
			return err
		}
	case "ftp":
		if c.Username == "" || c.Endpoint == "" {
			return fmt.Errorf("ftp host and credentials are required")
		}
	case "telegram":
		if c.Token == "" || c.ChatID == "" {
			return fmt.Errorf("telegram token and chat id are required")
		}
	default:
		return fmt.Errorf("unsupported storage type %q", c.Type)
	}
	return nil
}
