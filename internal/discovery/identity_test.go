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

// The device identity is the client-side binding anchor: first boot generates,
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
		{"192.0.2.4:8080", 8080},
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

// mesh cluster identity (LAN discovery contract): ONLY an explicit
// mesh.cluster_id config is announced. Derivation from the member set was
// removed after joint testing proved it diverges across nodes (self is a
// node name, peers are host:port — member-set views differ); two nodes of
// one mesh advertising different ids would be worse than advertising none.
func TestMeshClusterIDExplicitOnly(t *testing.T) {
	assert.Equal(t, "prod-cluster", MeshClusterID(" prod-cluster "),
		"显式 id 去空白后生效")
	assert.Empty(t, MeshClusterID(""),
		"未配置 → 空（公告不带 mesh 键，宁缺毋错）")
	assert.Empty(t, MeshClusterID("  "))
}

// MeshDiscoveryKeys gates the pair on mesh.enabled: standalone instances
// never carry mesh keys even if leftover config values exist.
func TestMeshDiscoveryKeysGatedByEnabled(t *testing.T) {
	id, name := MeshDiscoveryKeys(false, "abc", "group")
	assert.Empty(t, id, "单机不广播 mesh 键")
	assert.Empty(t, name)
	id, name = MeshDiscoveryKeys(true, " abc ", " group ")
	assert.Equal(t, "abc", id)
	assert.Equal(t, "group", name)
	id, name = MeshDiscoveryKeys(true, "", "group")
	assert.Empty(t, id, "无显式 id → 键缺省（宁缺毋错）")
	assert.Equal(t, "group", name, "名字可独立生效（App 回退 N 节点副标题）")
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
