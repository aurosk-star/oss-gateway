package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"oneimg/internal/adapter/media"
)

var errStorageEndpointBlocked = errors.New("storage endpoint is not permitted")

type OutboundPolicy struct {
	private   map[string]netip.Addr
	lookup    func(context.Context, string, string) ([]netip.Addr, error)
	client    *http.Client
	publicGet func(context.Context, *url.URL) (*http.Response, error)
}

var publicStoragePolicy, _ = NewOutboundPolicy("", "")

// NewOutboundPolicy allows public endpoints and exact operator-configured
// private endpoints. DNS names in the private list require a pinned IP.
func NewOutboundPolicy(raw, dnsTLSAddress string) (*OutboundPolicy, error) {
	resolver, err := media.NewOutboundResolver(dnsTLSAddress)
	if err != nil {
		return nil, err
	}
	policy := &OutboundPolicy{
		private:   make(map[string]netip.Addr),
		lookup:    resolver.LookupNetIP,
		publicGet: media.PublicHTTPSGetter(resolver),
	}
	if raw = strings.TrimSpace(raw); raw != "" {
		for _, entry := range strings.Split(raw, ",") {
			endpoint, pin, pinned := strings.Cut(strings.TrimSpace(entry), "=")
			host, port, err := net.SplitHostPort(strings.TrimSpace(endpoint))
			if err != nil || !validOutboundHost(host) {
				return nil, errors.New("STORAGE_PRIVATE_ENDPOINTS must list exact host:port entries")
			}
			number, err := strconv.ParseUint(port, 10, 16)
			if err != nil || number == 0 {
				return nil, errors.New("STORAGE_PRIVATE_ENDPOINTS requires an explicit numeric port")
			}
			if !pinned {
				pin = host
			}
			ip, err := netip.ParseAddr(strings.TrimSpace(pin))
			if err != nil || ip.Zone() != "" || (!ip.Unmap().IsPrivate() && !ip.Unmap().IsLoopback()) {
				return nil, errors.New("STORAGE_PRIVATE_ENDPOINTS requires a private or loopback IP for each entry")
			}
			key := outboundKey(host, strconv.FormatUint(number, 10))
			if previous, ok := policy.private[key]; ok && previous != ip.Unmap() {
				return nil, errors.New("STORAGE_PRIVATE_ENDPOINTS contains conflicting addresses")
			}
			policy.private[key] = ip.Unmap()
		}
	}
	policy.client = storageHTTPClient()
	transport := policy.client.Transport.(*http.Transport)
	transport.Proxy = nil
	transport.DialContext = policy.dialContext
	transport.ForceAttemptHTTP2 = true
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 8
	transport.IdleConnTimeout = 90 * time.Second
	return policy, nil
}

func validOutboundHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if host == "" {
		return false
	}
	for _, chr := range strings.ToLower(host) {
		if !(chr >= 'a' && chr <= 'z' || chr >= '0' && chr <= '9' || chr == '-' || chr == '.') {
			return false
		}
	}
	return true
}

func outboundKey(host, port string) string {
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.Unmap().String()
	}
	return net.JoinHostPort(strings.ToLower(strings.TrimSuffix(host, ".")), port)
}

func (p *OutboundPolicy) addresses(ctx context.Context, host, port string) ([]netip.Addr, error) {
	if ip, ok := p.private[outboundKey(host, port)]; ok {
		return []netip.Addr{ip}, nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !media.IsPublicAddress(ip) {
			return nil, errStorageEndpointBlocked
		}
		return []netip.Addr{ip.Unmap()}, nil
	}
	if !strings.Contains(host, ".") {
		return nil, errStorageEndpointBlocked
	}
	host = strings.TrimSuffix(host, ".") + "."
	addresses, err := p.lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, errStorageEndpointBlocked
	}
	for _, ip := range addresses {
		if !media.IsPublicAddress(ip) {
			return nil, errStorageEndpointBlocked
		}
	}
	return addresses, nil
}

func (p *OutboundPolicy) dialContext(ctx context.Context, network, endpoint string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return nil, errStorageEndpointBlocked
	}
	addresses, err := p.addresses(ctx, host, port)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	var dialErr error
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		dialErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("connect to storage endpoint: %w", dialErr)
}
