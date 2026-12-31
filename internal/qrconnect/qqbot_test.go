package qrconnect

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type qqRecorder struct {
	mu       sync.Mutex
	creates  []recordedReq
	polls    []recordedReq
	lastKey  string
	createFn func(call int, r *http.Request) (int, string)
	pollFn   func(call int, r *http.Request) (int, string)
}

type qqQRServer struct {
	srv *httptest.Server
	rec *qqRecorder
}

func newQQQRServer(t *testing.T, createFn, pollFn func(call int, r *http.Request) (int, string)) *qqQRServer {
	t.Helper()
	rec := &qqRecorder{createFn: createFn, pollFn: pollFn}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := recordedReq{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone()}
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&req.body)
		}
		switch r.URL.Path {
		case "/lite/create_bind_task":
			rec.mu.Lock()
			rec.creates = append(rec.creates, req)
			call := len(rec.creates)
			if k, ok := req.body["key"].(string); ok {
				rec.lastKey = k
			}
			rec.mu.Unlock()
			code, body := rec.createFn(call, r)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		case "/lite/poll_bind_result":
			rec.mu.Lock()
			rec.polls = append(rec.polls, req)
			call := len(rec.polls)
			rec.mu.Unlock()
			code, body := rec.pollFn(call, r)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return &qqQRServer{srv: srv, rec: rec}
}

func (r *qqRecorder) key() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastKey
}

func (r *qqRecorder) createReqs() []recordedReq {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedReq(nil), r.creates...)
}

func (r *qqRecorder) pollReqs() []recordedReq {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedReq(nil), r.polls...)
}

