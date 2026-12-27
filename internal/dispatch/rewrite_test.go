package dispatch

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureChannel records the exact rendered message the dispatcher sends.
// The factory returns a package-level singleton so tests can read what the
// dispatcher's own Reload() instance captured (Build would make a new one).
type captureChannel struct {
	mu   sync.Mutex
	last *bellapi.RenderedMessage
}

var captured = &captureChannel{}

func (c *captureChannel) Name() string                    { return "test_capture" }
func (c *captureChannel) RateLimit() (int, time.Duration) { return 1000, time.Minute }
func (c *captureChannel) Send(_ context.Context, msg bellapi.RenderedMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := msg
	c.last = &m
	return nil
}

func init() {
	channel.Register("test_capture", func(map[string]string) (bellapi.Channel, error) {
		return captured, nil
	})
}

// stubRewriter implements the Rewriter interface with canned behavior.
type stubRewriter struct {
	out   bellapi.RenderedMessage
	ok    bool
	calls atomic.Int64 // written from delivery workers, read by the test

	// last channel identity seen (per-channel style plumbed through, #68)
	lastName string
	lastType string
}

func (s *stubRewriter) Rewrite(_ context.Context, msg bellapi.RenderedMessage, channelName, channelType string) (bellapi.RenderedMessage, bool) {
	s.calls.Add(1)
	s.lastName = channelName
	s.lastType = channelType
	out := s.out
	// simulate the real contract: text-only replacement
	out.SnapshotURL = msg.SnapshotURL
	out.Severity = msg.Severity
	return out, s.ok
}

func TestRewriterTextReachesChannel(t *testing.T) {
	db := newTestDB(t)
	seedChannel(t, db, "cap", "test_capture")
	stub := &stubRewriter{ok: true, out: bellapi.RenderedMessage{Title: "AI 重写标题", Body: "AI 重写正文"}}
	d := New(Config{Store: db, RetryBase: time.Millisecond, Rewriter: stub})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.Notify(n, []string{"cap"}, nil)

	require.Eventually(t, func() bool { return stub.calls.Load() == 1 }, 3*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		captured.mu.Lock()
		defer captured.mu.Unlock()
		return captured.last != nil
	}, 3*time.Second, 20*time.Millisecond)
	captured.mu.Lock()
	defer captured.mu.Unlock()
	assert.Equal(t, "AI 重写标题", captured.last.Title)
	assert.Equal(t, "AI 重写正文", captured.last.Body)
	assert.Equal(t, n.Severity, captured.last.Severity, "non-text fields carry over")
}

func TestRewriterFailureSendsOriginal(t *testing.T) {
	db := newTestDB(t)
	seedChannel(t, db, "cap", "test_capture")
	stub := &stubRewriter{ok: false}
	d := New(Config{Store: db, RetryBase: time.Millisecond, Rewriter: stub})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	n := notif()
	persistNotif(t, db, n)
	d.Notify(n, []string{"cap"}, nil)

	require.Eventually(t, func() bool { return stub.calls.Load() == 1 }, 3*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		captured.mu.Lock()
		defer captured.mu.Unlock()
		return captured.last != nil
	}, 3*time.Second, 20*time.Millisecond)
	captured.mu.Lock()
	defer captured.mu.Unlock()
	assert.Contains(t, captured.last.Title, n.Title, "degradation sends the original template text")
}
