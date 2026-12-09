package identity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

var _ service.CASProvider = (*CASProvider)(nil)

func TestCASProviderLoginAndValidatePreserveExactServiceAndMapProfile(t *testing.T) {
	serviceURL := "https://app.example.test/api/auth/cas/callback?state=exact-state&next=a%2Fb"
	ticket := "ST-ticket-123"
	var gotService, gotTicket string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cas/p3/serviceValidate" {
			t.Errorf("path = %q, want /cas/p3/serviceValidate", r.URL.Path)
		}
		gotService, gotTicket = r.URL.Query().Get("service"), r.URL.Query().Get("ticket")
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user> alice </cas:user><cas:attributes><cas:uid>uid-1</cas:uid><cas:email>alice@example.test</cas:email><cas:displayName>Alice Example</cas:displayName></cas:attributes></cas:authenticationSuccess></cas:serviceResponse>`)
	}))
	defer server.Close()
	config := service.CASConfig{ServerURL: server.URL + "/cas/", ServiceURL: serviceURL}
	provider := NewCASProvider()
	loginURL, err := provider.LoginURL(config)
	if err != nil {
		t.Fatalf("LoginURL() error = %v", err)
	}
	parsedLogin, err := url.Parse(loginURL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	if parsedLogin.Path != "/cas/login" || parsedLogin.Query().Get("service") != serviceURL {
		t.Fatalf("login URL = %q, path/query do not preserve service", loginURL)
	}
	profile, err := provider.ValidateTicket(context.Background(), config, ticket)
	if err != nil {
		t.Fatalf("ValidateTicket() error = %v", err)
	}
	if gotService != serviceURL || gotTicket != ticket {
		t.Fatalf("request query service/ticket = %q/%q", gotService, gotTicket)
	}
	want := domain.ExternalIdentityProfile{
		Provider: "cas", Issuer: config.ServerURL, Subject: "alice", Username: "uid-1",
		Email: "alice@example.test", DisplayName: "Alice Example",
	}
	if profile != want {
		t.Fatalf("profile = %+v, want %+v", profile, want)
	}
}

func TestCASProviderParsesNamespacesAttributesAndFailure(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    domain.ExternalIdentityProfile
		wantErr domain.Kind
	}{
		{
			name: "official namespace and duplicate attributes",
			body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>bob</cas:user><cas:attributes><cas:memberOf>staff</cas:memberOf><cas:memberOf>developers</cas:memberOf><cas:username>bob-login</cas:username><cas:email>bob@example.test</cas:email></cas:attributes></cas:authenticationSuccess></cas:serviceResponse>`,
			want: domain.ExternalIdentityProfile{Provider: "cas", Issuer: "https://cas.example.test/cas", Subject: "bob", Username: "bob-login", Email: "bob@example.test"},
		},
		{
			name: "default namespace",
			body: `<serviceResponse xmlns="http://www.yale.edu/tp/cas"><authenticationSuccess><user>alice</user></authenticationSuccess></serviceResponse>`,
			want: domain.ExternalIdentityProfile{Provider: "cas", Issuer: "https://cas.example.test/cas", Subject: "alice", Username: "alice"},
		},
		{
			name: "foreign attributes ignored",
			body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas" xmlns:evil="https://attacker.invalid/cas"><cas:authenticationSuccess><cas:user>bob</cas:user><cas:attributes><evil:uid>mallory</evil:uid><cas:email>bob@example.test</cas:email></cas:attributes></cas:authenticationSuccess></cas:serviceResponse>`,
			want: domain.ExternalIdentityProfile{Provider: "cas", Issuer: "https://cas.example.test/cas", Subject: "bob", Username: "bob", Email: "bob@example.test"},
		},
		{
			name:    "authentication failure",
			body:    `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationFailure code="INVALID_TICKET">rejected</cas:authenticationFailure></cas:serviceResponse>`,
			wantErr: domain.KindUnauthorized,
		},
		{
			name:    "wrong root namespace",
			body:    `<cas:serviceResponse xmlns:cas="https://attacker.invalid/cas"><cas:authenticationSuccess><cas:user>mallory</cas:user></cas:authenticationSuccess></cas:serviceResponse>`,
			wantErr: domain.KindUnauthorized,
		},
		{
			name:    "wrong success namespace",
			body:    `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas" xmlns:evil="https://attacker.invalid/cas"><evil:authenticationSuccess><evil:user>mallory</evil:user></evil:authenticationSuccess></cas:serviceResponse>`,
			wantErr: domain.KindUnauthorized,
		},
		{
			name:    "wrong user namespace",
			body:    `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas" xmlns:evil="https://attacker.invalid/cas"><cas:authenticationSuccess><evil:user>mallory</evil:user></cas:authenticationSuccess></cas:serviceResponse>`,
			wantErr: domain.KindUnauthorized,
		},
		{
			name:    "empty user",
			body:    `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>   </cas:user></cas:authenticationSuccess></cas:serviceResponse>`,
			wantErr: domain.KindUnauthorized,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := casBodyProvider(t, tc.body)
			defer provider.server.Close()
			config := service.CASConfig{ServerURL: provider.server.URL + "/cas", ServiceURL: "https://app.example.test/callback"}
			got, err := provider.client.ValidateTicket(context.Background(), config, "ST-test")
			if tc.wantErr != "" {
				if err == nil || !domain.IsKind(err, tc.wantErr) {
					t.Fatalf("ValidateTicket() error = %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateTicket() error = %v", err)
			}
			want := tc.want
			want.Issuer = config.ServerURL
			if got != want {
				t.Fatalf("profile = %+v, want %+v", got, want)
			}
		})
	}
}