func encryptQQForTest(t *testing.T, keyB64, plain string) string {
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

func TestQQQRFlowBindAndDecrypt(t *testing.T) {
	call2Started := make(chan struct{})
	releaseCompleted := make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(releaseCompleted) }) }
	defer releaseFn()

	var qs *qqQRServer
	qs = newQQQRServer(t,
		func(call int, _ *http.Request) (int, string) {
			return 200, fmt.Sprintf(`{"retcode":0,"data":{"task_id":"task-%d"}}`, call)
		},
		func(call int, r *http.Request) (int, string) {
			switch call {
			case 1:
				select {
				case <-r.Context().Done():
					return 200, `{"retcode":0,"data":{"status":0}}`
				default:
				}
				return 200, `{"retcode":0,"data":{"status":1}}`
			case 2:
				startedOnce.Do(func() { close(call2Started) })
				select {
				case <-releaseCompleted:
				case <-r.Context().Done():
					return 200, `{"retcode":0,"data":{"status":0}}`
				}
				enc := encryptQQForTest(t, qs.rec.key(), "QQ-SECRET")
				return 200, `{"retcode":0,"data":{"status":2,"bot_appid":"1020","bot_encrypt_secret":"` + enc + `","user_openid":"OPEN1"}}`
			default:
				return 200, `{"retcode":0,"data":{"status":0}}`
			}
		})

	mgr := NewManager(Options{
		QQBaseURL:      qs.srv.URL,
		QQPollInterval: 2 * time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	saveCalls := 0
	var savedCreds map[string]string
	var savedMeta SaveContext
	mgr.SetSave(func(_ context.Context, meta SaveContext, c map[string]string) (int64, string, error) {
		saveCalls++
		savedMeta = meta
		savedCreds = c
		return 88, "我的QQ", nil
	})

	snap, err := mgr.Start(context.Background(), StartRequest{Type: "qqbot", Name: "QQ通道"})
	require.NoError(t, err)
	id := snap.SessionID
	assert.Equal(t, "qqbot", snap.Type)
	assert.Equal(t, StatusWait, snap.Status)
	assert.Equal(t, "https://q.qq.com/qqbot/openclaw/connect.html?task_id=task-1&source=mibeebell&_wv=2", snap.QRText)
	assert.True(t, strings.HasPrefix(snap.QRImage, "data:image/png;base64,"))

	select {
	case <-call2Started:
	case <-time.After(2 * time.Second):
		t.Fatal("second poll was not issued")
	}
	scanned, err := mgr.Get(id)
	require.NoError(t, err)
	assert.Equal(t, StatusScaned, scanned.Status)

	releaseFn()
	confirmed := waitStatus(t, mgr, id, StatusConfirmed)
	assert.Equal(t, int64(88), confirmed.ChannelID)
	assert.Equal(t, "我的QQ", confirmed.ChannelName)
	assert.Empty(t, confirmed.QRText)
	assert.Empty(t, confirmed.QRImage)
	assert.Equal(t, 1, saveCalls)
	assert.Equal(t, SaveContext{Type: "qqbot", Name: "QQ通道"}, savedMeta)
	assert.Equal(t, map[string]string{
		"app_id":      "1020",
		"secret":      "QQ-SECRET",
		"user_openid": "OPEN1",
		"openid":      "OPEN1",
	}, savedCreds)

	creates := qs.rec.createReqs()
	require.Len(t, creates, 1)
	c := creates[0]
	assert.Equal(t, http.MethodPost, c.method)
	assert.Equal(t, "/lite/create_bind_task", c.path)
	assert.Equal(t, "application/json", c.header.Get("Accept"))
	assert.Equal(t, "Mozilla/5.0 (QQBot/1.0)", c.header.Get("User-Agent"))
	assert.Contains(t, c.header.Get("Content-Type"), "application/json")
	keyStr, ok := c.body["key"].(string)
	require.True(t, ok)
	rawKey, err := base64.StdEncoding.DecodeString(keyStr)
	require.NoError(t, err)
	assert.Len(t, rawKey, 32)

	polls := qs.rec.pollReqs()
	require.GreaterOrEqual(t, len(polls), 2)
	for _, p := range polls[:2] {
		assert.Equal(t, http.MethodPost, p.method)
		assert.Equal(t, "/lite/poll_bind_result", p.path)
		assert.Equal(t, "Mozilla/5.0 (QQBot/1.0)", p.header.Get("User-Agent"))
		assert.Equal(t, "task-1", p.body["task_id"])
	}
}

func TestQQQRFlowTransientPollErrorsRetry(t *testing.T) {
	var qs *qqQRServer
	qs = newQQQRServer(t,
		func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"task_id":"task-t"}}`
		},
		func(call int, _ *http.Request) (int, string) {
			switch call {
			case 1:
				return 500, "temporary"
			case 2:
				return 200, `{"retcode":500,"msg":"busy"}`
			case 3:
				return 200, `{"retcode":0,"data":{"status":0}}`
			default:
				enc := encryptQQForTest(t, qs.rec.key(), "SEC-2")
				return 200, `{"retcode":0,"data":{"status":2,"bot_appid":"2001","bot_encrypt_secret":"` + enc + `"}}`
			}
		})
	mgr := NewManager(Options{
		QQBaseURL:      qs.srv.URL,
		QQPollInterval: 1 * time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	var creds map[string]string
	mgr.SetSave(func(_ context.Context, _ SaveContext, c map[string]string) (int64, string, error) {
		creds = c
		return 1, "qq", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "qqbot", Name: "qq"})
	require.NoError(t, err)
	waitStatus(t, mgr, snap.SessionID, StatusConfirmed)
	assert.Equal(t, map[string]string{"app_id": "2001", "secret": "SEC-2"}, creds, "no openid fields when user_openid is empty")
	assert.GreaterOrEqual(t, len(qs.rec.pollReqs()), 4)
}

func TestQQQRFlowExpiredRefreshesCap(t *testing.T) {
	qs := newQQQRServer(t,
		func(call int, _ *http.Request) (int, string) {
			return 200, fmt.Sprintf(`{"retcode":0,"data":{"task_id":"task-%d"}}`, call)
		},
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"status":3}}`
		})
	mgr := NewManager(Options{
		QQBaseURL:      qs.srv.URL,
		QQPollInterval: 1 * time.Millisecond,
		FlowTimeout:    5 * time.Second,
	})
	mgr.SetSave(func(context.Context, SaveContext, map[string]string) (int64, string, error) {
		t.Error("save must not be called for expired QR")
		return 0, "", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "qqbot", Name: "qq"})
	require.NoError(t, err)
	expired := waitStatus(t, mgr, snap.SessionID, StatusExpired)
	assert.Contains(t, expired.Message, "expired")
	assert.Len(t, qs.rec.createReqs(), 6, "initial task + 5 refreshes")
	assert.Len(t, qs.rec.pollReqs(), 6)
	assert.True(t, strings.Contains(expired.QRText, "task_id=task-6"), "latest refreshed QR is displayed: %s", expired.QRText)
}

