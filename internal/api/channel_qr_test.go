package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/qrconnect"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type qrTestEnv struct {
	db      *store.DB
	h       *Handler
	mux     http.Handler
	token   string
	mu      sync.Mutex
	reloads int
	changes []string
}

func (e *qrTestEnv) counts() (int, []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.reloads, append([]string(nil), e.changes...)
}

func newQRTestAPI(t *testing.T, opts qrconnect.Options) *qrTestEnv {
	t.Helper()
	db, err := store.Open(config.Storage{Driver: "sqlite", Path: filepath.Join(t.TempDir(), "qr-api.db")})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, db.Migrate(context.Background()))
	cipher, err := secret.New(secret.NewKey())
	require.NoError(t, err)
	db.SetCrypto(cipher)

	hash, err := config.HashPassword("pw123")
	require.NoError(t, err)
	pipeline.NewRunner(pipeline.Config{})

	env := &qrTestEnv{db: db}
	mgr := qrconnect.NewManager(opts)
	h := New(Config{
		DB: db, Hub: NewHub(8), Password: hash, Auth: auth.New(hash, "test"), QR: mgr,
		OnReload: func() {
			env.mu.Lock()
			env.reloads++
			env.mu.Unlock()
		},
		OnConfigChanged: func(section, name string) {
			env.mu.Lock()
			env.changes = append(env.changes, section+":"+name)
			env.mu.Unlock()
		},
	})
	env.h = h
	mux := http.NewServeMux()
	h.Register(mux)
	env.mux = mux

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"password":"pw123"}`))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var login struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &login))
	require.NotEmpty(t, login.Token)
	env.token = login.Token
	return env
}

func qrReq(t *testing.T, h http.Handler, method, path, token, body string) (*httptest.ResponseRecorder, map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var parsed map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &parsed)
	return w, parsed, w.Body.String()
}

func qrErrCode(parsed map[string]any) string {
	e, ok := parsed["error"].(map[string]any)
	if !ok {
		return ""
	}
	s, _ := e["code"].(string)
	return s
}

func waitQRStatus(t *testing.T, env *qrTestEnv, id, want string) (map[string]any, string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		w, parsed, raw := qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/"+id, env.token, "")
		require.Equal(t, http.StatusOK, w.Code, raw)
		if parsed["status"] == want {
			return parsed, raw
		}
		if time.Now().After(deadline) {
			t.Fatalf("QR session %s did not reach %q; last status %v", id, want, parsed["status"])
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func encryptQQAPI(t *testing.T, keyB64, plain string) string {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(keyB64)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	iv := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	sealed := gcm.Seal(nil, iv, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(append(append([]byte{}, iv...), sealed...))
}

func TestChannelQRAuthAndValidation(t *testing.T) {
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("upstream down"))
	}))
	t.Cleanup(failSrv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		ClawBaseURL: failSrv.URL,
		QQBaseURL:   failSrv.URL,
		FlowTimeout: 5 * time.Second,
	})

	// unauthenticated requests are rejected
	w, _, _ := qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/nope", "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w, _, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", "", `{"type":"clawbot","name":"x"}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// start validations
	w, parsed, _ := qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/start", env.token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "method", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"telegram","name":"x"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "bad_type", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "missing_name", qrErrCode(parsed))

	ctx := context.Background()
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "dup-name", Type: "webhook", ConfigJSON: `{"url":"http://x"}`, Enabled: true,
	}))
	rows, err := env.db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	webID := rows[0].ID

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot","name":"dup-name"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "name_exists", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot","name":"x","channel_id":9999}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token,
		`{"type":"clawbot","channel_id":`+itoa(webID)+`}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "type_mismatch", qrErrCode(parsed))

	// upstream failure surfaces as 502 for both providers
	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot","name":"fresh"}`)
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, "qr_start", qrErrCode(parsed))
	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"qqbot","name":"fresh-qq"}`)
	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.Equal(t, "qr_start", qrErrCode(parsed))

	// session endpoint errors
	w, parsed, _ = qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/missing", env.token, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	w, _, _ = qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/missing/verify", env.token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/missing/verify", env.token, `{"code":"123"}`)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodDelete, "/api/v1/channels/qr/missing", env.token, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	w, _, _ = qrReq(t, env.mux, http.MethodPut, "/api/v1/channels/qr/missing", env.token, "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	w, parsed, _ = qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/missing/bogus", env.token, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodGet, "/api/v1/channels/qr/", env.token, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Equal(t, "not_found", qrErrCode(parsed))

	// malformed start body
	w, _, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, "{bad json")
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestChannelQRClawFullFlowCreateAndMask(t *testing.T) {
	var statusCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"qrcode":"QC1","qrcode_img_content":"https://qr/api"}`))
		case "/ilink/bot/get_qrcode_status":
			if r.URL.Query().Get("verify_code") == "123456" {
				_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"BOT-SECRET-XYZ","ilink_bot_id":"BID-1","baseurl":"https://gw.example/","ilink_user_id":"U-OPEN-1"}`))
				return
			}
			statusCalls.Add(1)
			_, _ = w.Write([]byte(`{"status":"need_verifycode"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		ClawBaseURL:    srv.URL,
		ClawRetryDelay: time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})

	w, started, startRaw := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot","name":"微信通知"}`)
	require.Equal(t, http.StatusOK, w.Code, startRaw)
	sid, _ := started["session_id"].(string)
	require.NotEmpty(t, sid)
	assert.Equal(t, "clawbot", started["type"])
	assert.Equal(t, "wait", started["status"])
	assert.Equal(t, "https://qr/api", started["qr_text"])
	assert.True(t, strings.HasPrefix(started["qr_image"].(string), "data:image/png;base64,"))
	assert.NotContains(t, startRaw, "BOT-SECRET-XYZ")
	_, hasExpires := started["expires_at"]
	assert.False(t, hasExpires, "zero expiry is omitted")

	waiting, _ := waitQRStatus(t, env, sid, "need_verifycode")

	// verify with empty code is 400
	w, parsed, _ := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/"+sid+"/verify", env.token, `{"code":"  "}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "verify", qrErrCode(parsed))

	w, parsed, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/"+sid+"/verify", env.token, `{"code":"123456"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", parsed["status"])

	confirmed, raw := waitQRStatus(t, env, sid, "confirmed")
	assert.NotContains(t, raw, "BOT-SECRET-XYZ")
	assert.NotContains(t, raw, "U-OPEN-1")
	assert.NotContains(t, confirmed, "qr_image")
	assert.NotContains(t, confirmed, "qr_text")
	cid, ok := confirmed["channel_id"].(float64)
	require.True(t, ok)
	assert.Greater(t, cid, float64(0))
	assert.Equal(t, "微信通知", confirmed["channel_name"])
	assert.GreaterOrEqual(t, statusCalls.Load(), int32(1))
	_ = waiting

	// created channel is enabled, broadcast, credentials encrypted at rest
	row, err := env.db.GetChannel(context.Background(), int64(cid))
	require.NoError(t, err)
	assert.Equal(t, "微信通知", row.Name)
	assert.Equal(t, "clawbot", row.Type)
	assert.True(t, row.Enabled)
	assert.Equal(t, store.ChannelModeBroadcast, row.Mode)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "BOT-SECRET-XYZ", cfg["bot_token"])
	assert.Equal(t, "BID-1", cfg["ilink_bot_id"])
	assert.Equal(t, "https://gw.example", cfg["baseurl"])
	assert.Equal(t, "U-OPEN-1", cfg["openid"])
	assert.Equal(t, "U-OPEN-1", cfg["ilink_user_id"])

	var rawDB string
	require.NoError(t, env.db.QueryRowContext(context.Background(), "SELECT config_json FROM channels WHERE id = ?", int64(cid)).Scan(&rawDB))
	assert.NotContains(t, rawDB, "BOT-SECRET-XYZ", "credentials encrypted at rest")
	assert.Contains(t, rawDB, secret.Prefix)

	// channels API masks the token but keeps non-secret fields
	w, _, listRaw := qrReq(t, env.mux, http.MethodGet, "/api/v1/channels", env.token, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, listRaw, "BOT-SECRET-XYZ")
	var list struct {
		Channels []store.Channel `json:"channels"`
	}
	require.NoError(t, json.Unmarshal([]byte(listRaw), &list))
	require.Len(t, list.Channels, 1)
	var masked map[string]string
	require.NoError(t, json.Unmarshal([]byte(list.Channels[0].ConfigJSON), &masked))
	assert.Equal(t, secret.MaskSentinel, masked["bot_token"])
	assert.Equal(t, "BID-1", masked["ilink_bot_id"])

	reloads, changes := env.counts()
	assert.GreaterOrEqual(t, reloads, 1)
	require.NotEmpty(t, changes)
	assert.Contains(t, changes[0], "channels:")

	// confirmed session is terminal: cancel does not change it
	w, parsed, _ = qrReq(t, env.mux, http.MethodDelete, "/api/v1/channels/qr/"+sid, env.token, "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "cancelled", parsed["status"])
	again, _ := waitQRStatus(t, env, sid, "confirmed")
	assert.Equal(t, "微信通知", again["channel_name"])
}

