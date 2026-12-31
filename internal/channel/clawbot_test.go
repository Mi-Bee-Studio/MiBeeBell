package channel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clawFakeStore is an in-memory clawSessionStore.
type clawFakeStore struct {
	mu       sync.Mutex
	consumed int
	refunded int
	ttl      time.Duration
	token    string
	err      error
	appID    string
	openid   string
}

func (f *clawFakeStore) ConsumeClawSession(_ context.Context, appID, openid string, ttl time.Duration) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appID = appID
	f.openid = openid
	f.ttl = ttl
	f.consumed++
	if f.err != nil {
		return "", f.err
	}
	return f.token, nil
}

func (f *clawFakeStore) RefundClawSession(_ context.Context, appID, openid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.appID = appID
	f.openid = openid
	f.refunded++
	return nil
}

func clawSetStore(t *testing.T, s clawSessionStore) {
	t.Helper()
	old := clawSessions
	clawSessions = s
	t.Cleanup(func() { clawSessions = old })
}

type clawReq struct {
	path   string
	query  string
	header http.Header
	body   map[string]any
}

type clawRecorder struct {
	mu   sync.Mutex
	reqs []clawReq
}

func (c *clawRecorder) add(r *http.Request) map[string]any {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	c.mu.Lock()
	c.reqs = append(c.reqs, clawReq{
		path:   r.URL.Path,
		query:  r.URL.RawQuery,
		header: r.Header.Clone(),
		body:   body,
	})
	c.mu.Unlock()
	return body
}

func (c *clawRecorder) all() []clawReq {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]clawReq, len(c.reqs))
	copy(out, c.reqs)
	return out
}

