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

// 元表读取出错（库已关等）时把错误原样上抛，不生成新身份——带着半个身份
// 上线比拒绝启动更糟。
func TestEnsureDeviceIDMetaReadError(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "id.db")})
	require.NoError(t, err)
	require.NoError(t, db.Migrate(context.Background()))
	require.NoError(t, db.Close())

	id, err := EnsureDeviceID(context.Background(), db, slog.Default())
	assert.Error(t, err, "库不可读时必须报错")
	assert.Empty(t, id)
}
