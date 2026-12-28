package api

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// loginLimiter throttles password guessing on POST /auth/login: N failed
// attempts from one client lock that client out for the window — during
// the lockout even the correct password is rejected. In-memory by design:
// one process, one limiter.
type loginLimiter struct {
	mu          sync.Mutex
	fails       map[string]int
	lockedUntil map[string]time.Time
	maxFails    int
	window      time.Duration
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		fails:       map[string]int{},
		lockedUntil: map[string]time.Time{},
		maxFails:    5,
		window:      15 * time.Minute,
	}
}

// clientKey groups attempts by the TCP peer only. X-Forwarded-For is
// client-controlled on a direct listener and must never weaken lockout; the
// fnOS Unix-socket gateway appears as empty/"@" RemoteAddr ("local" bucket).
func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		if r.RemoteAddr == "" || r.RemoteAddr == "@" {
			return "local"
		}
		return r.RemoteAddr
	}
	if host == "" || host == "@" {
		return "local"
	}
	return host
}

// locked reports whether the client is locked out.
func (l *loginLimiter) locked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	until, ok := l.lockedUntil[key]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(l.lockedUntil, key)
		delete(l.fails, key)
		return false
	}
	return true
}

// recordFailure counts a bad attempt and locks at the threshold.
func (l *loginLimiter) recordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[key]++
	if l.fails[key] >= l.maxFails {
		l.lockedUntil[key] = time.Now().Add(l.window)
		l.fails[key] = 0
	}
}

// recordSuccess clears the counter for a client that made it in.
func (l *loginLimiter) recordSuccess(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, key)
}
