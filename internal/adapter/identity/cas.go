package identity

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const (
	casXMLNamespace    = "http://www.yale.edu/tp/cas"
	casRequestTimeout  = 15 * time.Second
	casMaxResponseBody = int64(1 << 20)
	casMaxResponseHead = 1 << 20
	casMaxTicketLength = 4096
	casMaxURLLength    = 4096
	casMaxUserRunes    = 2048
	casMaxProfileRunes = 320
)

var (
	errCASResponseHeadersTooLarge = errors.New("CAS response headers exceed limit")
	errCASResponseBodyTooLarge    = errors.New("CAS response body exceeds limit")
)

// CASProvider implements the CAS 3.0 protocol port. It only performs the
// login URL construction and ticket validation; flow persistence and user
// resolution belong to the service layer.
type CASProvider struct {
	client *http.Client
}

// NewCASProvider constructs a bounded, redirect-free CAS adapter. The first
// non-nil client is used as the base transport while timeout and response
// limits are always applied by this adapter.
func NewCASProvider(clients ...*http.Client) *CASProvider {
	base := http.DefaultClient
	for _, candidate := range clients {
		if candidate != nil {
			base = candidate
			break
		}
	}
	clone := *base
	clone.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	if clone.Timeout == 0 || clone.Timeout > casRequestTimeout {
		clone.Timeout = casRequestTimeout
	}
	transport := clone.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if defaultTransport, ok := transport.(*http.Transport); ok {
		transportClone := defaultTransport.Clone()
		transportClone.MaxResponseHeaderBytes = casMaxResponseHead
		transport = transportClone
	}
	clone.Transport = &casResponseTransport{base: transport}
	return &CASProvider{client: &clone}
}

var _ service.CASProvider = (*CASProvider)(nil)

// LoginURL builds the CAS login endpoint while retaining the exact service
// URL (including its existing query string) as the service parameter value.
func (p *CASProvider) LoginURL(config service.CASConfig) (string, error) {
	server, err := validateCASURL(config.ServerURL, false)
	if err != nil {
		return "", casValidation("CAS server URL is invalid")
	}
	if _, err := validateCASURL(config.ServiceURL, true); err != nil {
		return "", casValidation("CAS service URL is invalid")
	}
	return casEndpointURL(server, "/login", config.ServiceURL, ""), nil
}

// ValidateTicket asks the CAS 3.0 /p3/serviceValidate endpoint to validate a
// ticket and maps the XML response to a domain identity profile.
func (p *CASProvider) ValidateTicket(ctx context.Context, config service.CASConfig, ticket string) (domain.ExternalIdentityProfile, error) {
	server, err := validateCASURL(config.ServerURL, false)
	if err != nil {
		return domain.ExternalIdentityProfile{}, casValidation("CAS server URL is invalid")
	}
	if _, err := validateCASURL(config.ServiceURL, true); err != nil {
		return domain.ExternalIdentityProfile{}, casValidation("CAS service URL is invalid")
	}
	if ticket == "" || strings.TrimSpace(ticket) == "" || ticket != strings.TrimSpace(ticket) || utf8.RuneCountInString(ticket) > casMaxTicketLength {
		return domain.ExternalIdentityProfile{}, casValidation("CAS ticket is invalid")
	}
	if p == nil || p.client == nil {
		return domain.ExternalIdentityProfile{}, casUnavailable("CAS validation is unavailable")
	}

	endpoint := casEndpointURL(server, "/p3/serviceValidate", config.ServiceURL, ticket)
	requestCtx, cancel := context.WithTimeout(ctx, casRequestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return domain.ExternalIdentityProfile{}, casValidation("CAS validation request is invalid")
	}
	request.Header.Set("Accept", "application/xml, text/xml")
	response, err := p.client.Do(request)
	if err != nil {
		if errors.Is(err, errCASResponseHeadersTooLarge) || errors.Is(err, errCASResponseBodyTooLarge) || isCASHeaderLimitError(err) {
			return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation response is invalid")
		}
		return domain.ExternalIdentityProfile{}, casUnavailable("CAS validation is unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation was rejected")
	}
	if response.Body == nil {
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation response is invalid")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, casMaxResponseBody+1))
	if err != nil {
		if isCASReadUnavailable(err) {
			return domain.ExternalIdentityProfile{}, casUnavailable("CAS validation is unavailable")
		}
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation response is invalid")
	}
	if int64(len(body)) > casMaxResponseBody {
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation response is invalid")
	}
	user, attrs, err := parseCASResponse(body)
	if err != nil {
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS validation response is invalid")
	}
	username := firstCASAttribute(attrs, "preferred_username", "username", "uid")
	if username == "" {
		username = user
	}
	email := firstCASAttribute(attrs, "email", "mail")
	displayName := firstCASAttribute(attrs, "displayName", "name", "cn")
	if utf8.RuneCountInString(username) > casMaxProfileRunes || utf8.RuneCountInString(email) > casMaxProfileRunes || utf8.RuneCountInString(displayName) > casMaxProfileRunes {
		return domain.ExternalIdentityProfile{}, casUnauthorized("CAS profile is invalid")
	}
	return domain.ExternalIdentityProfile{
		Provider:    "cas",
		Issuer:      config.ServerURL,
		Subject:     user,
		Username:    username,
		Email:       email,
		DisplayName: displayName,
	}, nil
}

func isCASHeaderLimitError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "response headers") && (strings.Contains(message, "exceed") || strings.Contains(message, "too large"))
}

