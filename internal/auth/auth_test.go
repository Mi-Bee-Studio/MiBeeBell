package auth

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoundtrip(t *testing.T) {
	m := New("hash", "bell-a")
	tok, err := m.IssueToken()
	require.NoError(t, err)
	require.NoError(t, m.VerifyToken(tok))

	st, err := m.IssueStreamToken()
	require.NoError(t, err)
	require.NoError(t, m.VerifyStreamToken(st))

	assert.Error(t, m.VerifyToken(st), "stream token rejected for API")
	assert.Error(t, m.VerifyStreamToken(tok), "API token rejected for SSE")
}

func TestTokenSignatureIsKeyed(t *testing.T) {
	a := New("hash1", "bell-a")
	b := New("hash2", "bell-a")
	tok, _ := a.IssueToken()
	require.Error(t, b.VerifyToken(tok), "different key rejects")
}

func TestTamperedToken(t *testing.T) {
	m := New("h", "n")
	tok, _ := m.IssueToken()
	require.Error(t, m.VerifyToken(tok+"x"))
	require.Error(t, m.VerifyToken("not.a.token"))
	require.Error(t, m.VerifyToken(""))
}

func TestExpiry(t *testing.T) {
	m := New("h", "n")
	tok, err := m.issue("admin", "", -time.Minute, time.Now())
	require.NoError(t, err)
	require.ErrorContains(t, m.VerifyToken(tok), "expired")
}
