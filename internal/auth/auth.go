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
	"time"
)

// Manager issues and verifies tokens.
type Manager struct {
	secret    []byte
	TTL       time.Duration
	StreamTTL time.Duration
}

// New derives the signing key from the stored bcrypt hash plus node name.
func New(passwordHash, node string) *Manager {
	h := sha256.Sum256([]byte(passwordHash + "|" + node + "|mibee-bell-jwt-v1"))
	return &Manager{
		secret:    h[:],
		TTL:       12 * time.Hour,
		StreamTTL: 5 * time.Minute,
	}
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
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (m *Manager) parse(token string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, m.secret)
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