func isCASReadUnavailable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var networkErr net.Error
	return errors.As(err, &networkErr)
}

func casValidation(message string) error   { return domain.Wrap(domain.KindValidation, message, nil) }
func casUnauthorized(message string) error { return domain.Wrap(domain.KindUnauthorized, message, nil) }
func casUnavailable(message string) error  { return domain.Wrap(domain.KindUnavailable, message, nil) }

func validateCASURL(raw string, allowQuery bool) (*url.URL, error) {
	if raw == "" || raw != strings.TrimSpace(raw) || strings.Contains(raw, "#") || len(raw) > casMaxURLLength {
		return nil, errors.New("invalid URL")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && isCASLoopbackHost(u.Hostname())) {
		return nil, errors.New("CAS URL must use HTTPS or loopback HTTP")
	}
	if !allowQuery && (u.RawQuery != "" || u.ForceQuery) {
		return nil, errors.New("CAS server URL cannot contain query")
	}
	if !allowQuery {
		normalizeCASServerPath(u)
	}
	return u, nil
}

func isCASLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func casEndpointURL(server *url.URL, endpoint, service, ticket string) string {
	result := *server
	result.Path = strings.TrimRight(result.Path, "/") + endpoint
	if result.RawPath != "" {
		result.RawPath += endpoint
		if escaped, err := url.PathUnescape(result.RawPath); err != nil || escaped != result.Path {
			result.RawPath = ""
		}
	}
	query := "service=" + url.QueryEscape(service)
	if ticket != "" {
		query += "&ticket=" + url.QueryEscape(ticket)
	}
	result.RawQuery = query
	result.ForceQuery = true
	return result.String()
}

func normalizeCASServerPath(u *url.URL) {
	originalPath := u.Path
	normalizedPath := strings.TrimRight(originalPath, "/")
	if u.RawPath != "" {
		rawPath := u.RawPath
		trailingSlashes := len(originalPath) - len(normalizedPath)
		for i := 0; i < trailingSlashes; i++ {
			switch {
			case strings.HasSuffix(rawPath, "/"):
				rawPath = rawPath[:len(rawPath)-1]
			case len(rawPath) >= 3 && strings.EqualFold(rawPath[len(rawPath)-3:], "%2f"):
				rawPath = rawPath[:len(rawPath)-3]
			default:
				rawPath = ""
			}
		}
		if rawPath == "" {
			u.RawPath = ""
		} else if escaped, err := url.PathUnescape(rawPath); err != nil || escaped != normalizedPath {
			u.RawPath = ""
		} else {
			u.RawPath = rawPath
		}
	}
	u.Path = normalizedPath
}