func TestCASProviderRejectsUnsafeXML(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "doctype", body: `<!DOCTYPE serviceResponse [<!ENTITY username "mallory">]><cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>&username;</cas:user></cas:authenticationSuccess></cas:serviceResponse>`},
		{name: "doctype case insensitive", body: `<!doctype serviceResponse><cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>alice</cas:user></cas:authenticationSuccess></cas:serviceResponse>`},
		{name: "entity case insensitive", body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>alice</cas:user></cas:authenticationSuccess></cas:serviceResponse><!ENTITY x>`},
		{name: "second root", body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>alice</cas:user></cas:authenticationSuccess></cas:serviceResponse><cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"/>`},
		{name: "non whitespace tail", body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>alice</cas:user></cas:authenticationSuccess></cas:serviceResponse>tail`},
		{name: "missing success", body: `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"/>`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := casBodyProvider(t, tc.body)
			defer provider.server.Close()
			_, err := provider.client.ValidateTicket(context.Background(), service.CASConfig{ServerURL: provider.server.URL, ServiceURL: "https://app.example.test/callback"}, "ST-test")
			if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
				t.Fatalf("ValidateTicket() error = %v, want unauthorized", err)
			}
		})
	}
}

func TestCASProviderRejectsOversizedBodyNon2xxAndRedirect(t *testing.T) {
	oversized := casBodyProvider(t, strings.Repeat("x", 1<<20+1))
	defer oversized.server.Close()
	_, err := oversized.client.ValidateTicket(context.Background(), service.CASConfig{ServerURL: oversized.server.URL, ServiceURL: "https://app.example.test/callback"}, "ST-secret-ticket")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("oversized body error = %v, want unauthorized", err)
	}

	for _, status := range []int{http.StatusBadGateway, http.StatusFound} {
		t.Run(fmt.Sprintf("status-%d", status), func(t *testing.T) {
			var targetCalls atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetCalls.Add(1) }))
			defer target.Close()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == http.StatusFound {
					http.Redirect(w, r, target.URL+"?ticket=ST-secret-ticket", status)
					return
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			_, err := NewCASProvider().ValidateTicket(context.Background(), service.CASConfig{ServerURL: server.URL, ServiceURL: "https://app.example.test/callback"}, "ST-secret-ticket")
			if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
				t.Fatalf("error = %v, want unauthorized", err)
			}
			if targetCalls.Load() != 0 {
				t.Fatalf("redirect target called %d times", targetCalls.Load())
			}
		})
	}
}