func TestChannelQRClawUpdateExistingChannel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"qrcode":"QC","qrcode_img_content":"https://qr/upd"}`))
		case "/ilink/bot/get_qrcode_status":
			_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"NEW-TOK","ilink_bot_id":"NEW-BID","ilink_user_id":"NEW-OPEN","baseurl":"https://gw.example/" }`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		ClawBaseURL:    srv.URL,
		ClawRetryDelay: time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	ctx := context.Background()
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "已有微信", Type: "clawbot", Enabled: true, Mode: store.ChannelModeBroadcast,
		ConfigJSON: `{"bot_token":"OLD-TOK","ilink_bot_id":"OLD-BID","openid":"OLD-OPEN","session_ttl_hours":"12","extra":"keep"}`,
	}))
	rows, err := env.db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	rowID := rows[0].ID

	w, started, raw := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token,
		`{"type":"clawbot","channel_id":`+itoa(rowID)+`,"name":"别的名字"}`)
	require.Equal(t, http.StatusOK, w.Code, raw)
	sid := started["session_id"].(string)
	confirmed, _ := waitQRStatus(t, env, sid, "confirmed")
	assert.Equal(t, float64(rowID), confirmed["channel_id"])
	assert.Equal(t, "已有微信", confirmed["channel_name"])

	// still one channel; credentials replaced, other fields and mode kept
	rows, err = env.db.ListChannels(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row, err := env.db.GetChannel(ctx, rowID)
	require.NoError(t, err)
	assert.Equal(t, "已有微信", row.Name)
	assert.Equal(t, store.ChannelModeBroadcast, row.Mode)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "NEW-TOK", cfg["bot_token"])
	assert.Equal(t, "NEW-BID", cfg["ilink_bot_id"])
	assert.Equal(t, "NEW-OPEN", cfg["openid"])
	assert.Equal(t, "https://gw.example", cfg["baseurl"])
	assert.Equal(t, "12", cfg["session_ttl_hours"])
	assert.Equal(t, "keep", cfg["extra"])
}

