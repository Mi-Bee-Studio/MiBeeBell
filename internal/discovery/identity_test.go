package discovery

import (
	"context"
	"encoding/json"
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

// mesh cluster identity (scout docs/02 §8.6): members of the same mesh must
// derive the SAME cluster id regardless of peer-list ordering or which node
// computes it; explicit config always wins. Standalone instances have no
// mesh keys (omitempty — the well-known payload keeps its exact-shape test).
func TestMeshClusterIDDerivedStable(t *testing.T) {
	// Same member set, different orderings and different computing nodes.
	a := MeshClusterID("bell-a:7946", []string{"bell-b:7946", "bell-c:7946"}, "")
	b := MeshClusterID("bell-b:7946", []string{"bell-c:7946", "bell-a:7946"}, "")
	c := MeshClusterID("bell-c:7946", []string{"bell-a:7946", "bell-b:7946"}, "")
	assert.NotEmpty(t, a)
	assert.Equal(t, a, b, "同一成员集不同视角派生同 ID")
	assert.Equal(t, a, c)
	assert.Len(t, a, 16, "sha256 截断 16 hex")
	// Whitespace normalization in peer entries must not fork the id (node
	// names are case-sensitive — memberlist semantics — so case is kept).
	d := MeshClusterID("bell-a:7946", []string{" bell-b:7946 ", "bell-c:7946 "}, "")
	assert.Equal(t, a, d, "成员写法空白规范化后同 ID")

	// Different member set → different id.
	e := MeshClusterID("bell-a:7946", []string{"bell-b:7946"}, "")
	assert.NotEqual(t, a, e)

	// Explicit config wins over derivation.
	assert.Equal(t, "prod-cluster", MeshClusterID("bell-a:7946", []string{"bell-b:7946"}, "prod-cluster"))

	// Single-node mesh (enabled but no peers) still gets a stable id.
	s1 := MeshClusterID("solo:7946", nil, "")
	s2 := MeshClusterID("solo:7946", nil, "")
	assert.Equal(t, s1, s2)
	assert.NotEqual(t, s1, a)
}

func TestIdentityMeshKeysOmittedWhenStandalone(t *testing.T) {
	standalone := Identity{Service: ServiceName, Name: "n", Ver: "v", ID: "x"}
	b, err := json.Marshal(standalone)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "mesh", "单机身份载荷不得出现 mesh 键（恰四键最小披露）")

	meshed := Identity{Service: ServiceName, Name: "n", Ver: "v", ID: "x",
		Mesh: "abc123", MeshName: "家庭告警组"}
	b2, err := json.Marshal(meshed)
	require.NoError(t, err)
	assert.Contains(t, string(b2), `"mesh":"abc123"`)
	assert.Contains(t, string(b2), `"mesh_name":"家庭告警组"`)
}
