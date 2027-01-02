package mesh

// 覆盖率补齐：Start 绑定失败的退出路径、UDP 探针通配地址、Stop 取消死亡
// 计时器、无 Bus 的 publish 空操作、DB 关闭后的静默同步错误路径。
// 注：MergeRemoteState/NotifyUpdate 是无语句的空实现（不参与覆盖率统计）；
// broadcast 的 json.Marshal 分支、SendBestEffort 失败分支、快照 3s 轮询
// 超时分支与 Start 重试成功的分支无法在单测稳定注入，见任务报告。

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/memberlist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// Start 无法绑定（非本机地址）→ 探针同步失败提前退出重试循环，返回明确错误。
func TestLiftStartCreateFailure(t *testing.T) {
	n := New(Config{BindAddr: "10.255.255.1", NodeName: "bad-bind"}) // 非本机地址，TCP/UDP 均不可绑定
	err := n.Start()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mesh create")
}

// 探针空地址回退 0.0.0.0。
func TestLiftProbeFreeUDPPortWildcard(t *testing.T) {
	p, err := probeFreeUDPPort("")
	require.NoError(t, err)
	assert.Greater(t, p, 0)
}

// Stop 取消挂起的死亡计时器：宽限期未到就离开集群时不再发布 node_down。
func TestLiftStopCancelsDeathTimers(t *testing.T) {
	rec := &recorder{}
	n := New(Config{NodeName: "me", Bus: rec, DeathDelay: time.Hour})
	ed := &eventDelegate{n: n}
	ed.NotifyLeave(&memberlist.Node{Name: "peer-1"})
	ed.NotifyLeave(&memberlist.Node{Name: "peer-2"})
	n.mu.Lock()
	require.Len(t, n.deaths, 2, "两个挂起的死亡计时器")
	n.mu.Unlock()

	n.Stop()
	n.mu.Lock()
	empty := len(n.deaths) == 0
	n.mu.Unlock()
	assert.True(t, empty, "Stop 清空计时器表")
	time.Sleep(50 * time.Millisecond)
	assert.Empty(t, rec.all(), "已取消的计时器不应发布 node_down")
}

// 无 Bus 的 publish 是安全空操作。
func TestLiftPublishNilBusNoop(t *testing.T) {
	n := New(Config{NodeName: "x"})
	n.publish("bell.node_down", "critical", "p", "body") // 不得 panic
}

// DB 关闭后（进程关闭竞态 / 磁盘故障）静默同步各路径降级为 warn+返回，不 panic。
func TestLiftSilenceSyncErrorsOnClosedDB(t *testing.T) {
	db := newDB(t)
	rec := &recorder{}
	n := startNode(t, "closed-db", db, rec, nil, time.Hour)
	require.NoError(t, db.InsertSilence(context.Background(), &store.Silence{
		Match: rule.Match{Source: "x"}, StartsAt: time.Now(), EndsAt: time.Now().Add(time.Hour), Comment: "c",
	}))
	require.NoError(t, db.Close())

	n.upsertSilence(context.Background(), store.Silence{Match: rule.Match{Source: "y"}, Comment: "new"})
	n.deleteSilencesByKey(silenceKey(store.Silence{Match: rule.Match{Source: "x"}, Comment: "c"}))
	n.sendSnapshotTo("ghost")

	// 快照走异步 goroutine：留时间让它跑完错误分支
	d := &delegate{n: n}
	d.NotifyMsg(mustJSON(t, msg{T: "silences-snapshot", Silences: []store.Silence{
		{Match: rule.Match{Source: "z"}, Comment: "snap"},
	}}))
	time.Sleep(100 * time.Millisecond)
}
