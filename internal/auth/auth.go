// Package auth implements the single-admin session model (ADR-015):
// bcrypt password check, then HS256 JWTs — a 12h API token and a 5 minute
// stream token (EventSource cannot send headers). Signatures are stdlib
// HMAC; the signing key derives from the password hash and node name so
// sessions survive restarts without extra storage.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Manager issues and verifies tokens.
type Manager struct {
	mu        sync.RWMutex // guards secret (hot password change swaps it)
	node      string
	secret    []byte
	TTL       time.Duration
	StreamTTL time.Duration
}

// New derives the signing key from the stored bcrypt hash plus node name.
func New(passwordHash, node string) *Manager {
	m := &Manager{
		node:      node,
		TTL:       12 * time.Hour,
		StreamTTL: 5 * time.Minute,
	}
	m.derive(passwordHash)
	return m
}

func (m *Manager) derive(passwordHash string) {
	h := sha256.Sum256([]byte(passwordHash + "|" + m.node + "|mibee-bell-jwt-v1"))
	m.secret = h[:]
}

// Reset re-derives the signing key from a new password hash (web password
// change, hot): every previously issued token stops verifying immediately —
// all sessions re-authenticate with the new password.
func (m *Manager) Reset(passwordHash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.derive(passwordHash)
}

func (m *Manager) signingKey() []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.secret
}

type claims struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
	Iat int64  `json:"iat"`
	Typ string `json:"typ,omitempty"` // "stream" for SSE tokens
}

func (m *Manager) issue(sub, typ string, ttl time.Duration, now time.Time) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	c := claims{Sub: sub, Typ: typ, Iat: now.Unix(), Exp: now.Add(ttl).Unix()}
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	body := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, m.signingKey())
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (m *Manager) parse(token string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, m.signingKey())
	mac.Write([]byte(parts[0] + "." + parts[1]))
	want := mac.Sum(nil)
	got, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(want, got) {
		return claims{}, errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, err
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil {
		return claims{}, err
	}
	if time.Now().Unix() >= c.Exp {
		return claims{}, errors.New("token expired")
	}
	return c, nil
}

// IssueToken returns a fresh API token.
func (m *Manager) IssueToken() (string, error) {
	return m.issue("admin", "", m.TTL, time.Now())
}

// IssueStreamToken returns a short-lived SSE token.
func (m *Manager) IssueStreamToken() (string, error) {
	return m.issue("admin", "stream", m.StreamTTL, time.Now())
}

// VerifyToken checks an API token.
func (m *Manager) VerifyToken(token string) error {
	c, err := m.parse(token)
	if err != nil {
		return err
	}
	if c.Typ == "stream" {
		return fmt.Errorf("stream token not valid for API calls")
	}
	return nil
}

// VerifyStreamToken checks an SSE token.
func (m *Manager) VerifyStreamToken(token string) error {
	c, err := m.parse(token)
	if err != nil {
		return err
	}
	if c.Typ != "stream" {
		return fmt.Errorf("not a stream token")
	}
	return nil
}
