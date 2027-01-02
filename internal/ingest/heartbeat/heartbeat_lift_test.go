package heartbeat

// 覆盖率补齐：空 token 路径、注册表有但库无凭据行的 500 分支、限流桶封顶。
// 注：TouchHeartbeat / SetHeartbeatState 的错误分支（两个 DB 调用之间无法
// 单测注入故障，同一具体 *store.DB）无法在单测覆盖，见任务报告。

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 空 token（路径前缀后没有凭据）→ 404。
func TestLiftBeatEmptyTokenPath(t *testing.T) {
	h, _, _ := setup(t)
	assert.Equal(t, http.StatusNotFound, post(h, "/api/ingest/heartbeat/").Code)
	assert.Equal(t, http.StatusNotFound, post(h, "/api/ingest/heartbeat//").Code)
}

// 注册表有、库无凭据行（热删竞态）→ 500，绝不 panic。
func TestLiftBeatTokenRowMissing500(t *testing.T) {
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "hb.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(t.Context()))
	reg := webhook.NewRegistry()
	reg.Add("tok-ghost-000001", "ghost-source") // 注册表有、库没有
	h := New(reg, db, &memBus{}, "node-1")

	rr := post(h, "/api/ingest/heartbeat/tok-ghost-000001")
	assert.Equal(t, http.StatusInternalServerError, rr.Code)
	assert.Contains(t, rr.Body.String(), "db")
}

// 限流桶：长时间静默后累积被封顶在 burst（tokens 不会无界增长）。
func TestLiftAllowLimiterCap(t *testing.T) {
	h, _, _ := setup(t)
	t0 := time.Unix(1_800_000_000, 0)
	now := t0
	h.now = func() time.Time { return now }

	require.True(t, h.allow("tok-beat-000001"), "首拍消耗突发额度")
	now = t0.Add(10 * time.Second) // 29 + 5 = 34 → 封顶 30
	require.True(t, h.allow("tok-beat-000001"), "累积后仍有额度")

	// 直接查看桶内余额被封顶（burst=30，且刚才消耗过一次）
	h.mu.Lock()
	b := h.limiter["tok-beat-000001"]
	h.mu.Unlock()
	require.NotNil(t, b)
	assert.LessOrEqual(t, b.tokens, float64(beatBurst), "桶余额不应超过突发上限")
}
