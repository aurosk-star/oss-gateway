// Package identity contains protocol adapters for external identities.
package identity

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const (
	oidcRequestTimeout = 15 * time.Second
	maxResponseHeader  = 1 << 20
	maxResponseBody    = 2 << 20
)

var (
	errResponseHeadersTooLarge = errors.New("oidc response headers exceed limit")
	errResponseBodyTooLarge    = errors.New("oidc response body exceeds limit")
)

// OIDCProvider implements the service-layer OIDC protocol port. It performs
// discovery and token verification using a bounded, redirect-free HTTP client.
type OIDCProvider struct {
	client *http.Client
}

// NewOIDCProvider constructs an OIDC provider adapter. The first non-nil client
// is used as the base transport; all requests are still bounded and redirects
// are always disabled.
func NewOIDCProvider(clients ...*http.Client) *OIDCProvider {
	base := http.DefaultClient
	for _, candidate := range clients {
		if candidate != nil {
			base = candidate
			break
		}
	}
	return &OIDCProvider{client: boundedClient(base)}
}

// NewOIDCAdapter is kept as a descriptive alias for callers that use the
// adapter terminology.
func NewOIDCAdapter(clients ...*http.Client) *OIDCProvider {
	return NewOIDCProvider(clients...)
}

var _ service.OIDCProvider = (*OIDCProvider)(nil)

// AuthorizationURL discovers the provider and creates an Authorization Code
// + PKCE request. No client secret is ever included in the resulting URL.
func (p *OIDCProvider) AuthorizationURL(ctx context.Context, config service.OIDCConfig, flow service.OIDCFlow) (string, error) {
	if err := validateConfig(config, false); err != nil {
		return "", err
	}
	if err := validateFlow(flow); err != nil {
		return "", err
	}
	provider, metadata, err := p.discover(ctx, config.Issuer)
	if err != nil {
		return "", err
	}
	if err := validateDiscoveryMetadata(metadata); err != nil {
		return "", domain.Wrap(domain.KindUnavailable, "OIDC discovery metadata is invalid", nil)
	}

	oauthConfig := oauth2.Config{
		ClientID:     config.ClientID,
		ClientSecret: config.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  config.RedirectURL,
		Scopes:       strings.Fields(config.Scopes),
	}
	return oauthConfig.AuthCodeURL(
		flow.State,
		oidc.Nonce(flow.Nonce),
		oauth2.S256ChallengeOption(flow.CodeVerifier),
	), nil
}

// Exchange exchanges an authorization code and verifies the returned ID token
// before mapping its claims to a domain profile.
func (p *OIDCProvider) Exchange(ctx context.Context, config service.OIDCConfig, flow service.OIDCFlow, code string) (domain.ExternalIdentityProfile, error) {
	if err := validateConfig(config, true); err != nil {
		return domain.ExternalIdentityProfile{}, err
	}
	if err := validateFlow(flow); err != nil {
		return domain.ExternalIdentityProfile{}, err
	}
	if strings.TrimSpace(code) == "" {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindValidation, "authorization code is required", nil)
	}

	requestCtx, cancel := context.WithTimeout(ctx, oidcRequestTimeout)
	defer cancel()
	provider, metadata, err := p.discover(requestCtx, config.Issuer)
	if err != nil {
		return domain.ExternalIdentityProfile{}, err
	}
	if err := validateDiscoveryMetadata(metadata); err != nil {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnavailable, "OIDC discovery metadata is invalid", nil)
	}

	oauthConfig := oauth2.Config{
		ClientID:     config.ClientID,
		ClientSecret: config.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: metadata.AuthorizationEndpoint, TokenURL: metadata.TokenEndpoint, AuthStyle: oauth2.AuthStyleInHeader},
		RedirectURL:  config.RedirectURL,
		Scopes:       strings.Fields(config.Scopes),
	}
	token, err := oauthConfig.Exchange(oidc.ClientContext(requestCtx, p.client), code, oauth2.VerifierOption(flow.CodeVerifier))
	if err != nil {
		if isUnavailable(err) {
			return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnavailable, "OIDC token exchange is unavailable", nil)
		}
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC token exchange failed", nil)
	}
	if token == nil {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC token exchange failed", nil)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || strings.TrimSpace(rawIDToken) == "" {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC token response did not contain an ID token", nil)
	}

	verifier := provider.VerifierContext(oidc.ClientContext(requestCtx, p.client), &oidc.Config{ClientID: config.ClientID})
	idToken, err := verifier.Verify(requestCtx, rawIDToken)
	if err != nil {
		if isUnavailable(err) {
			return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnavailable, "OIDC verification is unavailable", nil)
		}
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC ID token verification failed", nil)
	}
	claims, err := validateIDToken(idToken, flow, config.ClientID, token.AccessToken)
	if err != nil {
		return domain.ExternalIdentityProfile{}, err
	}
	return profileFromClaims(config, idToken, claims)
}

type discoveryMetadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

func (p *OIDCProvider) discover(ctx context.Context, issuer string) (*oidc.Provider, discoveryMetadata, error) {
	discoveryCtx, cancel := context.WithTimeout(ctx, oidcRequestTimeout)
	defer cancel()
	provider, err := oidc.NewProvider(oidc.ClientContext(discoveryCtx, p.client), issuer)
	if err != nil {
		if isUnavailable(err) || discoveryCtx.Err() != nil {
			return nil, discoveryMetadata{}, domain.Wrap(domain.KindUnavailable, "OIDC discovery is unavailable", nil)
		}
		return nil, discoveryMetadata{}, domain.Wrap(domain.KindUnavailable, "OIDC discovery failed", nil)
	}
	var metadata discoveryMetadata
	if err := provider.Claims(&metadata); err != nil {
		return nil, discoveryMetadata{}, domain.Wrap(domain.KindUnavailable, "OIDC discovery failed", nil)
	}
	if metadata.Issuer != issuer {
		return nil, discoveryMetadata{}, domain.Wrap(domain.KindUnavailable, "OIDC discovery issuer mismatch", nil)
	}
	return provider, metadata, nil
}

func validateDiscoveryMetadata(metadata discoveryMetadata) error {
	for _, endpoint := range []string{metadata.AuthorizationEndpoint, metadata.TokenEndpoint, metadata.JWKSURI} {
		if _, err := validateURL(endpoint, true); err != nil {
			return err
		}
	}
	return nil
}

func validateConfig(config service.OIDCConfig, requireSecret bool) error {
	if _, err := validateURL(config.Issuer, true); err != nil {
		return domain.Wrap(domain.KindValidation, "OIDC issuer is invalid", nil)
	}
	if _, err := validateURL(config.RedirectURL, true); err != nil {
		return domain.Wrap(domain.KindValidation, "OIDC redirect URL is invalid", nil)
	}
	if strings.TrimSpace(config.ClientID) == "" || (requireSecret && strings.TrimSpace(config.ClientSecret) == "") {
		return domain.Wrap(domain.KindValidation, "OIDC client configuration is incomplete", nil)
	}
	scopes := strings.Fields(config.Scopes)
	if len(scopes) == 0 || !containsString(scopes, oidc.ScopeOpenID) {
		return domain.Wrap(domain.KindValidation, "OIDC scopes must include openid", nil)
	}
	return nil
}

func validateFlow(flow service.OIDCFlow) error {
	if strings.TrimSpace(flow.State) == "" || strings.TrimSpace(flow.Nonce) == "" || strings.TrimSpace(flow.CodeVerifier) == "" {
		return domain.Wrap(domain.KindValidation, "OIDC flow state is incomplete", nil)
	}
	return nil
}

func validateURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	if raw == "" || raw != strings.TrimSpace(raw) || strings.Contains(raw, "#") || len(raw) > 4096 {
		return nil, errors.New("invalid URL")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(allowLoopbackHTTP && scheme == "http" && isLoopbackHost(u.Hostname())) {
		return nil, errors.New("URL must use HTTPS or loopback HTTP")
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateIDToken(idToken *oidc.IDToken, flow service.OIDCFlow, clientID, accessToken string) (map[string]json.RawMessage, error) {
	if idToken == nil {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC ID token is invalid", nil)
	}
	subject := strings.TrimSpace(idToken.Subject)
	if subject == "" || utf8.RuneCountInString(subject) > 2048 {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC ID token subject is invalid", nil)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(flow.Nonce)) != 1 {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC nonce validation failed", nil)
	}
	if idToken.IssuedAt.IsZero() || idToken.IssuedAt.After(time.Now().Add(5*time.Minute)) {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC issued-at claim is invalid", nil)
	}
	if idToken.AccessTokenHash != "" {
		if strings.TrimSpace(accessToken) == "" || idToken.VerifyAccessToken(accessToken) != nil {
			return nil, domain.Wrap(domain.KindUnauthorized, "OIDC access-token hash validation failed", nil)
		}
	}
	var claims map[string]json.RawMessage
	if err := idToken.Claims(&claims); err != nil {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC claims are invalid", nil)
	}
	azp, present, err := stringClaim(claims, "azp")
	if err != nil || (len(idToken.Audience) > 1 && (!present || azp == "")) || (present && azp != clientID) {
		return nil, domain.Wrap(domain.KindUnauthorized, "OIDC authorized-party claim is invalid", nil)
	}
	return claims, nil
}

func profileFromClaims(config service.OIDCConfig, idToken *oidc.IDToken, claims map[string]json.RawMessage) (domain.ExternalIdentityProfile, error) {
	username, err := candidateClaim(claims, config.UsernameClaim, "preferred_username")
	if err != nil {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC username claim is invalid", nil)
	}
	email, _, err := stringClaim(claims, "email")
	if err != nil {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC email claim is invalid", nil)
	}
	displayName, _, err := stringClaim(claims, "name")
	if err != nil {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC display-name claim is invalid", nil)
	}
	if username == "" {
		username = email
	}
	if username == "" {
		username = displayName
	}
	if username == "" {
		username = strings.TrimSpace(idToken.Subject)
	}
	if utf8.RuneCountInString(username) > 320 || utf8.RuneCountInString(email) > 320 || utf8.RuneCountInString(displayName) > 320 {
		return domain.ExternalIdentityProfile{}, domain.Wrap(domain.KindUnauthorized, "OIDC profile claim is too long", nil)
	}
	return domain.ExternalIdentityProfile{
		Provider:    "oidc",
		Issuer:      config.Issuer,
		Subject:     strings.TrimSpace(idToken.Subject),
		Username:    username,
		Email:       email,
		DisplayName: displayName,
	}, nil
}

func candidateClaim(claims map[string]json.RawMessage, names ...string) (string, error) {
	var first string
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		value, present, err := stringClaim(claims, name)
		if err != nil {
			return "", err
		}
		if present && first == "" {
			first = value
		}
		if value != "" {
			return value, nil
		}
	}
	return first, nil
}

func stringClaim(claims map[string]json.RawMessage, name string) (string, bool, error) {
	if strings.TrimSpace(name) == "" {
		return "", false, nil
	}
	raw, ok := claims[name]
	if !ok {
		return "", false, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, err
	}
	return strings.TrimSpace(value), true, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func isUnavailable(err error) bool {
	if err == nil {
		return false
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	// Protocol failures include the response status/body in go-oidc's error
	// text. A provider-controlled body must not turn a protocol error such as
	// "connection refused" into an availability classification. Transport
	// failures use the same prefix without the colon ("... failed Get ...").
	// go-oidc currently formats the RemoteKeySet transport error with %v,
	// losing its error chain. Keep transport failures unavailable by matching
	// the stable network diagnostics emitted by net/http and crypto/tls.
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "oidc: get keys failed:") || strings.Contains(message, "oidc: failed to decode keys:") {
		return false
	}
	if strings.HasPrefix(message, "failed to verify id token signature") && !strings.Contains(message, "oidc: get keys failed ") {
		return false
	}
	// OAuth2 protocol/decoding errors are not transport failures, even when a
	// provider-controlled response happens to contain a network marker.
	if strings.HasPrefix(message, "oauth2:") {
		return false
	}
	for _, marker := range []string{
		"dial tcp", "connection refused", "connection reset", "network is unreachable",
		"no such host", "tls handshake", "transport unavailable", "i/o timeout",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func boundedClient(base *http.Client) *http.Client {
	clone := *base
	clone.Transport = boundedTransport(base.Transport)
	clone.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	if clone.Timeout == 0 || clone.Timeout > oidcRequestTimeout {
		clone.Timeout = oidcRequestTimeout
	}
	return &clone
}

func boundedTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &responseLimitTransport{base: base}
}

type responseLimitTransport struct{ base http.RoundTripper }

func (t *responseLimitTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	var headerSize int
	for key, values := range response.Header {
		headerSize += len(key)
		for _, value := range values {
			headerSize += len(value)
		}
	}
	if headerSize > maxResponseHeader {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, errResponseHeadersTooLarge
	}
	if response.ContentLength > maxResponseBody {
		if response.Body != nil {
			_ = response.Body.Close()
		}
		return nil, errResponseBodyTooLarge
	}
	if response.Body != nil {
		response.Body = &limitedReadCloser{ReadCloser: response.Body, remaining: maxResponseBody}
	}
	return response, nil
}

type limitedReadCloser struct {
	io.ReadCloser
	remaining int64
}

func (r *limitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining == 0 {
		var probe [1]byte
		n, err := r.ReadCloser.Read(probe[:])
		if n > 0 {
			return 0, errResponseBodyTooLarge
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
