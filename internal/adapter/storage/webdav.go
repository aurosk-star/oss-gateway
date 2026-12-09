package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"oneimg/internal/adapter/media"
)

const (
	maxWebDAVPropertyBytes = 1 << 20
	maxWebDAVRedirects     = 5
)

var (
	errInvalidWebDAVProperties = errors.New("invalid WebDAV property response")
	errWebDAVRedirectTarget    = errors.New("WebDAV redirect target rejected")
)

type webdavDriver struct {
	endpoint   *url.URL
	user, pass string
	client     *http.Client
	publicGet  func(context.Context, *url.URL) (*http.Response, error)
}

func NewWebDAV(cfg Config) (Driver, error) {
	return newWebDAV(cfg, storageHTTPClient(), media.GetPublicHTTPS)
}

func newWebDAV(cfg Config, client *http.Client, publicGet func(context.Context, *url.URL) (*http.Response, error)) (Driver, error) {
	if cfg.Type != "webdav" {
		return nil, fmt.Errorf("unsupported WebDAV storage type")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil {
		return nil, err
	}
	return &webdavDriver{
		endpoint: endpoint, user: cfg.Username, pass: cfg.Password,
		client: client, publicGet: publicGet,
	}, nil
}

func (d *webdavDriver) objectURL(key string) *url.URL {
	u := *d.endpoint
	u.Path = strings.TrimRight(d.endpoint.Path, "/") + "/" + key
	u.RawPath = strings.TrimRight(d.endpoint.EscapedPath(), "/") + "/" + strings.TrimPrefix((&url.URL{Path: "/" + key}).EscapedPath(), "/")
	return &u
}

func (d *webdavDriver) request(ctx context.Context, method string, target *url.URL, body io.Reader, options PutOptions) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, webDAVRequestError(ctx)
	}
	req.SetBasicAuth(d.user, d.pass)
	if method == "PROPFIND" {
		req.Header.Set("Depth", "0")
	}
	if method == http.MethodPut {
		req.ContentLength = options.Size
		if options.ContentType != "" {
			req.Header.Set("Content-Type", options.ContentType)
		}
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, webDAVRequestError(ctx)
	}
	return resp, nil
}

func webDAVRequestError(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("WebDAV request failed")
}

func (d *webdavDriver) Put(ctx context.Context, ref Ref, r io.Reader, options PutOptions) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	if options.Size < 0 {
		return Info{}, fmt.Errorf("invalid object size")
	}
	parent := path.Dir(key)
	if parent != "." {
		directory := ""
		for _, component := range strings.Split(parent, "/") {
			directory = path.Join(directory, component)
			resp, err := d.request(ctx, "MKCOL", d.objectURL(directory), nil, PutOptions{})
			if err != nil {
				return Info{}, err
			}
			resp.Body.Close()
			// Existing collections cause WebDAV MKCOL to return 405.
			if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusMethodNotAllowed {
				return Info{}, statusError(resp.StatusCode)
			}
		}
	}
	resp, err := d.request(ctx, http.MethodPut, d.objectURL(key), r, options)
	if err != nil {
		return Info{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return Info{}, statusError(resp.StatusCode)
	}
	return Info{Size: options.Size, ContentType: options.ContentType}, nil
}

func (d *webdavDriver) Get(ctx context.Context, ref Ref) (io.ReadCloser, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return nil, err
	}
	resp, err := d.download(ctx, d.objectURL(key))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp.Body, nil
}

func (d *webdavDriver) download(ctx context.Context, target *url.URL) (*http.Response, error) {
	usePublicRoute := false
	for hops := 0; ; hops++ {
		var resp *http.Response
		var err error
		if usePublicRoute {
			if target.Scheme != "https" {
				return nil, errWebDAVRedirectTarget
			}
			resp, err = d.publicGet(ctx, target)
			if errors.Is(err, media.ErrInvalidURL) {
				return nil, errWebDAVRedirectTarget
			}
		} else {
			resp, err = d.request(ctx, http.MethodGet, target, nil, PutOptions{})
		}
		if err != nil {
			return nil, webDAVRequestError(ctx)
		}
		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
			http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		default:
			return resp, nil
		}
		resp.Body.Close()
		if hops >= maxWebDAVRedirects {
			return nil, errors.New("WebDAV redirect limit exceeded")
		}
		location := strings.TrimSpace(resp.Header.Get("Location"))
		next, err := target.Parse(location)
		if err != nil || location == "" || next.User != nil || next.Opaque != "" || next.Hostname() == "" {
			return nil, errWebDAVRedirectTarget
		}
		// After leaving the configured origin, every hop uses the public
		// transport, including any redirect back to the configured hostname.
		usePublicRoute = usePublicRoute || !sameWebDAVOrigin(d.endpoint, next)
		target = next
	}
}

func sameWebDAVOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && webDAVPort(a) == webDAVPort(b)
}

