package discovery

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "test.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

// The device identity is the App-side binding anchor: first boot generates,
// every later boot must return the SAME id (restart/upgrade stability is the
// whole point — a regenerating id would orphan App bindings).
func TestEnsureDeviceIDStable(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()

	id1, err := EnsureDeviceID(ctx, db, slog.Default())
	require.NoError(t, err)
	assert.NotEmpty(t, id1)
	assert.Len(t, id1, 36, "UUIDv4 shape")

	id2, err := EnsureDeviceID(ctx, db, slog.Default())
	require.NoError(t, err)
	assert.Equal(t, id1, id2, "二次调用返回同一 id")

	// A fresh instance (new DB) generates a different identity.
	db2 := openDB(t)
	id3, err := EnsureDeviceID(ctx, db2, slog.Default())
	require.NoError(t, err)
	assert.NotEqual(t, id1, id3)
}

func TestAPIPort(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
	}{
		{":9080", 9080},
		{"0.0.0.0:9090", 9090},
		{"192.168.1.4:8080", 8080},
		{"bell.local:443", 443},
	} {
		got, err := APIPort(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
	}
	for _, bad := range []string{"", "9080", "notaddr", ":0", ":-1", ":abc", ":70000"} {
		_, err := APIPort(bad)
		assert.Error(t, err, bad)
	}
}

func TestTLSEnabled(t *testing.T) {
	assert.True(t, TLSEnabled("https://bell.example.com"))
	assert.False(t, TLSEnabled("http://bell.example.com"))
	assert.False(t, TLSEnabled(""))
}
