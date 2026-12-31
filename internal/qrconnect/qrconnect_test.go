package qrconnect

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func eventually(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s: %s", timeout, msg)
}

func waitStatus(t *testing.T, m *Manager, id string, want Status) Snapshot {
	t.Helper()
	var snap Snapshot
	eventually(t, 2*time.Second, func() bool {
		s, err := m.Get(id)
		if err != nil || s.Status != want {
			return false
		}
		snap = s
		return true
	}, "status "+string(want))
	return snap
}

type recordedReq struct {
	method string
	path   string
	query  map[string][]string
	header http.Header
	body   map[string]any
}

type clawQRServer struct {
	srv         *httptest.Server
	mu          sync.Mutex
	fetchCalls  int
	statusCalls int
	fetchReqs   []recordedReq
	statusReqs  []recordedReq
}

func newClawQRServer(t *testing.T, fetchFn, statusFn func(call int, r *http.Request) (int, string)) *clawQRServer {
	t.Helper()
	s := &clawQRServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recordedReq{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone()}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&rec.body)
		}
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			s.mu.Lock()
			s.fetchCalls++
			call := s.fetchCalls
			s.fetchReqs = append(s.fetchReqs, rec)
			s.mu.Unlock()
			code, body := fetchFn(call, r)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		case "/ilink/bot/get_qrcode_status":
			s.mu.Lock()
			s.statusCalls++
			call := s.statusCalls
			s.statusReqs = append(s.statusReqs, rec)
			s.mu.Unlock()
			code, body := statusFn(call, r)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *clawQRServer) fetches() []recordedReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedReq, len(s.fetchReqs))
	copy(out, s.fetchReqs)
	return out
}

func (s *clawQRServer) statuses() []recordedReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedReq, len(s.statusReqs))
	copy(out, s.statusReqs)
	return out
}

func TestNewManagerDefaults(t *testing.T) {
	m := NewManager(Options{})
	assert.Equal(t, clawQRDefaultBase, m.opts.ClawBaseURL)
	assert.Equal(t, qqQRDefaultBase, m.opts.QQBaseURL)
	assert.Equal(t, 2*time.Second, m.opts.QQPollInterval)
	assert.Equal(t, 35*time.Second, m.opts.ClawPollTimeout)
	assert.Equal(t, 500*time.Millisecond, m.opts.ClawRetryDelay)
	assert.Equal(t, 10*time.Minute, m.opts.SessionTTL)
	assert.Equal(t, 5*time.Minute, m.opts.FlowTimeout)
	assert.NotNil(t, m.client)
	assert.NotNil(t, m.now)

	trimmed := NewManager(Options{ClawBaseURL: "http://a/", QQBaseURL: "http://b/"})
	assert.Equal(t, "http://a", trimmed.opts.ClawBaseURL)
	assert.Equal(t, "http://b", trimmed.opts.QQBaseURL)
}

func TestRenderQRDataURL(t *testing.T) {
	_, err := renderQRDataURL("   ")
	require.Error(t, err)

	data, err := renderQRDataURL("https://example.test/connect?task_id=1")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(data, "data:image/png;base64,"))
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(data, "data:image/png;base64,"))
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G'}), "valid PNG signature")
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	require.NoError(t, err)
	assert.Greater(t, cfg.Width, 0)
	assert.Greater(t, cfg.Height, 0)
}

func TestManagerUnknownSessionsAndBadType(t *testing.T) {
	m := NewManager(Options{})
	_, err := m.Start(context.Background(), StartRequest{Type: "telegram", Name: "x"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrBadRequest)

	_, err = m.Get("missing")
	assert.ErrorIs(t, err, ErrNotFound)
	assert.ErrorIs(t, m.Verify("missing", "1"), ErrNotFound)
	_, err = m.Cancel("missing")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestManagerCancelStopsFlowAndCleansUp(t *testing.T) {
	srv := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(_ int, r *http.Request) (int, string) {
			select {
			case <-r.Context().Done():
				return 200, `{"status":"wait"}`
			case <-time.After(3 * time.Second):
				return 200, `{"status":"wait"}`
			}
		})
	m := NewManager(Options{
		ClawBaseURL:    srv.srv.URL,
		ClawRetryDelay: time.Millisecond,
		FlowTimeout:    5 * time.Second,
		SessionTTL:     20 * time.Millisecond,
	})
	snap, err := m.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
	require.NoError(t, err)
	assert.Equal(t, StatusWait, snap.Status)
	assert.ErrorIs(t, m.Verify(snap.SessionID, "123"), ErrNotAwaitingCode, "wait session is not awaiting a code")

	cancelled, err := m.Cancel(snap.SessionID)
	require.NoError(t, err)
	assert.Equal(t, StatusCancelled, cancelled.Status)
	assert.Empty(t, cancelled.Message)

	again, err := m.Cancel(snap.SessionID)
	require.NoError(t, err)
	assert.Equal(t, StatusCancelled, again.Status, "cancel is idempotent")

	eventually(t, time.Second, func() bool {
		_, err := m.Get(snap.SessionID)
		return errors.Is(err, ErrNotFound)
	}, "terminal session cleanup after TTL")
}

func TestManagerFlowErrorBecomesErrorStatus(t *testing.T) {
	srv := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(_ int, _ *http.Request) (int, string) {
			return 200, "not-json"
		})
	m := NewManager(Options{
		ClawBaseURL:    srv.srv.URL,
		ClawRetryDelay: time.Millisecond,
		FlowTimeout:    5 * time.Second,
		SessionTTL:     20 * time.Millisecond,
	})
	snap, err := m.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
	require.NoError(t, err)
	failed := waitStatus(t, m, snap.SessionID, StatusError)
	assert.Contains(t, failed.Message, "status decode")
	eventually(t, time.Second, func() bool {
		_, err := m.Get(snap.SessionID)
		return errors.Is(err, ErrNotFound)
	}, "error session cleanup after TTL")
}
