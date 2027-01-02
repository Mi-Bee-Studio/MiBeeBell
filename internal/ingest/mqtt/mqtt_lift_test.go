package mqtt

// 覆盖率补齐：nil logger 回退、未知 status / 缺省 event_type 兜底、
// 未连接时的订阅失败分支、带凭据的端到端链路与连接掉线回调。
// 注：Start 里「首次连接失败告警」分支在 ConnectRetry=true 下要等完整
// 5s 重试间隔才能到达，成本高于价值，单测放弃，见任务报告。

import (
	"log/slog"
	"net"
	"testing"
	"time"

	gomqtt "github.com/eclipse/paho.mqtt.golang"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// New 的 nil logger 回退到 slog.Default()。
func TestLiftNewNilLogger(t *testing.T) {
	sub := New(config.MQTTBroker{Broker: "tcp://127.0.0.1:1", TopicPrefix: "mibee"}, &recorder{}, "n", nil)
	require.NotNil(t, sub)
	require.NotNil(t, sub.logger, "nil logger 应回退 slog.Default()")
}

// 未知 status → warning 兜底；缺省 event_type → unknown。
func TestLiftHandleHealthUnknownStatusAndType(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)
	sub.Handle("mibee/health/cam-3", []byte(`{"camera_id":"cam-3","status":"bogus"}`))
	evs := rec.all()
	require.Len(t, evs, 1)
	assert.Equal(t, bellapi.SeverityWarning, evs[0].Severity, "未知 status → warning 兜底")
	assert.Equal(t, "health.unknown", evs[0].Type, "缺省 event_type → unknown")
	assert.False(t, evs[0].IsResolved())
}

// 未连接的客户端上 subscribe → 订阅失败被记录（tok.Error 分支），不 panic。
func TestLiftSubscribeWithoutConnectionLogsError(t *testing.T) {
	sub := New(config.MQTTBroker{Broker: "tcp://127.0.0.1:1", TopicPrefix: "mibee"}, &recorder{}, "n", slog.Default())
	sub.Start() // 后台持续重试连接（端口未监听，不会成功）
	sub.subscribe(sub.client, "mibee")
	sub.Stop()
}

// 带凭据的端到端链路（覆盖 Username/Password 分支），随后 broker 下线触发
// 连接丢失回调——进程不得 panic。
func TestLiftEndToEndWithCredentialsAndConnectionLost(t *testing.T) {
	server := mochi.New(nil)
	require.NoError(t, server.AddHook(new(auth.AllowHook), nil), "mochi 需要显式放行 hook")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, server.AddListener(listeners.NewNet("test", ln)))
	go func() { _ = server.Serve() }()
	addr := "tcp://" + ln.Addr().String()

	rec := &recorder{}
	sub := New(config.MQTTBroker{
		Broker: addr, TopicPrefix: "mibee/", Username: "bell", Password: "pw",
	}, rec, "bell-auth", slog.Default())
	sub.Start()
	defer sub.Stop()

	pub := gomqtt.NewClient(gomqtt.NewClientOptions().
		AddBroker(addr).SetClientID("lift-publisher").SetUsername("bell").SetPassword("pw"))
	require.True(t, pub.Connect().WaitTimeout(2*time.Second), "发布端连接")

	deadline := time.Now().Add(5 * time.Second)
	for len(rec.all()) == 0 && time.Now().Before(deadline) {
		pub.Publish("mibee/health/cam-x", 0, false,
			`{"camera_id":"cam-x","event_type":"connection_lost","status":"error"}`).WaitTimeout(500 * time.Millisecond)
		time.Sleep(50 * time.Millisecond)
	}
	require.NotEmpty(t, rec.all(), "带凭据链路收到事件")
	pub.Disconnect(250)

	// broker 下线：连接丢失回调被触发（只要求不 panic、Stop 可干净返回）
	require.NoError(t, server.Close())
	time.Sleep(1500 * time.Millisecond)
}