func TestQQQRCreateErrors(t *testing.T) {
	run := func(t *testing.T, createFn func(int, *http.Request) (int, string), want string) {
		t.Helper()
		qs := newQQQRServer(t, createFn, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"status":0}}`
		})
		mgr := NewManager(Options{QQBaseURL: qs.srv.URL, QQPollInterval: time.Millisecond, FlowTimeout: time.Second})
		_, err := mgr.Start(context.Background(), StartRequest{Type: "qqbot", Name: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
	}
	t.Run("http error", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) { return 500, "down" }, "qqbot qr")
	})
	t.Run("retcode error", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":1,"msg":"bad"}`
		}, "retcode=1")
	})
	t.Run("missing task id", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{}}`
		}, "task_id")
	})
	t.Run("bad json", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) { return 200, "garbage" }, "decode")
	})
}

func TestQQQRCompletedAndRefreshErrors(t *testing.T) {
	run := func(t *testing.T, pollFn func(int, *http.Request) (int, string), createFn func(int, *http.Request) (int, string), want string) {
		t.Helper()
		if createFn == nil {
			createFn = func(int, *http.Request) (int, string) {
				return 200, `{"retcode":0,"data":{"task_id":"t-1"}}`
			}
		}
		qs := newQQQRServer(t, createFn, pollFn)
		mgr := NewManager(Options{QQBaseURL: qs.srv.URL, QQPollInterval: time.Millisecond, FlowTimeout: 5 * time.Second})
		mgr.SetSave(func(context.Context, SaveContext, map[string]string) (int64, string, error) {
			return 1, "x", nil
		})
		snap, err := mgr.Start(context.Background(), StartRequest{Type: "qqbot", Name: "x"})
		require.NoError(t, err)
		failed := waitStatus(t, mgr, snap.SessionID, StatusError)
		assert.Contains(t, failed.Message, want)
	}

	t.Run("completed without credentials", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"status":2}}`
		}, nil, "without credentials")
	})
	t.Run("invalid encrypted encoding", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"status":2,"bot_appid":"1","bot_encrypt_secret":"!!!not-b64"}}`
		}, nil, "invalid encrypted secret encoding")
	})
	t.Run("tampered ciphertext", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			bad := base64.StdEncoding.EncodeToString(make([]byte, 40))
			return 200, `{"retcode":0,"data":{"status":2,"bot_appid":"1","bot_encrypt_secret":"` + bad + `"}}`
		}, nil, "decrypt failed")
	})
	t.Run("expired refresh create fails", func(t *testing.T) {
		run(t, func(int, *http.Request) (int, string) {
			return 200, `{"retcode":0,"data":{"status":3}}`
		}, func(call int, _ *http.Request) (int, string) {
			if call == 1 {
				return 200, `{"retcode":0,"data":{"task_id":"t-1"}}`
			}
			return 500, "down"
		}, "qqbot qr")
	})
}

func TestDecryptQQSecret(t *testing.T) {
	keyRaw := make([]byte, 32)
	for i := range keyRaw {
		keyRaw[i] = byte(i + 1)
	}
	keyB64 := base64.StdEncoding.EncodeToString(keyRaw)

	for _, plain := range []string{"s", "qq-secret-value", strings.Repeat("x", 200)} {
		enc := encryptQQForTest(t, keyB64, plain)
		got, err := decryptQQSecret(enc, keyB64)
		require.NoError(t, err)
		assert.Equal(t, plain, got)
	}

	_, err := decryptQQSecret("abc", "not-base64!")
	assert.Error(t, err)
	_, err = decryptQQSecret("abc", base64.StdEncoding.EncodeToString([]byte("short")))
	assert.Error(t, err)
	_, err = decryptQQSecret("not-base64!", keyB64)
	assert.Error(t, err)
	_, err = decryptQQSecret(base64.StdEncoding.EncodeToString(make([]byte, 10)), keyB64)
	assert.Error(t, err, "too short")

	enc := encryptQQForTest(t, keyB64, "secret")
	raw, err := base64.StdEncoding.DecodeString(enc)
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0xff
	_, err = decryptQQSecret(base64.StdEncoding.EncodeToString(raw), keyB64)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decrypt failed")

	otherKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	_, err = decryptQQSecret(enc, otherKey)
	require.Error(t, err)
	// empty plaintext is rejected
	emptyEnc := encryptQQForTest(t, keyB64, "")
	_, err = decryptQQSecret(emptyEnc, keyB64)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too short")
}

func TestQQHeadersAndConnectURL(t *testing.T) {
	h := qqQRHeaders()
	assert.Equal(t, "application/json", h["Accept"])
	assert.Equal(t, "Mozilla/5.0 (QQBot/1.0)", h["User-Agent"])
	assert.Len(t, h, 2)

	assert.Equal(t, "https://q.qq.com/qqbot/openclaw/connect.html?task_id=a+b%26c&source=mibeebell&_wv=2",
		buildQQConnectURL("a b&c"))

}
