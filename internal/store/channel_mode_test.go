package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openModeDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "mode.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	return db
}

// #111: migration 015 classifies legacy channel rows — recipient-capable
// types with a recipient become broadcast, without one template; types
// with no recipient field always broadcast.
func TestBackfillChannelModes(t *testing.T) {
	db := openModeDB(t)
	ctx := context.Background()
	ins := func(name, typ, cfg string) {
		_, err := db.ExecContext(ctx, db.Rebind(
			`INSERT INTO channels (name, type, config_json, proxy, enabled, health_status, mode, created_at, updated_at)
			 VALUES (?,?,?,?,1,'ok','',?,?)`), name, typ, cfg, "", nowMS(), nowMS())
		require.NoError(t, err)
	}
	ins("ntfy-with-topic", "ntfy", `{"topic":"ops"}`)
	ins("ntfy-empty", "ntfy", `{"server":"https://ntfy.sh"}`)
	ins("wecom-robot", "wecom_robot", `{"key":"k"}`)
	require.NoError(t, db.Migrate(ctx), "second migrate runs the mode backfill")

	rows, err := db.ListChannels(ctx)
	require.NoError(t, err)
	got := map[string]string{}
	for _, c := range rows {
		got[c.Name] = c.Mode
	}
	assert.Equal(t, ChannelModeBroadcast, got["ntfy-with-topic"])
	assert.Equal(t, ChannelModeTemplate, got["ntfy-empty"])
	assert.Equal(t, ChannelModeBroadcast, got["wecom-robot"], "no per-person field → broadcast-only type")
}