func TestCASProviderValidatesURLsAndTicketWithoutLeakingSecrets(t *testing.T) {
	provider := NewCASProvider()
	base := service.CASConfig{ServerURL: "https://cas.example.test/cas", ServiceURL: "https://app.example.test/callback?state=state"}
	for _, tc := range []struct {
		name    string
		server  string
		service string
	}{
		{name: "server http remote", server: "http://cas.example.test"},
		{name: "server userinfo", server: "https://user:pass@cas.example.test"},
		{name: "server query", server: "https://cas.example.test?x=1"},
		{name: "server fragment", server: "https://cas.example.test#x"},
		{name: "server whitespace", server: " https://cas.example.test"},
		{name: "server scheme", server: "ftp://cas.example.test"},
		{name: "service http remote", service: "http://app.example.test/callback"},
		{name: "service userinfo", service: "https://user@app.example.test/callback"},
		{name: "service fragment", service: "https://app.example.test/callback#x"},
		{name: "service whitespace", service: "https://app.example.test/callback "},
		{name: "service scheme", service: "ftp://app.example.test/callback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			if tc.server != "" {
				config.ServerURL = tc.server
			}
			if tc.service != "" {
				config.ServiceURL = tc.service
			}
			_, err := provider.LoginURL(config)
			if err == nil || !domain.IsKind(err, domain.KindValidation) {
				t.Fatalf("LoginURL() error = %v, want validation", err)
			}
		})
	}

	for _, ticket := range []string{"", "   ", strings.Repeat("t", casMaxTicketLength+1)} {
		_, err := provider.ValidateTicket(context.Background(), base, ticket)
		if err == nil || !domain.IsKind(err, domain.KindValidation) {
			t.Fatalf("ticket length %d error = %v, want validation", len(ticket), err)
		}
		if ticket != "" && strings.Contains(err.Error(), ticket) {
			t.Fatalf("ticket leaked in error: %v", err)
		}
	}
}

func TestCASProviderClassifiesTransportAndPreservesUnicodeLimits(t *testing.T) {
	transportErr := errors.New("dial tcp 192.0.2.1:443: connection refused")
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) { return nil, transportErr })}
	_, err := NewCASProvider(client).ValidateTicket(context.Background(), service.CASConfig{ServerURL: "https://cas.example.test", ServiceURL: "https://app.example.test/callback"}, "ST-ticket")
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("transport error = %v, want unavailable", err)
	}
	if strings.Contains(err.Error(), transportErr.Error()) {
		t.Fatalf("transport details leaked: %v", err)
	}

	longUser := strings.Repeat("界", 2049)
	provider := casBodyProvider(t, fmt.Sprintf(`<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>%s</cas:user></cas:authenticationSuccess></cas:serviceResponse>`, longUser))
	defer provider.server.Close()
	_, err = provider.client.ValidateTicket(context.Background(), service.CASConfig{ServerURL: provider.server.URL, ServiceURL: "https://app.example.test/callback"}, "ST-ticket")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("long user error = %v, want unauthorized", err)
	}
	if utf8.RuneCountInString(longUser) <= 2048 {
		t.Fatal("test user is not over rune limit")
	}
}

func TestCASProviderClassifiesResponseReadNetworkErrorsAsUnavailable(t *testing.T) {
	readErr := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: &casErrorReadCloser{err: readErr}}, nil
	})}
	_, err := NewCASProvider(client).ValidateTicket(context.Background(), service.CASConfig{ServerURL: "https://cas.example.test", ServiceURL: "https://app.example.test/callback"}, "ST-ticket")
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("response read error = %v, want unavailable", err)
	}
	if strings.Contains(err.Error(), readErr.Error()) {
		t.Fatalf("response read details leaked: %v", err)
	}
}

type casBodyServer struct {
	server *httptest.Server
	client *CASProvider
}

func casBodyProvider(t *testing.T, body string) casBodyServer {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }))
	return casBodyServer{server: server, client: NewCASProvider()}
}

type casErrorReadCloser struct {
	err  error
	done bool
}

func (r *casErrorReadCloser) Read([]byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	return 0, r.err
}

func (r *casErrorReadCloser) Close() error { return nil }