func newClawSendServer(t *testing.T, resp string, code int) (*httptest.Server, *clawRecorder) {
	t.Helper()
	rec := &clawRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func clawSendChannel(t *testing.T, baseURL string, cfg map[string]string) (bellapi.Channel, *clawFakeStore) {
	t.Helper()
	store := &clawFakeStore{token: "CTX-1"}
	clawSetStore(t, store)
	full := map[string]string{"bot_token": "tok-secret", "api_base": baseURL, "openid": "U1"}
	for k, v := range cfg {
		full[k] = v
	}
	ch, err := Build("clawbot", full)
	require.NoError(t, err)
	return ch, store
}

func TestClawbotConfigParsing(t *testing.T) {
	_, err := Build("clawbot", map[string]string{"openid": "U1"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bot_token")

	parsed, err := parseClawConfig(map[string]string{"bot_token": "tk"})
	require.NoError(t, err)
	assert.Equal(t, "https://ilinkai.weixin.qq.com", parsed.apiBase)
	assert.Equal(t, 24*time.Hour, parsed.ttl)
	assert.True(t, strings.HasPrefix(parsed.botID, "tok-"), "token fingerprint identity fallback")
	assert.NotContains(t, parsed.botID, "tk")
	assert.Equal(t, clawLongPollTimeout, parsed.poll.Timeout)
	assert.Less(t, parsed.client.Timeout, parsed.poll.Timeout, "long-poll client gets its own timeout")

	parsed, err = parseClawConfig(map[string]string{
		"bot_token": "tk", "ilink_bot_id": "bot-9",
		"baseurl": "https://gw.example/", "api_base": "http://127.0.0.1:9",
		"session_ttl_hours": "168",
	})
	require.NoError(t, err)
	assert.Equal(t, "bot-9", parsed.botID, "ilink_bot_id wins over fingerprint")
	assert.Equal(t, "https://gw.example", parsed.apiBase, "explicit baseurl beats api_base")
	assert.Equal(t, 168*time.Hour, parsed.ttl)

	parsed, err = parseClawConfig(map[string]string{"bot_token": "tk", "api_base": "http://127.0.0.1:9/"})
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9", parsed.apiBase, "api_base carries business calls when baseurl is absent")

	for _, bad := range []string{"0", "169", "abc", "-1"} {
		_, err := parseClawConfig(map[string]string{"bot_token": "tk", "session_ttl_hours": bad})
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "session_ttl_hours")
	}

	_, err = Build("clawbot", map[string]string{"bot_token": "tk", "proxy": "://bad"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "proxy")
}

func TestClawbotHeaderConstruction(t *testing.T) {
	uin := clawRandomUIN()
	raw, err := base64.StdEncoding.DecodeString(uin)
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9]+$", string(raw), "X-WECHAT-UIN is base64(decimal uint32)")

	common := clawCommonHeaders()
	assert.Equal(t, "bot", common["iLink-App-Id"])
	assert.Equal(t, "196608", common["iLink-App-ClientVersion"], "3.0.0 -> 0x030000")
	assert.Len(t, common, 2)

	bot := clawBotHeaders("tok")
	assert.Equal(t, "application/json", bot["Content-Type"])
	assert.Equal(t, "ilink_bot_token", bot["AuthorizationType"])
	assert.Equal(t, "Bearer tok", bot["Authorization"])
	assert.NotEmpty(t, bot["X-WECHAT-UIN"])
	assert.Equal(t, "bot", bot["iLink-App-Id"])

	anon := clawBotHeaders("")
	assert.Equal(t, "ilink_bot_token", anon["AuthorizationType"])
	_, hasAuth := anon["Authorization"]
	assert.False(t, hasAuth, "QR fetch carries no Authorization header")

	info := clawBaseInfo()
	assert.Equal(t, "3.0.0", info["channel_version"])
	assert.Equal(t, "MiBeeBell/0.3.1", info["bot_agent"])
}

func TestClawbotSendSuccess(t *testing.T) {
	srv, rec := newClawSendServer(t, `{}`, http.StatusOK) // missing ret = success
	ch, store := clawSendChannel(t, srv.URL, nil)

	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "摄像头掉线", Body: "NVR-01 失联",
	}))
	assert.Equal(t, 1, store.consumed)
	assert.Equal(t, 0, store.refunded)
	assert.Equal(t, 24*time.Hour, store.ttl)
	assert.Equal(t, "U1", store.openid)
	require.Len(t, rec.all(), 1)
	req := rec.all()[0]
	assert.Equal(t, "/ilink/bot/sendmessage", req.path)
	assert.Equal(t, "bot", req.header.Get("iLink-App-Id"))
	assert.Equal(t, "196608", req.header.Get("iLink-App-ClientVersion"))
	assert.Equal(t, "application/json", req.header.Get("Content-Type"))
	assert.Equal(t, "ilink_bot_token", req.header.Get("AuthorizationType"))
	assert.Equal(t, "Bearer tok-secret", req.header.Get("Authorization"))
	uinRaw, err := base64.StdEncoding.DecodeString(req.header.Get("X-WECHAT-UIN"))
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9]+$", string(uinRaw))

	msg := req.body["msg"].(map[string]any)
	assert.Equal(t, "", msg["from_user_id"])
	assert.Equal(t, "U1", msg["to_user_id"])
	assert.NotEmpty(t, msg["client_id"])
	assert.Equal(t, float64(2), msg["message_type"], "BOT")
	assert.Equal(t, float64(2), msg["message_state"], "FINISH")
	assert.Equal(t, "CTX-1", msg["context_token"])
	items := msg["item_list"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	assert.Equal(t, float64(1), item["type"])
	assert.Equal(t, "摄像头掉线\n\nNVR-01 失联", item["text_item"].(map[string]any)["text"])
	binfo := req.body["base_info"].(map[string]any)
	assert.Equal(t, "3.0.0", binfo["channel_version"])
	assert.Equal(t, "MiBeeBell/0.3.1", binfo["bot_agent"])

	// ret == 0 is also success
	srv2, _ := newClawSendServer(t, `{"ret":0}`, http.StatusOK)
	ch2, _ := clawSendChannel(t, srv2.URL, map[string]string{"ilink_bot_id": "BID-7"})
	require.NoError(t, ch2.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"}))
}

func TestClawbotSendThrottleIsPermanentNoRetry(t *testing.T) {
	cases := []struct {
		name string
		resp string
	}{
		{"ret-2", `{"ret":-2,"errmsg":"prepare failed"}`},
		{"errmsg-prepare-failed", `{"ret":0,"errmsg":"request prepare failed"}`},
		{"errmsg-only", `{"errmsg":"prepare failed"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := newClawSendServer(t, tc.resp, http.StatusOK)
			ch, store := clawSendChannel(t, srv.URL, nil)
			err := ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
			require.Error(t, err)
			assert.True(t, strings.HasPrefix(err.Error(), "http 400:"), "permanent prefix: %s", err)
			assert.NotContains(t, err.Error(), "tok-secret")
			assert.Len(t, rec.all(), 1, "throttle is never retried")
			assert.Equal(t, 1, store.refunded, "quota refunded on failure")
		})
	}
}

func TestClawbotSendErrors(t *testing.T) {
	t.Run("platform reject", func(t *testing.T) {
		srv, _ := newClawSendServer(t, `{"ret":-1,"errmsg":"bad context"}`, http.StatusOK)
		ch, store := clawSendChannel(t, srv.URL, nil)
		err := ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "http 400:")
		assert.Contains(t, err.Error(), "ret=-1")
		assert.Equal(t, 1, store.refunded)
	})

	t.Run("session paused", func(t *testing.T) {
		srv, _ := newClawSendServer(t, `{"ret":-14,"errmsg":"paused"}`, http.StatusOK)
		ch, store := clawSendChannel(t, srv.URL, nil)
		err := ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrClawSessionPaused))
		assert.True(t, strings.HasPrefix(err.Error(), "http 400:"))
		assert.Equal(t, 1, store.refunded)
	})

	t.Run("http 500", func(t *testing.T) {
		srv, _ := newClawSendServer(t, "boom", http.StatusInternalServerError)
		ch, store := clawSendChannel(t, srv.URL, nil)
		err := ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "http 500")
		assert.NotContains(t, err.Error(), "tok-secret")
		assert.Equal(t, 1, store.refunded)
	})

	t.Run("bad json", func(t *testing.T) {
		srv, _ := newClawSendServer(t, "not json", http.StatusOK)
		ch, store := clawSendChannel(t, srv.URL, nil)
		err := ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decode")
		assert.Equal(t, 1, store.refunded)
	})

	t.Run("no session", func(t *testing.T) {
		srv, rec := newClawSendServer(t, `{"ret":0}`, http.StatusOK)
		store := &clawFakeStore{err: errors.New("no reply session for this openid")}
		clawSetStore(t, store)
		ch, err := Build("clawbot", map[string]string{"bot_token": "tok-secret", "api_base": srv.URL, "openid": "U1"})
		require.NoError(t, err)
		err = ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "http 400:")
		assert.NotContains(t, err.Error(), "tok-secret")
		assert.Empty(t, rec.all(), "no request without a session")
		assert.Equal(t, 0, store.refunded)
	})

	t.Run("store not wired", func(t *testing.T) {
		clawSetStore(t, nil)
		ch, err := Build("clawbot", map[string]string{"bot_token": "tok-secret", "openid": "U1"})
		require.NoError(t, err)
		err = ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "http 400:")
		assert.Contains(t, err.Error(), "not wired")
	})

	t.Run("missing openid", func(t *testing.T) {
		store := &clawFakeStore{token: "CTX"}
		clawSetStore(t, store)
		ch, err := Build("clawbot", map[string]string{"bot_token": "tok-secret"})
		require.NoError(t, err)
		err = ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "openid")
		assert.Equal(t, 0, store.consumed)
	})

	t.Run("bot id and rate limit", func(t *testing.T) {
		srv, _ := newClawSendServer(t, `{"ret":0}`, http.StatusOK)
		ch, store := clawSendChannel(t, srv.URL, map[string]string{"ilink_bot_id": "BOT-42"})
		require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{Title: "t", Body: "b"}))
		assert.Equal(t, "BOT-42", store.appID)
		assert.Equal(t, "clawbot", ch.Name())
		burst, window := ch.RateLimit()
		assert.Greater(t, burst, 0)
		assert.Greater(t, window, time.Duration(0))
	})
}

func newClawPollServer(t *testing.T, handler func(w http.ResponseWriter, body map[string]any, r *http.Request)) (*httptest.Server, *clawRecorder) {
	t.Helper()
	rec := &clawRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := rec.add(r)
		handler(w, body, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func TestClawPollerGetUpdates(t *testing.T) {
	resp := `{
		"ret": 0,
		"msgs": [
			{
				"msg_id": 18446744073709551615,
				"from_user_id": "U1",
				"context_token": "CTX1",
				"message_type": 1,
				"message_state": 2,
				"item_list": [
					{"type": 1, "text_item": {"text": "hello"}},
					{"type": 2, "image_item": {"url": "x"}},
					{"type": 1, "text_item": {"text": " world"}}
				]
			},
			{
				"message_id": 9007199254740993,
				"from_user_id": "U2",
				"context_token": "CTX2",
				"message_type": 1,
				"message_state": 2,
				"item_list": [{"type": 1, "text_item": {"text": "second"}}]
			},
			{
				"svr_id": 777,
				"from_user_id": "U3",
				"context_token": "CTX3",
				"message_type": 1,
				"message_state": 0,
				"item_list": [{"type": 1, "text_item": {"text": "third"}}]
			},
			{"from_user_id": "BOT", "context_token": "X", "message_type": 2, "message_state": 2, "item_list": [{"type": 1, "text_item": {"text": "echo"}}]},
			{"from_user_id": "U4", "context_token": "X", "group_id": "G1", "message_type": 1, "message_state": 2, "item_list": [{"type": 1, "text_item": {"text": "group"}}]},
			{"from_user_id": "U5", "context_token": "X", "message_type": 1, "message_state": 1, "item_list": [{"type": 1, "text_item": {"text": "generating"}}]},
			{"from_user_id": "", "context_token": "X", "message_type": 1, "message_state": 2, "item_list": [{"type": 1, "text_item": {"text": "no openid"}}]},
			{"from_user_id": "U6", "context_token": "", "message_type": 1, "message_state": 2, "item_list": [{"type": 1, "text_item": {"text": "no ctx"}}]},
			{"from_user_id": "U7", "context_token": "X", "message_type": 1, "message_state": 2, "item_list": [{"type": 2}]}
		],
		"get_updates_buf": "cur-1"
	}`
	var calls int
	srv, rec := newClawPollServer(t, func(w http.ResponseWriter, body map[string]any, _ *http.Request) {
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(resp))
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"msgs":[],"get_updates_buf":""}`))
	})
	p, err := NewClawPoller(map[string]string{
		"bot_token": "tok-secret", "api_base": srv.URL, "ilink_bot_id": "BOT-1",
	})
	require.NoError(t, err)
	assert.Equal(t, "BOT-1", p.BotID())
	p.SetCursor("cur-0")
	assert.Equal(t, "cur-0", p.Cursor())

	events, err := p.PollInbound(context.Background())
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Equal(t, "18446744073709551615", events[0].EventID, "uint64 msg_id decoded losslessly")
	assert.Equal(t, "U1", events[0].OpenID)
	assert.Equal(t, "CTX1", events[0].ContextToken)
	assert.Equal(t, "hello world", events[0].Content)
	assert.Zero(t, events[0].QuotaHint, "0 signals the caller applies ClawDefaultQuota")
	assert.Equal(t, "9007199254740993", events[1].EventID)
	assert.Equal(t, "U2", events[1].OpenID)
	assert.Equal(t, "second", events[1].Content)
	assert.Equal(t, "777", events[2].EventID)
	assert.Equal(t, "CTX3", events[2].ContextToken)
	assert.Equal(t, "third", events[2].Content)
	assert.Equal(t, "cur-1", p.Cursor(), "cursor advances on non-empty get_updates_buf")

	reqs := rec.all()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/ilink/bot/getupdates", reqs[0].path)
	assert.Equal(t, "cur-0", reqs[0].body["get_updates_buf"])
	assert.Equal(t, "3.0.0", reqs[0].body["base_info"].(map[string]any)["channel_version"])
	assert.Equal(t, "Bearer tok-secret", reqs[0].header.Get("Authorization"))
	assert.Equal(t, "ilink_bot_token", reqs[0].header.Get("AuthorizationType"))
	assert.NotEmpty(t, reqs[0].header.Get("X-WECHAT-UIN"))

	// second poll: cursor from the first response is sent; empty buf keeps it
	events, err = p.PollInbound(context.Background())
	require.NoError(t, err)
	assert.Empty(t, events)
	assert.Equal(t, "cur-1", p.Cursor(), "empty get_updates_buf does not reset the cursor")
	assert.Equal(t, "cur-1", rec.all()[1].body["get_updates_buf"])
}

