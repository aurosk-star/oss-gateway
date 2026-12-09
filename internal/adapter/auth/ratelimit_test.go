package auth

import (
	"testing"
	"time"

	"oneimg/internal/service"
)

var _ service.ExternalAuthRateLimiter = (*MemoryExternalAuthRateLimiter)(nil)

func TestMemoryRateLimiterAllows120PerClientThenRejects(t *testing.T) {
	now := time.Unix(100, 0)
	limiter := NewMemoryExternalAuthRateLimiter(func() time.Time { return now })
	for i := 0; i < 120; i++ {
		if !limiter.Allow("oidc", "192.0.2.1") {
			t.Fatalf("request %d rejected", i+1)
		}
	}
	if limiter.Allow("oidc", "192.0.2.1") {
		t.Fatal("121st request allowed")
	}
}

func TestMemoryRateLimiterAllows600GlobalThenRejects(t *testing.T) {
	now := time.Unix(100, 0)
	limiter := NewMemoryExternalAuthRateLimiter(func() time.Time { return now })
	for i := 0; i < 600; i++ {
		if !limiter.Allow("p", string(rune(i+1))) {
			t.Fatalf("request %d rejected", i+1)
		}
	}
	if limiter.Allow("p", "extra") {
		t.Fatal("601st global request allowed")
	}
}

func TestMemoryRateLimiterResetsAfterWindow(t *testing.T) {
	now := time.Unix(100, 0)
	limiter := NewMemoryExternalAuthRateLimiter(func() time.Time { return now })
	for i := 0; i < 120; i++ {
		limiter.Allow("p", "ip")
	}
	if limiter.Allow("p", "ip") {
		t.Fatal("request should be rejected before expiry")
	}
	now = now.Add(time.Minute)
	if !limiter.Allow("p", "ip") {
		t.Fatal("request rejected after expiry")
	}
}

func TestMemoryRateLimiterCleansExpiredEntriesAndCapsClients(t *testing.T) {
	now := time.Unix(100, 0)
	limiter := NewMemoryExternalAuthRateLimiter(func() time.Time { return now })
	limiter.clients = make(map[externalAuthClientKey]externalAuthCounter, externalAuthMaxClients)
	for i := 0; i < externalAuthMaxClients; i++ {
		limiter.clients[externalAuthClientKey{provider: "p", clientIP: string(rune(i + 1))}] = externalAuthCounter{windowStart: now, count: 1}
	}
	limiter.globalStart = now
	if limiter.Allow("p", "overflow") {
		t.Fatal("new key allowed past client cap")
	}
	now = now.Add(time.Minute)
	if !limiter.Allow("p", "fresh") {
		t.Fatal("fresh key rejected after expiry")
	}
	if len(limiter.clients) > 2048 {
		t.Fatalf("clients = %d, exceeds cap", len(limiter.clients))
	}
}

func TestMemoryRateLimiterRejectsEmptyIdentity(t *testing.T) {
	limiter := NewMemoryExternalAuthRateLimiter()
	if limiter.Allow("", "ip") || limiter.Allow("p", "") {
		t.Fatal("empty identity allowed")
	}
}