func webDAVPort(target *url.URL) string {
	if port := target.Port(); port != "" {
		return port
	}
	if target.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (d *webdavDriver) Stat(ctx context.Context, ref Ref) (Info, error) {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return Info{}, err
	}
	resp, err := d.request(ctx, "PROPFIND", d.objectURL(key), nil, PutOptions{})
	if err != nil {
		return Info{}, err
	}
	if resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented {
		resp.Body.Close()
		return d.headStat(ctx, key)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return Info{}, statusError(resp.StatusCode)
	}
	return readWebDAVProperties(resp.Body)
}

func readWebDAVProperties(body io.Reader) (Info, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxWebDAVPropertyBytes+1))
	if err != nil {
		return Info{}, errors.New("could not read WebDAV property response")
	}
	if len(data) > maxWebDAVPropertyBytes {
		return Info{}, errors.New("WebDAV property response exceeds size limit")
	}
	var result struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Status    string `xml:"status"`
			PropStats []struct {
				Status     string `xml:"status"`
				Properties struct {
					Size        string `xml:"getcontentlength"`
					ContentType string `xml:"getcontenttype"`
					Modified    string `xml:"getlastmodified"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	if err := xml.Unmarshal(data, &result); err != nil || len(result.Responses) > 1 {
		return Info{}, errInvalidWebDAVProperties
	}
	if len(result.Responses) == 0 {
		return Info{}, ErrNotFound
	}
	resource := result.Responses[0]
	if resource.Status != "" {
		status := parseWebDAVStatus(resource.Status)
		if status == 0 {
			return Info{}, errInvalidWebDAVProperties
		}
		if status/100 != 2 {
			return Info{}, statusError(status)
		}
	}

	info := Info{Size: -1}
	var found bool
	var accessDenied bool
	for _, propStat := range resource.PropStats {
		status := parseWebDAVStatus(propStat.Status)
		if status/100 != 2 {
			accessDenied = accessDenied || status == http.StatusUnauthorized || status == http.StatusForbidden
			continue
		}
		found = true
		if size, err := strconv.ParseInt(strings.TrimSpace(propStat.Properties.Size), 10, 64); err == nil && size >= 0 {
			info.Size = size
		}
		if contentType := strings.TrimSpace(propStat.Properties.ContentType); contentType != "" {
			info.ContentType = contentType
		}
		if modified, err := http.ParseTime(strings.TrimSpace(propStat.Properties.Modified)); err == nil {
			info.Modified = modified
		}
	}
	if found {
		return info, nil
	}
	if accessDenied {
		return Info{}, ErrAccessDenied
	}
	return Info{}, ErrNotFound
}

func parseWebDAVStatus(status string) int {
	fields := strings.Fields(status)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") || len(fields[1]) != 3 {
		return 0
	}
	code, _ := strconv.Atoi(fields[1])
	return code
}

func (d *webdavDriver) headStat(ctx context.Context, key string) (Info, error) {
	resp, err := d.request(ctx, http.MethodHead, d.objectURL(key), nil, PutOptions{})
	if err != nil {
		return Info{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return Info{}, statusError(resp.StatusCode)
	}
	modified, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return Info{Size: resp.ContentLength, ContentType: resp.Header.Get("Content-Type"), Modified: modified}, nil
}

func (d *webdavDriver) Delete(ctx context.Context, ref Ref) error {
	key, err := ValidateKey(ref.Key)
	if err != nil {
		return err
	}
	resp, err := d.request(ctx, http.MethodDelete, d.objectURL(key), nil, PutOptions{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode/100 == 2 {
		return nil
	}
	return statusError(resp.StatusCode)
}

func (d *webdavDriver) Probe(ctx context.Context) (probeErr error) {
	const payload = "OSS Gateway WebDAV test"
	ref := Ref{Key: "oss-gateway-probe-" + uuid.NewString() + ".txt"}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := d.Delete(cleanup, ref); err != nil && !errors.Is(err, ErrNotFound) {
			probeErr = errors.Join(probeErr, fmt.Errorf("remove WebDAV probe object: %w", err))
		}
	}()
	if _, err := d.Put(ctx, ref, strings.NewReader(payload), PutOptions{Size: int64(len(payload)), ContentType: "text/plain"}); err != nil {
		return fmt.Errorf("write WebDAV probe object: %w", err)
	}
	reader, err := d.Get(ctx, ref)
	if err != nil {
		return fmt.Errorf("read WebDAV probe object: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, int64(len(payload)+1)))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return webDAVRequestError(ctx)
	}
	if string(data) != payload {
		return errors.New("WebDAV probe returned unexpected data")
	}
	return nil
}

func statusError(code int) error {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrAccessDenied
	case http.StatusNotFound, http.StatusGone:
		return ErrNotFound
	}
	return fmt.Errorf("storage provider returned HTTP %d", code)
}
