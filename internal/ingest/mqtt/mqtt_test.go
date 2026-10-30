package mqtt

import (
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	gomqtt "github.com/eclipse/paho.mqtt.golang"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type recorder struct {
	mu     sync.Mutex
	events []*bellapi.Event
}

func (r *recorder) Publish(ev *bellapi.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recorder) all() []*bellapi.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*bellapi.Event(nil), r.events...)
}

func newSub(rec *recorder) *Subscriber {
	return New(config.MQTTBroker{Broker: "tcp://127.0.0.1:1883", TopicPrefix: "mibee"}, rec, "bell-a", slog.Default())
}

func TestHandleHealthPayload(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)

	sub.Handle("mibee/health/cam-1", []byte(`{
		"camera_id":"cam-1","event_type":"connection_lost","status":"error",
		"message":"RTSP 失联 10 分钟","metadata":"retry=3"}`))

	evs := rec.all()
	require.Len(t, evs, 1)
	ev := evs[0]
	assert.Equal(t, "mibee-nvr", ev.Source)
	assert.Equal(t, "cam-1", ev.SourceRef)
	assert.Equal(t, "health.connection_lost", ev.Type)
	assert.Equal(t, bellapi.SeverityError, ev.Severity)
	assert.Equal(t, "cam-1 connection_lost", ev.Title)
	assert.Equal(t, "RTSP 失联 10 分钟", ev.Body)
	assert.Equal(t, "retry=3", ev.Tags["metadata"])
	assert.Equal(t, "mibee-nvr/health.connection_lost/cam-1", ev.DedupKey)
	assert.False(t, ev.IsResolved())
}

func TestHandleHealthPositiveEventResolves(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)

	sub.Handle("mibee/health/cam-1", []byte(
		`{"camera_id":"cam-1","event_type":"connection_restored","status":"healthy","message":"back"}`))

	evs := rec.all()
	require.Len(t, evs, 1)
	assert.True(t, evs[0].IsResolved(), "connection_restored is a resolve event")
	assert.Equal(t, bellapi.SeverityInfo, evs[0].Severity)
}

func TestHandleHealthCameraIDFallsBackToTopic(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)
	sub.Handle("mibee/health/cam-77", []byte(`{"event_type":"freeze_detected","status":"warning","message":"frozen"}`))
	evs := rec.all()
	require.Len(t, evs, 1)
	assert.Equal(t, "cam-77", evs[0].SourceRef)
	assert.Equal(t, bellapi.SeverityWarning, evs[0].Severity)
}

func TestHandleHealthBadJSONIgnored(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)
	sub.Handle("mibee/health/cam-1", []byte(`not-json`))
	assert.Empty(t, rec.all())
	assert.EqualValues(t, 1, sub.Ignored())
}

func TestHandleEventWhitelist(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)

	sub.Handle("mibee/event/camera.added", []byte(`{"camera_id":"cam-new","name":"门口"}`))
	sub.Handle("mibee/event/storage.health.changed", []byte(`{"path":"/mnt/data","state":"degraded"}`))
	// 高频 AI 侦测事件不在白名单内（ADR-025：走 NVR 侧 webhook 直投）
	sub.Handle("mibee/event/motion.person", []byte(`{"camera_id":"cam-1"}`))
	evs := rec.all()
	require.Len(t, evs, 2)
	assert.Equal(t, "camera.added", evs[0].Type)
	assert.Equal(t, bellapi.SeverityInfo, evs[0].Severity)
	assert.Equal(t, "cam-new", evs[0].SourceRef)
	assert.Equal(t, "storage.health.changed", evs[1].Type)
	assert.Equal(t, bellapi.SeverityWarning, evs[1].Severity)
	assert.EqualValues(t, 1, sub.Ignored(), "motion.person ignored")
}

func TestHandleUnrelatedTopicIgnored(t *testing.T) {
	rec := &recorder{}
	sub := newSub(rec)
	sub.Handle("mibee/other/thing", []byte(`{}`))
	sub.Handle("homeassistant/x", []byte(`{}`))
	assert.Empty(t, rec.all())
}

func TestEndToEndWithEmbeddedBroker(t *testing.T) {
	server := mochi.New(nil)
	require.NoError(t, server.AddHook(new(auth.AllowHook), nil), "mochi v2 denies all connects without an auth hook")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, server.AddListener(listeners.NewNet("test", ln)))
	go func() { _ = server.Serve() }()
	defer func() { _ = server.Close() }()
	addr := "tcp://" + ln.Addr().String()

	rec := &recorder{}
	sub := New(config.MQTTBroker{Broker: addr, TopicPrefix: "mibee"}, rec, "bell-e2e", slog.Default())
	sub.Start()
	defer sub.Stop()

	// Publish through a second real client — mochi's server.Publish inline
	// API does not route to network subscribers.
	popts := gomqtt.NewClientOptions().AddBroker(addr).SetClientID("bell-e2e-publisher")
	pub := gomqtt.NewClient(popts)
	require.True(t, pub.Connect().WaitTimeout(2*time.Second), "publisher connects")
	defer pub.Disconnect(250)

	healthJSON := `{"camera_id":"cam-9","event_type":"connection_lost","status":"error","message":"down"}`
	deadline := time.Now().Add(5 * time.Second)
	for len(rec.all()) == 0 && time.Now().Before(deadline) {
		pub.Publish("mibee/health/cam-9", 0, false, healthJSON).WaitTimeout(500 * time.Millisecond)
		time.Sleep(50 * time.Millisecond)
	}
	require.NotEmpty(t, rec.all(), "event arrives via real MQTT roundtrip")
	assert.Equal(t, "health.connection_lost", rec.all()[0].Type)
	assert.Equal(t, "bell-e2e", rec.all()[0].Node)
}

func TestResolvePassword(t *testing.T) {
	// 明文直通（无 cipher 也行）
	got, err := ResolvePassword(nil, "plain")
	require.NoError(t, err)
	assert.Equal(t, "plain", got)

	// enc: + 正确 cipher → 解出明文
	c, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	enc := c.Encrypt("hunter2")
	got, err = ResolvePassword(c, enc)
	require.NoError(t, err)
	assert.Equal(t, "hunter2", got)

	// enc: 但没配 crypto.key → 明确报错（绝不把密文当密码发给 broker）
	_, err = ResolvePassword(nil, enc)
	require.ErrorContains(t, err, "crypto.key")

	// enc: + 错误 cipher → 报错
	c2, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	_, err = ResolvePassword(c2, enc)
	require.Error(t, err)
}