type casResponseTransport struct {
	base http.RoundTripper
}

func (t *casResponseTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, errors.New("CAS transport returned no response")
	}
	if responseHeaderSize(response.Header) > casMaxResponseHead {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, errCASResponseHeadersTooLarge
	}
	if response.Body != nil {
		response.Body = &casLimitedReadCloser{ReadCloser: response.Body, remaining: casMaxResponseBody}
	}
	return response, nil
}

func responseHeaderSize(header http.Header) int {
	var size int
	for key, values := range header {
		size += len(key)
		for _, value := range values {
			size += len(value)
		}
	}
	return size
}

type casLimitedReadCloser struct {
	io.ReadCloser
	remaining int64
}

func (r *casLimitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		n, err := r.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, errCASResponseBodyTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.ReadCloser.Read(p)
	r.remaining -= int64(n)
	return n, err
}

type casAttributes map[string][]string

func parseCASResponse(body []byte) (string, casAttributes, error) {
	if upper := bytes.ToUpper(body); bytes.Contains(upper, []byte("<!DOCTYPE")) || bytes.Contains(upper, []byte("<!ENTITY")) {
		return "", nil, errors.New("CAS XML contains DTD or entity")
	}
	decoder := xml.NewDecoder(bytes.NewReader(body))
	decoder.Strict = true
	var (
		rootSeen   bool
		rootClosed bool
		user       string
		attrs      casAttributes
		success    bool
		failure    bool
	)
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			if !rootSeen || !rootClosed {
				return "", nil, errors.New("CAS XML root is incomplete")
			}
			break
		}
		if err != nil {
			return "", nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if rootSeen {
				return "", nil, errors.New("CAS XML contains an extra root")
			}
			rootSeen = true
			if value.Name.Space != casXMLNamespace || value.Name.Local != "serviceResponse" {
				return "", nil, errors.New("CAS XML root namespace is invalid")
			}
			if err := parseCASRoot(decoder, value, &user, &attrs, &success, &failure); err != nil {
				return "", nil, err
			}
			rootClosed = true
		case xml.CharData:
			if (!rootSeen && strings.TrimSpace(string(value)) != "") || (rootClosed && strings.TrimSpace(string(value)) != "") {
				return "", nil, errors.New("CAS XML contains invalid trailing data")
			}
		case xml.Comment:
			if rootClosed {
				continue
			}
		case xml.ProcInst:
			if rootClosed {
				return "", nil, errors.New("CAS XML contains invalid trailing data")
			}
		case xml.Directive:
			return "", nil, errors.New("CAS XML directive is not allowed")
		case xml.EndElement:
			return "", nil, errors.New("CAS XML contains an unexpected end element")
		}
	}
	if failure || !success || strings.TrimSpace(user) == "" || utf8.RuneCountInString(strings.TrimSpace(user)) > casMaxUserRunes {
		return "", nil, errors.New("CAS XML authentication failed")
	}
	return strings.TrimSpace(user), attrs, nil
}

func parseCASRoot(decoder *xml.Decoder, start xml.StartElement, user *string, attrs *casAttributes, success, failure *bool) error {
	for {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.StartElement:
			switch {
			case value.Name.Space == casXMLNamespace && value.Name.Local == "authenticationSuccess":
				if *success || *failure {
					return errors.New("CAS XML contains duplicate authentication result")
				}
				if err := parseCASSuccess(decoder, value, user, attrs); err != nil {
					return err
				}
				*success = true
			case value.Name.Space == casXMLNamespace && value.Name.Local == "authenticationFailure":
				if *success || *failure {
					return errors.New("CAS XML contains duplicate authentication result")
				}
				if err := skipCASElement(decoder, value); err != nil {
					return err
				}
				*failure = true
			default:
				if value.Name.Space == casXMLNamespace {
					return errors.New("CAS XML contains an unknown response element")
				}
				if err := skipCASElement(decoder, value); err != nil {
					return err
				}
			}
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return errors.New("CAS XML contains unexpected text")
			}
		case xml.Comment, xml.ProcInst:
		case xml.Directive:
			return errors.New("CAS XML directive is not allowed")
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
			return errors.New("CAS XML contains an unexpected end element")
		}
	}
}

