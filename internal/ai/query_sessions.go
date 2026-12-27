// query_sessions.go — in-memory conversation state for nl-query follow-ups
// (#68): the previous filter + question give the translator the context it
// needs to resolve anaphora ("那 warnings 呢" keeps the previous source
// window). Deliberately memory-only with a short TTL: a lost session just
// means the follow-up must be rephrased as a full question.
package ai

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// QuerySessionTTL is how long a conversation stays resolvable.
const QuerySessionTTL = 10 * time.Minute

// QuerySession is one conversation's translation context.
type QuerySession struct {
	ID       string
	Filter   QueryFilter
	Question string
	Expires  time.Time
}

// QuerySessions is the live conversation set, safe for concurrent use.
// The sweep runs opportunistically on every write — no timer goroutine.
type QuerySessions struct {
	mu  sync.Mutex
	m   map[string]QuerySession
	ttl time.Duration
	now func() time.Time
}

// NewQuerySessions builds the store with the default TTL.
func NewQuerySessions() *QuerySessions {
	return &QuerySessions{m: map[string]QuerySession{}, ttl: QuerySessionTTL, now: time.Now}
}

// NewQueryID mints a conversation id ("q-" + 12 hex chars).
func NewQueryID() string {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil { // crypto/rand, never math/rand
		return "q-fallback"
	}
	return "q-" + hex.EncodeToString(raw)
}

// Get returns a live (unexpired) session; an expired or unknown id reads as
// absent — the caller starts a fresh conversation.
func (s *QuerySessions) Get(id string) (QuerySession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[id]
	if !ok {
		return QuerySession{}, false
	}
	if s.now().After(sess.Expires) {
		delete(s.m, id)
		return QuerySession{}, false
	}
	return sess, true
}

// Put stores (or refreshes) a conversation and sweeps expired entries.
func (s *QuerySessions) Put(sess QuerySession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	sess.Expires = now.Add(s.ttl)
	s.m[sess.ID] = sess
	for id, old := range s.m {
		if now.After(old.Expires) {
			delete(s.m, id)
		}
	}
}