func TestChannelQRDuplicateNameAtConfirm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"qrcode":"QC","qrcode_img_content":"https://qr/race"}`))
		case "/ilink/bot/get_qrcode_status":
			if r.URL.Query().Get("verify_code") == "999" {
				_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"RACE-SECRET","ilink_user_id":"RACE-OPEN"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"need_verifycode"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		ClawBaseURL:    srv.URL,
		ClawRetryDelay: time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	w, started, raw := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"clawbot","name":"竞态名"}`)
	require.Equal(t, http.StatusOK, w.Code, raw)
	sid := started["session_id"].(string)
	waitQRStatus(t, env, sid, "need_verifycode")

	// another channel grabs the name while the QR flow is waiting
	require.NoError(t, env.db.InsertChannel(context.Background(), &store.Channel{
		Name: "竞态名", Type: "clawbot", ConfigJSON: `{"bot_token":"KEEP","openid":"KEEP-OPEN"}`, Enabled: true,
	}))
	w, _, _ = qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/"+sid+"/verify", env.token, `{"code":"999"}`)
	require.Equal(t, http.StatusOK, w.Code)

	failed, errRaw := waitQRStatus(t, env, sid, "error")
	assert.Contains(t, failed["message"], "already exists")
	assert.NotContains(t, errRaw, "RACE-SECRET")
	assert.NotContains(t, errRaw, "RACE-OPEN")

	rows, err := env.db.ListChannels(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	row, err := env.db.GetChannel(context.Background(), rows[0].ID)
	require.NoError(t, err)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "KEEP", cfg["bot_token"], "existing channel untouched")
}