func parseCASSuccess(decoder *xml.Decoder, start xml.StartElement, user *string, attrs *casAttributes) error {
	var userSeen, attrsSeen bool
	for {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Space != casXMLNamespace {
				if err := skipCASElement(decoder, value); err != nil {
					return err
				}
				continue
			}
			switch value.Name.Local {
			case "user":
				if userSeen {
					return errors.New("CAS XML contains duplicate user")
				}
				text, err := parseCASText(decoder, value)
				if err != nil {
					return err
				}
				*user = strings.TrimSpace(text)
				userSeen = true
			case "attributes":
				if attrsSeen {
					return errors.New("CAS XML contains duplicate attributes")
				}
				parsed, err := parseCASAttributes(decoder, value)
				if err != nil {
					return err
				}
				*attrs = parsed
				attrsSeen = true
			default:
				return errors.New("CAS XML contains an unknown success element")
			}
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return errors.New("CAS XML contains unexpected success text")
			}
		case xml.Comment, xml.ProcInst:
		case xml.Directive:
			return errors.New("CAS XML directive is not allowed")
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
			return errors.New("CAS XML contains an unexpected end element")
		}
	}
}

func parseCASAttributes(decoder *xml.Decoder, start xml.StartElement) (casAttributes, error) {
	result := make(casAttributes)
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.StartElement:
			if value.Name.Space != casXMLNamespace {
				if err := skipCASElement(decoder, value); err != nil {
					return nil, err
				}
				continue
			}
			text, err := parseCASText(decoder, value)
			if err != nil {
				return nil, err
			}
			if text = strings.TrimSpace(text); text != "" {
				result[value.Name.Local] = append(result[value.Name.Local], text)
			}
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return nil, errors.New("CAS XML contains unexpected attributes text")
			}
		case xml.Comment, xml.ProcInst:
		case xml.Directive:
			return nil, errors.New("CAS XML directive is not allowed")
		case xml.EndElement:
			if value.Name == start.Name {
				return result, nil
			}
			return nil, errors.New("CAS XML contains an unexpected end element")
		}
	}
}

func parseCASText(decoder *xml.Decoder, start xml.StartElement) (string, error) {
	var text strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			return "", err
		}
		switch value := token.(type) {
		case xml.CharData:
			text.Write([]byte(value))
		case xml.StartElement:
			return "", errors.New("CAS XML element contains nested content")
		case xml.Comment, xml.ProcInst:
		case xml.Directive:
			return "", errors.New("CAS XML directive is not allowed")
		case xml.EndElement:
			if value.Name == start.Name {
				return text.String(), nil
			}
			return "", errors.New("CAS XML contains an unexpected end element")
		}
	}
}

func skipCASElement(decoder *xml.Decoder, start xml.StartElement) error {
	depth := 1
	for depth > 0 {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.Directive:
			return errors.New("CAS XML directive is not allowed")
		}
	}
	return nil
}

func firstCASAttribute(attributes casAttributes, keys ...string) string {
	for _, wanted := range keys {
		if values, ok := attributes[wanted]; ok {
			for _, value := range values {
				if value = strings.TrimSpace(value); value != "" {
					return value
				}
			}
		}
		for name, values := range attributes {
			if !strings.EqualFold(name, wanted) {
				continue
			}
			for _, value := range values {
				if value = strings.TrimSpace(value); value != "" {
					return value
				}
			}
		}
	}
	return ""
}