func TestClawPollerErrors(t *testing.T) {
	t.Run("ret -14 pauses", func(t *testing.T) {
		srv, _ := newClawPollServer(t, func(w http.ResponseWriter, _ map[string]any, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ret":-14,"errmsg":"paused"}`))
		})
		p, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": srv.URL})
		require.NoError(t, err)
		_, err = p.PollInbound(context.Background())
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrClawSessionPaused))
		assert.Equal(t, "", p.Cursor(), "error response never advances the cursor")
	})

	t.Run("errcode -14 pauses", func(t *testing.T) {
		srv, _ := newClawPollServer(t, func(w http.ResponseWriter, _ map[string]any, _ *http.Request) {
			_, _ = w.Write([]byte(`{"errcode":-14,"errmsg":"paused"}`))
		})
		p, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": srv.URL})
		require.NoError(t, err)
		_, err = p.PollInbound(context.Background())
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrClawSessionPaused))
	})

	t.Run("other platform errors are permanent", func(t *testing.T) {
		for _, resp := range []string{
			`{"ret":5,"errmsg":"bad"}`,
			`{"errcode":7,"errmsg":"bad"}`,
			`{"ret":0,"errcode":9,"errmsg":"bad"}`,
		} {
			srv, _ := newClawPollServer(t, func(w http.ResponseWriter, _ map[string]any, _ *http.Request) {
				_, _ = w.Write([]byte(resp))
			})
			p, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": srv.URL})
			require.NoError(t, err)
			_, err = p.PollInbound(context.Background())
			require.Error(t, err, resp)
			assert.True(t, strings.HasPrefix(err.Error(), "http 400:"), "%s: %v", resp, err)
			assert.NotContains(t, err.Error(), "tk")
		}
	})

	t.Run("http error and bad json", func(t *testing.T) {
		srv, _ := newClawPollServer(t, func(w http.ResponseWriter, _ map[string]any, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("down"))
		})
		p, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": srv.URL})
		require.NoError(t, err)
		_, err = p.PollInbound(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "clawbot getupdates")

		srv2, _ := newClawPollServer(t, func(w http.ResponseWriter, _ map[string]any, _ *http.Request) {
			_, _ = w.Write([]byte("garbage"))
		})
		p2, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": srv2.URL})
		require.NoError(t, err)
		_, err = p2.PollInbound(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "decode")
	})

	t.Run("transport error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()
		p, err := NewClawPoller(map[string]string{"bot_token": "tk", "api_base": url})
		require.NoError(t, err)
		_, err = p.PollInbound(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "clawbot getupdates")
	})

	t.Run("invalid config", func(t *testing.T) {
		_, err := NewClawPoller(map[string]string{})
		require.Error(t, err)
	})
}