func TestChannelQRQQFullFlow(t *testing.T) {
	var mu sync.Mutex
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lite/create_bind_task":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			key = body["key"]
			mu.Unlock()
			_, _ = w.Write([]byte(`{"retcode":0,"data":{"task_id":"task-api"}}`))
		case "/lite/poll_bind_result":
			mu.Lock()
			k := key
			mu.Unlock()
			enc := encryptQQAPI(t, k, "QQ-SECRET-999")
			_, _ = w.Write([]byte(`{"retcode":0,"data":{"status":2,"bot_appid":"1020","bot_encrypt_secret":"` + enc + `","user_openid":"OPEN-QQ"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		QQBaseURL:      srv.URL,
		QQPollInterval: 2 * time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	w, started, raw := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"qqbot","name":"QQ通知"}`)
	require.Equal(t, http.StatusOK, w.Code, raw)
	assert.Equal(t, "qqbot", started["type"])
	sid := started["session_id"].(string)
	assert.Contains(t, started["qr_text"], "https://q.qq.com/qqbot/openclaw/connect.html?task_id=task-api&source=mibeebell&_wv=2")

	confirmed, confRaw := waitQRStatus(t, env, sid, "confirmed")
	assert.NotContains(t, confRaw, "QQ-SECRET-999")
	assert.Equal(t, "QQ通知", confirmed["channel_name"])
	cid := int64(confirmed["channel_id"].(float64))
	row, err := env.db.GetChannel(context.Background(), cid)
	require.NoError(t, err)
	assert.Equal(t, "qqbot", row.Type)
	assert.True(t, row.Enabled)
	assert.Equal(t, store.ChannelModeBroadcast, row.Mode)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "1020", cfg["app_id"])
	assert.Equal(t, "QQ-SECRET-999", cfg["secret"])
	assert.Equal(t, "OPEN-QQ", cfg["openid"])
	assert.Equal(t, "OPEN-QQ", cfg["user_openid"])

	var rawDB string
	require.NoError(t, env.db.QueryRowContext(context.Background(), "SELECT config_json FROM channels WHERE id = ?", cid).Scan(&rawDB))
	assert.NotContains(t, rawDB, "QQ-SECRET-999")
	w, _, listRaw := qrReq(t, env.mux, http.MethodGet, "/api/v1/channels", env.token, "")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, listRaw, "QQ-SECRET-999")
}

func TestChannelQRCancelFlow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lite/create_bind_task":
			_, _ = w.Write([]byte(`{"retcode":0,"data":{"task_id":"task-cancel"}}`))
		case "/lite/poll_bind_result":
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
			_, _ = w.Write([]byte(`{"retcode":0,"data":{"status":0}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	env := newQRTestAPI(t, qrconnect.Options{
		QQBaseURL:      srv.URL,
		QQPollInterval: 5 * time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	w, started, raw := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/start", env.token, `{"type":"qqbot","name":"QQ取消"}`)
	require.Equal(t, http.StatusOK, w.Code, raw)
	sid := started["session_id"].(string)

	// verifying a session that is not awaiting a code is a 400
	w, parsed, _ := qrReq(t, env.mux, http.MethodPost, "/api/v1/channels/qr/"+sid+"/verify", env.token, `{"code":"123"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "verify", qrErrCode(parsed))

	for i := 0; i < 2; i++ {
		w, parsed, _ = qrReq(t, env.mux, http.MethodDelete, "/api/v1/channels/qr/"+sid, env.token, "")
		require.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "cancelled", parsed["status"])
	}
	cancelled, _ := waitQRStatus(t, env, sid, "cancelled")
	assert.NotContains(t, cancelled, "channel_id")

	rows, err := env.db.ListChannels(context.Background())
	require.NoError(t, err)
	assert.Empty(t, rows, "cancelled QR flow creates no channel")
}

