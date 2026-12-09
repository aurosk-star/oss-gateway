package auth

import (
	"sync"
	"time"
)

const (
	externalAuthRateWindow  = time.Minute
	externalAuthClientLimit = 120
	externalAuthGlobalLimit = 600
	externalAuthMaxClients  = 2048
)

type externalAuthClientKey struct {
	provider string
	clientIP string
}

type externalAuthCounter struct {
	windowStart time.Time
	count       int
}

// MemoryExternalAuthRateLimiter limits external authentication attempts in
// fixed one-minute windows, both per provider/client and process-wide.
type MemoryExternalAuthRateLimiter struct {
	mu          sync.Mutex
	clients     map[externalAuthClientKey]externalAuthCounter
	globalStart time.Time
	globalCount int
	now         func() time.Time
}

func NewMemoryExternalAuthRateLimiter(now ...func() time.Time) *MemoryExternalAuthRateLimiter {
	limiter := &MemoryExternalAuthRateLimiter{}
	if len(now) > 0 && now[0] != nil {
		limiter.now = now[0]
	}
	return limiter
}

func (l *MemoryExternalAuthRateLimiter) Allow(provider, clientIP string) bool {
	if provider == "" || clientIP == "" {
		return false
	}
	now := time.Now
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.now != nil {
		now = l.now
	}
	current := now()
	if l.clients == nil {
		l.clients = make(map[externalAuthClientKey]externalAuthCounter)
	}
	if l.globalStart.IsZero() || current.Sub(l.globalStart) >= externalAuthRateWindow {
		l.globalStart = current
		l.globalCount = 0
		clear(l.clients)
	} else {
		for key, counter := range l.clients {
			if current.Sub(counter.windowStart) >= externalAuthRateWindow {
				delete(l.clients, key)
			}
		}
	}
	if l.globalCount >= externalAuthGlobalLimit {
		return false
	}
	key := externalAuthClientKey{provider: provider, clientIP: clientIP}
	counter, exists := l.clients[key]
	if exists && counter.count >= externalAuthClientLimit {
		return false
	}
	if !exists && len(l.clients) >= externalAuthMaxClients {
		return false
	}
	if !exists {
		counter.windowStart = current
	}
	counter.count++
	l.clients[key] = counter
	l.globalCount++
	return true
}
