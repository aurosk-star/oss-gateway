package media

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalidURL = errors.New("URL must reference a public HTTP or HTTPS endpoint")
	ErrFetchBusy  = errors.New("image download limit reached")
	fetchSlots    = make(chan struct{}, 6)
	fetchClient   = &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: checkRedirect,
		Transport: &http.Transport{
			DialContext:            dialPublic,
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  20 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			DisableKeepAlives:      true,
			ForceAttemptHTTP2:      true,
		},
	}
	publicHTTPSClient = &http.Client{
		Timeout:       30 * time.Second,
		Transport:     fetchClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	publicIPv6          = netip.MustParsePrefix("2000::/3")
	specialUseAddresses = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("168.63.129.16/32"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

type ImageFetcher func(context.Context, string, int64) ([]byte, string, error)

// NewImageFetcher optionally uses DNS over TLS for image imports on networks
// whose system resolver returns synthetic addresses for public hostnames.
func NewImageFetcher(dnsTLSAddress string) (ImageFetcher, error) {
	resolver, err := NewOutboundResolver(dnsTLSAddress)
	if err != nil {
		return nil, fmt.Errorf("IMAGE_IMPORT_DNS_TLS: %w", err)
	}
	if resolver == net.DefaultResolver {
		return Fetch, nil
	}
	transport := fetchClient.Transport.(*http.Transport).Clone()
	transport.DialContext = resolvedDialer(resolver)
	client := &http.Client{
		Timeout:       fetchClient.Timeout,
		CheckRedirect: checkRedirect,
		Transport:     transport,
	}
	return func(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
		return fetchWithClient(ctx, client, rawURL, maxBytes)
	}, nil
}

// NewOutboundResolver selects system DNS or a TLS-authenticated DNS server.
func NewOutboundResolver(dnsTLSAddress string) (*net.Resolver, error) {
	if dnsTLSAddress == "" {
		return net.DefaultResolver, nil
	}
	host, port, err := net.SplitHostPort(dnsTLSAddress)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || portNumber == 0 {
		return nil, errors.New("must be a host and numeric port")
	}
	dnsDialer := &tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}}
	return &net.Resolver{
		PreferGo:     true,
		StrictErrors: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dnsDialer.DialContext(ctx, "tcp", dnsTLSAddress)
		},
	}, nil
}

func resolvedDialer(resolver *net.Resolver) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, endpoint string) (net.Conn, error) {
		return dialResolved(ctx, network, endpoint, func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			// Query the requested hostname without any system search suffixes.
			if _, err := netip.ParseAddr(host); err != nil && !strings.HasSuffix(host, ".") {
				host += "."
			}
			return resolver.LookupNetIP(ctx, network, host)
		})
	}
}

// GetPublicHTTPS opens a streaming response from a public HTTPS endpoint.
// The caller owns the response body and handles any redirect.
func GetPublicHTTPS(ctx context.Context, target *url.URL) (*http.Response, error) {
	return getPublicHTTPS(ctx, publicHTTPSClient, target)
}

// PublicHTTPSGetter uses the provided resolver for public-only HTTPS requests.
func PublicHTTPSGetter(resolver *net.Resolver) func(context.Context, *url.URL) (*http.Response, error) {
	if resolver == net.DefaultResolver {
		return GetPublicHTTPS
	}
	transport := fetchClient.Transport.(*http.Transport).Clone()
	transport.DialContext = resolvedDialer(resolver)
	client := &http.Client{
		Timeout:       publicHTTPSClient.Timeout,
		Transport:     transport,
		CheckRedirect: publicHTTPSClient.CheckRedirect,
	}
	return func(ctx context.Context, target *url.URL) (*http.Response, error) {
		return getPublicHTTPS(ctx, client, target)
	}
}

func getPublicHTTPS(ctx context.Context, client *http.Client, target *url.URL) (*http.Response, error) {
	if target == nil || target.Scheme != "https" {
		return nil, ErrInvalidURL
	}
	if err := validateFetchURL(target); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, ErrInvalidURL
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrInvalidURL) {
			return nil, ErrInvalidURL
		}
		return nil, errors.New("public HTTPS request failed")
	}
	return resp, nil
}

// Fetch downloads one response without trusting the remote content type.
func Fetch(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	return fetchWithClient(ctx, fetchClient, rawURL, maxBytes)
}

func fetchWithClient(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, string, error) {
	select {
	case fetchSlots <- struct{}{}:
		defer func() { <-fetchSlots }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	default:
		return nil, "", ErrFetchBusy
	}
	return fetchImage(ctx, client, rawURL, UploadByteLimit(maxBytes))
}

func fetchImage(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(rawURL), nil)
	if err != nil {
		return nil, "", ErrInvalidURL
	}
	if err := validateFetchURL(req.URL); err != nil {
		return nil, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, "", fmt.Errorf("download returned status %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, "", ErrFileTooLarge
	}
	content, err := readLimited(resp.Body, limit)
	if err != nil {
		return nil, "", err
	}
	name := path.Base(strings.ReplaceAll(req.URL.Path, "\\", "/"))
	if name == "." || name == ".." || name == "/" {
		name = "image"
	}
	return content, name, nil
}

func checkRedirect(req *http.Request, previous []*http.Request) error {
	if len(previous) > 5 {
		return fmt.Errorf("%w: too many redirects", ErrInvalidURL)
	}
	req.Header.Del("Referer")
	return validateFetchURL(req.URL)
}

func validateFetchURL(target *url.URL) error {
	if target.Scheme != "http" && target.Scheme != "https" || target.User != nil || target.Opaque != "" {
		return ErrInvalidURL
	}
	hostname := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	if hostname == "" || !strings.ContainsAny(hostname, ".:") || strings.HasSuffix(hostname, ".localhost") ||
		strings.HasSuffix(hostname, ".local") || strings.HasSuffix(hostname, ".internal") {
		return ErrInvalidURL
	}
	if address, err := netip.ParseAddr(hostname); err == nil && !publicAddress(address) {
		return ErrInvalidURL
	}
	return nil
}

func publicAddress(address netip.Addr) bool {
	return IsPublicAddress(address)
}

// IsPublicAddress reports whether a destination is eligible for public egress.
func IsPublicAddress(address netip.Addr) bool {
	address = address.Unmap()
	if address.Zone() != "" || !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	if address.Is6() && !publicIPv6.Contains(address) {
		return false
	}
	for _, prefix := range specialUseAddresses {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func dialPublic(ctx context.Context, network, endpoint string) (net.Conn, error) {
	return dialResolved(ctx, network, endpoint, net.DefaultResolver.LookupNetIP)
}

func dialResolved(ctx context.Context, network, endpoint string, resolve func(context.Context, string, string) ([]netip.Addr, error)) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return nil, ErrInvalidURL
	}
	// Resolve once and dial only literal addresses from this validated result.
	// HTTP Host and HTTPS certificate checking still use the original host.
	addresses, err := resolve(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	return dialAddresses(ctx, network, port, addresses, (&net.Dialer{Timeout: 5 * time.Second}).DialContext)
}

func dialAddresses(ctx context.Context, network, port string, addresses []netip.Addr, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	if len(addresses) == 0 {
		return nil, ErrInvalidURL
	}
	for _, address := range addresses {
		if !publicAddress(address) {
			return nil, ErrInvalidURL
		}
	}
	var dialErr error
	for _, address := range addresses {
		connection, err := dial(ctx, network, net.JoinHostPort(address.Unmap().String(), port))
		if err == nil {
			return connection, nil
		}
		dialErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, dialErr
}