func TestSaveQRChannelDirect(t *testing.T) {
	env := newQRTestAPI(t, qrconnect.Options{
		ClawBaseURL: "http://127.0.0.1:1",
		QQBaseURL:   "http://127.0.0.1:1",
	})
	ctx := context.Background()

	_, _, err := env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", Name: "x"}, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no credentials")

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot"}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", ChannelID: 999}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer exists")

	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "web", Type: "webhook", ConfigJSON: `{"url":"http://x"}`, Enabled: true,
	}))
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "badjson", Type: "clawbot", ConfigJSON: "not-json", Enabled: true,
	}))
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "", Type: "clawbot", ConfigJSON: `{}`, Enabled: true,
	}))
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "existing", Type: "clawbot", Mode: store.ChannelModeTemplate, Enabled: true,
		ConfigJSON: `{"bot_token":"old","session_ttl_hours":"6"}`,
	}))
	require.NoError(t, env.db.InsertChannel(ctx, &store.Channel{
		Name: "dup", Type: "webhook", ConfigJSON: `{"url":"http://x"}`, Enabled: true,
	}))
	rows, err := env.db.ListChannels(ctx)
	require.NoError(t, err)
	byName := map[string]store.Channel{}
	for _, r := range rows {
		byName[r.Name] = r
	}

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", ChannelID: byName["web"].ID}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is type webhook")

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", ChannelID: byName["badjson"].ID}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid JSON")

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", ChannelID: byName[""].ID}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no name")

	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", Name: "dup"}, map[string]string{"bot_token": "t"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
	assert.Contains(t, err.Error(), "dup")

	// update keeps mode and other fields, skips empty credential values
	id, name, err := env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "clawbot", ChannelID: byName["existing"].ID},
		map[string]string{"bot_token": "new", "openid": "NEW-OPEN", "ilink_bot_id": ""})
	require.NoError(t, err)
	assert.Equal(t, byName["existing"].ID, id)
	assert.Equal(t, "existing", name)
	row, err := env.db.GetChannel(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, store.ChannelModeTemplate, row.Mode)
	var cfg map[string]string
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "new", cfg["bot_token"])
	assert.Equal(t, "NEW-OPEN", cfg["openid"])
	assert.Equal(t, "6", cfg["session_ttl_hours"])
	_, hasBID := cfg["ilink_bot_id"]
	assert.False(t, hasBID, "empty credential values are omitted")

	// create skips empty credential values too
	newID, newName, err := env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "qqbot", Name: "fresh"},
		map[string]string{"app_id": "1", "secret": "S", "openid": ""})
	require.NoError(t, err)
	assert.Greater(t, newID, int64(0))
	assert.Equal(t, "fresh", newName)
	row, err = env.db.GetChannel(ctx, newID)
	require.NoError(t, err)
	cfg = map[string]string{}
	require.NoError(t, json.Unmarshal([]byte(row.ConfigJSON), &cfg))
	assert.Equal(t, "1", cfg["app_id"])
	_, hasOpenID := cfg["openid"]
	assert.False(t, hasOpenID)
	assert.True(t, row.Enabled)

	// update on a channel deleted after the flow started
	require.NoError(t, env.db.DeleteChannel(ctx, newID))
	_, _, err = env.h.saveQRChannel(ctx, qrconnect.SaveContext{Type: "qqbot", ChannelID: newID}, map[string]string{"secret": "S"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no longer exists")
}
