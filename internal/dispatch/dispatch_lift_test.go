package dispatch

// 覆盖率提升批次：SetRewriter/SetClaimGate 接线、cloneOverrides、
// publishDelivery 钩子、markHealth 健康迁移、DeliverRendered 三态、
// audit 落库与容错、Reload 错误分支。

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type liftRewriter struct{ called int }

func (r *liftRewriter) Rewrite(_ context.Context, msg bellapi.RenderedMessage, _, _ string) (bellapi.RenderedMessage, bool) {
	r.called++
	return msg, false
}

func TestSetRewriterAndClaimGate(t *testing.T) {
	d := New(Config{Store: newTestDB(t), RetryBase: time.Millisecond})
	defer d.Close()

	rw := &liftRewriter{}
	d.SetRewriter(rw)
	assert.Same(t, rw, d.rewriter, "SetRewriter 应后挂重写器")

	gateCalls := 0
	claimCalls := 0
	d.SetClaimGate(func(string) bool {
		gateCalls++
		return true
	}, func(string) { claimCalls++ })
	require.NotNil(t, d.ClaimGate)
	require.NotNil(t, d.OnClaim)
	assert.True(t, d.ClaimGate("k"))
	d.OnClaim("k")
	assert.Equal(t, 1, gateCalls)
	assert.Equal(t, 1, claimCalls)
}

func TestCloneOverrides(t *testing.T) {
	assert.Nil(t, cloneOverrides(nil), "nil 保持 nil（区分缺省与空集）")

	src := map[string]string{"token": "a"}
	clone := cloneOverrides(src)
	require.NotNil(t, clone)
	clone["token"] = "b"
	assert.Equal(t, "a", src["token"], "克隆必须独立于源")
}

func TestPublishDeliveryHook(t *testing.T) {
	var kinds []string
	var lastSub any
	var lastID string
	d := New(Config{Store: newTestDB(t), RetryBase: time.Millisecond,
		OnEvent: func(kind string, payload any) {
			kinds = append(kinds, kind)
			if m, ok := payload.(map[string]any); ok {
				lastSub = m["subscription_id"]
				lastID, _ = m["notification_id"].(string)
			}
		}})
	defer d.Close()

	// 订阅投递：payload 带 subscription_id
	d.publishDelivery(job{notification: store.Notification{ID: "n-1"}, channelName: "ch", subscription: 7}, "sent")
	require.Len(t, kinds, 1)
	assert.Equal(t, "delivery", kinds[0])
	assert.Equal(t, "n-1", lastID)
	assert.Equal(t, int64(7), lastSub)

	// 直投（subscription 0）：payload 不带 subscription_id
	d.publishDelivery(job{notification: store.Notification{ID: "n-2"}, channelName: "ch"}, "failed")
	assert.Len(t, kinds, 2)
	assert.Nil(t, lastSub, "无订阅时 payload 不含 subscription_id")
}

func healthOf(d *Dispatcher, key string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.health[key]
}

func TestMarkHealthTransitions(t *testing.T) {
	db := newTestDB(t)
	seedChannel(t, db, "hc", "test_ok")
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	// 连续失败 1..4：仅内存计数
	for i := 1; i <= 4; i++ {
		d.markHealth("k1", "hc", false, false)
		assert.Equal(t, i, healthOf(d, "k1"))
	}
	// 第 5 次 → 触发 degraded（写库）
	d.markHealth("k1", "hc", false, false)
	assert.Equal(t, healthFailMax, healthOf(d, "k1"))

	// 恢复：health>0 → 清零并落库 ok
	d.markHealth("k1", "hc", false, true)
	assert.Zero(t, healthOf(d, "k1"))

	// 订阅者目的地失败 5 次：只 warn，不写共享渠道健康
	for i := 0; i < healthFailMax; i++ {
		d.markHealth("ks", "hc", true, false)
	}
	assert.Equal(t, healthFailMax, healthOf(d, "ks"))

	// 健康键的 okSend（health==0）直接返回
	d.markHealth("kc", "hc", false, true)
	assert.Zero(t, healthOf(d, "kc"))
}

func TestDeliverRenderedThreeStates(t *testing.T) {
	db := newTestDB(t)
	seedChannel(t, db, "ok1", "test_ok")
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)

	// 未知渠道 → 立即错误（enqueue 状态非空 + audit）
	err := d.DeliverRendered(context.Background(), "ghost", nil, n.ID, 0,
		bellapi.RenderedMessage{Title: "t", Body: "b"})
	require.Error(t, err)

	// 正常渠道 → 送达 nil
	msg := bellapi.RenderedMessage{Title: "digest", Body: "日报"}
	require.NoError(t, d.DeliverRendered(context.Background(), "ok1", nil, n.ID, 0, msg))

	// 已取消的 ctx → 返回 ctx.Err
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = d.DeliverRendered(ctx, "ok1", nil, n.ID, 0, msg)
	require.ErrorIs(t, err, context.Canceled)
}

func TestAuditClosedDBNoPanic(t *testing.T) {
	db := newTestDB(t)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	j := job{notification: store.Notification{ID: "n-a"}, channelName: "c"}
	d.audit(&j, 1, 200, "sent", nil)
	require.NoError(t, db.Close())
	// 关闭后 audit 走 warn 分支，不得 panic
	d.audit(&j, 1, 0, "failed", errors.New("x"))
}

func TestReloadErrorBranch(t *testing.T) {
	db := newTestDB(t)
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, db.Close())
	require.Error(t, d.Reload(context.Background()), "store 不可用时应返回错误")
	d.Close()
}
