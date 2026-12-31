package qrconnect

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClawQRFlowVerifyAndConfirm(t *testing.T) {
	releaseFirst := make(chan struct{})
	releaseNeedVerify := make(chan struct{})
	var releaseOnce, releaseNeedOnce sync.Once
	releaseFirstFn := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
	releaseNeedFn := func() { releaseNeedOnce.Do(func() { close(releaseNeedVerify) }) }
	defer releaseFirstFn()
	defer releaseNeedFn()

	var srvB *httptest.Server
	var bMu sync.Mutex
	var bReqs []recordedReq
	srvB = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/get_qrcode_status" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rec := recordedReq{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone()}
		bMu.Lock()
		bReqs = append(bReqs, rec)
		call := len(bReqs)
		bMu.Unlock()
		switch call {
		case 1:
			select {
			case <-releaseNeedVerify:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"status":"need_verifycode"}`))
		case 2:
			_, _ = w.Write([]byte(`{"status":"need_verifycode"}`))
		case 3:
			_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"BT","ilink_bot_id":"BID","baseurl":"https://gw.example/","ilink_user_id":"U-WX"}`))
		default:
			_, _ = w.Write([]byte(`{"status":"wait"}`))
		}
	}))
	t.Cleanup(srvB.Close)

	srvA := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC1","qrcode_img_content":"https://qr/QC1"}`
		},
		func(call int, r *http.Request) (int, string) {
			switch call {
			case 1:
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return 200, `{"status":"wait"}`
				}
				return 200, `{"status":"wait"}`
			case 2:
				return 200, fmt.Sprintf(`{"status":"scaned_but_redirect","redirect_host":"%s"}`, srvB.URL)
			default:
				return 200, `{"status":"wait"}`
			}
		})

	mgr := NewManager(Options{
		ClawBaseURL:     srvA.srv.URL,
		ClawPollTimeout: 2 * time.Second,
		ClawRetryDelay:  time.Millisecond,
		FlowTimeout:     5 * time.Second,
	})
	saveCalls := 0
	var savedMeta SaveContext
	var savedCreds map[string]string
	mgr.SetSave(func(_ context.Context, meta SaveContext, creds map[string]string) (int64, string, error) {
		saveCalls++
		savedMeta = meta
		savedCreds = creds
		return 77, "我的微信", nil
	})

	snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", ChannelID: 5, Name: "目标微信"})
	require.NoError(t, err)
	id := snap.SessionID
	assert.NotEmpty(t, id)
	assert.Equal(t, "clawbot", snap.Type)
	assert.Equal(t, StatusWait, snap.Status)
	assert.Equal(t, "https://qr/QC1", snap.QRText)
	assert.True(t, strings.HasPrefix(snap.QRImage, "data:image/png;base64,"))
	assert.Zero(t, snap.ExpiresAt)

	assert.ErrorIs(t, mgr.Verify(id, "   "), ErrBadRequest)
	assert.ErrorIs(t, mgr.Verify(id, "123"), ErrNotAwaitingCode)

	releaseFirstFn()
	waitStatus(t, mgr, id, StatusScaned)
	mid, err := mgr.Get(id)
	require.NoError(t, err)
	assert.Equal(t, "https://qr/QC1", mid.QRText)
	assert.Empty(t, mid.Message)

	releaseNeedFn()
	waitStatus(t, mgr, id, StatusNeedVerifyCode)
	require.NoError(t, mgr.Verify(id, "123456"))
	eventually(t, 2*time.Second, func() bool {
		s, err := mgr.Get(id)
		return err == nil && s.Status == StatusNeedVerifyCode && strings.Contains(s.Message, "incorrect")
	}, "wrong code message")
	require.NoError(t, mgr.Verify(id, "654321"))

	confirmed := waitStatus(t, mgr, id, StatusConfirmed)
	assert.Equal(t, int64(77), confirmed.ChannelID)
	assert.Equal(t, "我的微信", confirmed.ChannelName)
	assert.Empty(t, confirmed.QRImage)
	assert.Empty(t, confirmed.QRText)
	assert.Empty(t, confirmed.Message)
	assert.Equal(t, 1, saveCalls)
	assert.Equal(t, SaveContext{Type: "clawbot", ChannelID: 5, Name: "目标微信"}, savedMeta)
	assert.Equal(t, map[string]string{
		"bot_token":     "BT",
		"ilink_bot_id":  "BID",
		"baseurl":       "https://gw.example",
		"ilink_user_id": "U-WX",
		"openid":        "U-WX",
	}, savedCreds)

	// confirmed session is terminal: verify rejected, cancel leaves it confirmed
	assert.ErrorIs(t, mgr.Verify(id, "1"), ErrNotAwaitingCode)
	afterCancel, err := mgr.Cancel(id)
	require.NoError(t, err)
	assert.Equal(t, StatusConfirmed, afterCancel.Status)
	assert.Equal(t, int64(77), afterCancel.ChannelID)
	assert.Equal(t, 1, saveCalls)

	// fetch request contract
	fetches := srvA.fetches()
	require.Len(t, fetches, 1)
	f := fetches[0]
	assert.Equal(t, http.MethodPost, f.method)
	assert.Equal(t, "/ilink/bot/get_bot_qrcode", f.path)
	assert.Equal(t, []string{"3"}, f.query["bot_type"])
	assert.Equal(t, "bot", f.header.Get("iLink-App-Id"))
	assert.Equal(t, "196608", f.header.Get("iLink-App-ClientVersion"))
	assert.Equal(t, "ilink_bot_token", f.header.Get("AuthorizationType"))
	assert.Empty(t, f.header.Get("Authorization"), "QR fetch has no bot token")
	assert.Contains(t, f.header.Get("Content-Type"), "application/json")
	uinRaw, err := base64.StdEncoding.DecodeString(f.header.Get("X-WECHAT-UIN"))
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9]+$", string(uinRaw))
	list, ok := f.body["local_token_list"].([]any)
	require.True(t, ok)
	assert.Empty(t, list)

	// status polling uses only the common headers; initial base then redirect base
	statusA := srvA.statuses()
	require.GreaterOrEqual(t, len(statusA), 2)
	for _, rec := range statusA {
		assert.Equal(t, http.MethodGet, rec.method)
		assert.Equal(t, "QC1", rec.query["qrcode"][0])
		assert.Equal(t, "bot", rec.header.Get("iLink-App-Id"))
		assert.Equal(t, "196608", rec.header.Get("iLink-App-ClientVersion"))
		assert.Empty(t, rec.header.Get("Authorization"))
		assert.Empty(t, rec.header.Get("AuthorizationType"))
	}
	bMu.Lock()
	statuses := append([]recordedReq(nil), bReqs...)
	bMu.Unlock()
	require.Len(t, statuses, 3)
	assert.Equal(t, "QC1", statuses[0].query["qrcode"][0])
	assert.Empty(t, statuses[0].query["verify_code"])
	assert.Equal(t, []string{"123456"}, statuses[1].query["verify_code"])
	assert.Equal(t, []string{"654321"}, statuses[2].query["verify_code"])
}

func TestClawQRFlowScanedClearsPendingCode(t *testing.T) {
	releaseThird := make(chan struct{})
	var once sync.Once
	releaseFn := func() { once.Do(func() { close(releaseThird) }) }
	defer releaseFn()

	srv := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(call int, r *http.Request) (int, string) {
			switch call {
			case 1:
				return 200, `{"status":"need_verifycode"}`
			case 2:
				return 200, `{"status":"scaned"}`
			case 3:
				select {
				case <-releaseThird:
				case <-r.Context().Done():
					return 200, `{"status":"wait"}`
				}
				return 200, `{"status":"need_verifycode"}`
			case 4:
				return 200, `{"status":"confirmed","bot_token":"BT2"}`
			default:
				return 200, `{"status":"wait"}`
			}
		})
	mgr := NewManager(Options{
		ClawBaseURL:     srv.srv.URL,
		ClawPollTimeout: 2 * time.Second,
		ClawRetryDelay:  time.Millisecond,
		FlowTimeout:     5 * time.Second,
	})
	var creds map[string]string
	mgr.SetSave(func(_ context.Context, _ SaveContext, c map[string]string) (int64, string, error) {
		creds = c
		return 1, "ws", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "ws"})
	require.NoError(t, err)
	id := snap.SessionID

	waitStatus(t, mgr, id, StatusNeedVerifyCode)
	require.NoError(t, mgr.Verify(id, "111"))
	scanned := waitStatus(t, mgr, id, StatusScaned)
	assert.Empty(t, scanned.Message, "scaned clears the bad-code message")

	// third poll is blocked in the handler; its captured query already exists
	eventually(t, 2*time.Second, func() bool {
		reqs := srv.statuses()
		return len(reqs) >= 3
	}, "third status poll issued")
	reqs := srv.statuses()
	assert.Equal(t, []string{"111"}, reqs[1].query["verify_code"])
	assert.Empty(t, reqs[2].query["verify_code"], "scaned drops the pending verification code")

	releaseFn()
	again := waitStatus(t, mgr, id, StatusNeedVerifyCode)
	assert.Empty(t, again.Message, "a fresh need_verifycode is not reported as a wrong code")
	require.NoError(t, mgr.Verify(id, "222"))
	waitStatus(t, mgr, id, StatusConfirmed)
	assert.Equal(t, map[string]string{"bot_token": "BT2"}, creds, "optional confirmation fields omitted when empty")
}

func TestClawQRFlowExpiredAndBlockedRefreshCap(t *testing.T) {
	for _, tc := range []struct {
		wire    string
		want    Status
		msgPart string
	}{
		{"expired", StatusExpired, "expired"},
		{"verify_code_blocked", StatusBlocked, "blocked"},
	} {
		t.Run(tc.wire, func(t *testing.T) {
			var fetchCount atomic.Int32
			srv := newClawQRServer(t,
				func(call int, _ *http.Request) (int, string) {
					fetchCount.Store(int32(call))
					return 200, fmt.Sprintf(`{"qrcode":"QC-%d","qrcode_img_content":"qr-%d"}`, call, call)
				},
				func(_ int, _ *http.Request) (int, string) {
					return 200, fmt.Sprintf(`{"status":"%s"}`, tc.wire)
				})
			mgr := NewManager(Options{
				ClawBaseURL:    srv.srv.URL,
				ClawRetryDelay: time.Millisecond,
				FlowTimeout:    5 * time.Second,
			})
			mgr.SetSave(func(context.Context, SaveContext, map[string]string) (int64, string, error) {
				t.Error("save must not be called for terminal QR failures")
				return 0, "", nil
			})
			snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
			require.NoError(t, err)
			final := waitStatus(t, mgr, snap.SessionID, tc.want)
			assert.Contains(t, final.Message, tc.msgPart)
			assert.Equal(t, int32(4), fetchCount.Load(), "initial QR + 3 refreshes before giving up")
			assert.Equal(t, "qr-4", final.QRText)
		})
	}
}

func TestClawQRFlowBindedRedirect(t *testing.T) {
	var fetches atomic.Int32
	srv := newClawQRServer(t,
		func(call int, _ *http.Request) (int, string) {
			fetches.Store(int32(call))
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"status":"binded_redirect"}`
		})
	mgr := NewManager(Options{ClawBaseURL: srv.srv.URL, ClawRetryDelay: time.Millisecond, FlowTimeout: 5 * time.Second})
	mgr.SetSave(func(context.Context, SaveContext, map[string]string) (int64, string, error) {
		t.Error("save must not run for binded_redirect")
		return 0, "", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
	require.NoError(t, err)
	blocked := waitStatus(t, mgr, snap.SessionID, StatusBlocked)
	assert.Contains(t, blocked.Message, "already bound")
	assert.Equal(t, int32(1), fetches.Load())
}

func TestClawQRFlowUnknownStatusKeepsWaiting(t *testing.T) {
	srv := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(call int, _ *http.Request) (int, string) {
			switch call {
			case 1:
				return 200, `{"status":""}`
			case 2:
				return 200, `{"status":"mystery"}`
			default:
				return 200, `{"status":"confirmed","bot_token":"BT3"}`
			}
		})
	mgr := NewManager(Options{ClawBaseURL: srv.srv.URL, ClawRetryDelay: time.Millisecond, FlowTimeout: 5 * time.Second})
	var creds map[string]string
	mgr.SetSave(func(_ context.Context, _ SaveContext, c map[string]string) (int64, string, error) {
		creds = c
		return 1, "x", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
	require.NoError(t, err)
	waitStatus(t, mgr, snap.SessionID, StatusConfirmed)
	assert.Equal(t, map[string]string{"bot_token": "BT3"}, creds)
	assert.GreaterOrEqual(t, len(srv.statuses()), 3)
}

func TestClawQRFlowPollErrorsRetry(t *testing.T) {
	srv := newClawQRServer(t,
		func(_ int, _ *http.Request) (int, string) {
			return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
		},
		func(call int, _ *http.Request) (int, string) {
			switch call {
			case 1:
				time.Sleep(150 * time.Millisecond) // exceeds ClawPollTimeout -> client timeout
				return 200, `{"status":"wait"}`
			case 2:
				return 500, "down"
			default:
				return 200, `{"status":"confirmed","bot_token":"BT4"}`
			}
		})
	mgr := NewManager(Options{
		ClawBaseURL:     srv.srv.URL,
		ClawPollTimeout: 30 * time.Millisecond,
		ClawRetryDelay:  time.Millisecond,
		FlowTimeout:     5 * time.Second,
	})
	var creds map[string]string
	mgr.SetSave(func(_ context.Context, _ SaveContext, c map[string]string) (int64, string, error) {
		creds = c
		return 1, "x", nil
	})
	snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
	require.NoError(t, err)
	waitStatus(t, mgr, snap.SessionID, StatusConfirmed)
	assert.Equal(t, map[string]string{"bot_token": "BT4"}, creds)
	assert.GreaterOrEqual(t, len(srv.statuses()), 3)
}

func TestClawQRStartAndFlowErrors(t *testing.T) {
	runStartError := func(t *testing.T, fetchFn func(int, *http.Request) (int, string), want string) {
		t.Helper()
		srv := newClawQRServer(t, fetchFn, func(_ int, _ *http.Request) (int, string) {
			return 200, `{"status":"wait"}`
		})
		mgr := NewManager(Options{ClawBaseURL: srv.srv.URL, ClawRetryDelay: time.Millisecond, FlowTimeout: time.Second})
		_, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
	}

	t.Run("fetch http error", func(t *testing.T) {
		runStartError(t, func(int, *http.Request) (int, string) {
			return 500, "boom"
		}, "clawbot qr")
	})
	t.Run("fetch ret error", func(t *testing.T) {
		runStartError(t, func(int, *http.Request) (int, string) {
			return 200, `{"ret":1,"errmsg":"busy"}`
		}, "ret=1")
	})
	t.Run("fetch errcode error", func(t *testing.T) {
		runStartError(t, func(int, *http.Request) (int, string) {
			return 200, `{"errcode":2,"errmsg":"nope"}`
		}, "errcode=2")
	})
	t.Run("fetch missing fields", func(t *testing.T) {
		runStartError(t, func(int, *http.Request) (int, string) {
			return 200, `{"ret":0}`
		}, "missing qrcode")
	})
	t.Run("fetch bad json", func(t *testing.T) {
		runStartError(t, func(int, *http.Request) (int, string) {
			return 200, "garbage"
		}, "decode")
	})

	runFlowError := func(t *testing.T, statusFn func(int, *http.Request) (int, string), save SaveFunc, want string) {
		t.Helper()
		srv := newClawQRServer(t,
			func(_ int, _ *http.Request) (int, string) {
				return 200, `{"qrcode":"QC","qrcode_img_content":"https://qr/QC"}`
			}, statusFn)
		mgr := NewManager(Options{
			ClawBaseURL:     srv.srv.URL,
			ClawPollTimeout: time.Second,
			ClawRetryDelay:  time.Millisecond,
			FlowTimeout:     5 * time.Second,
		})
		if save != nil {
			mgr.SetSave(save)
		}
		snap, err := mgr.Start(context.Background(), StartRequest{Type: "clawbot", Name: "x"})
		require.NoError(t, err)
		failed := waitStatus(t, mgr, snap.SessionID, StatusError)
		assert.Contains(t, failed.Message, want)
	}

	t.Run("confirmed missing token", func(t *testing.T) {
		runFlowError(t, func(int, *http.Request) (int, string) {
			return 200, `{"status":"confirmed"}`
		}, nil, "bot_token")
	})
	t.Run("save not configured", func(t *testing.T) {
		runFlowError(t, func(int, *http.Request) (int, string) {
			return 200, `{"status":"confirmed","bot_token":"BT"}`
		}, nil, "channel storage is not configured")
	})
	t.Run("save failure", func(t *testing.T) {
		runFlowError(t, func(int, *http.Request) (int, string) {
			return 200, `{"status":"confirmed","bot_token":"BT"}`
		}, func(context.Context, SaveContext, map[string]string) (int64, string, error) {
			return 0, "", errors.New("db down")
		}, "db down")
	})
}

func TestClawQRHelpers(t *testing.T) {
	assert.Equal(t, "", clawRedirectBase(""))
	assert.Equal(t, "", clawRedirectBase("   "))
	assert.Equal(t, "https://ilinkai.weixin.qq.com", clawRedirectBase("ilinkai.weixin.qq.com/"))
	assert.Equal(t, "https://x.example", clawRedirectBase("https://x.example/"))
	assert.Equal(t, "http://127.0.0.1:9", clawRedirectBase("http://127.0.0.1:9"))

	common := clawQRCommonHeaders()
	assert.Equal(t, "bot", common["iLink-App-Id"])
	assert.Equal(t, "196608", common["iLink-App-ClientVersion"])
	assert.Len(t, common, 2)

	post := clawQRPostHeaders()
	assert.Equal(t, "ilink_bot_token", post["AuthorizationType"])
	assert.Empty(t, post["Authorization"])
	raw, err := base64.StdEncoding.DecodeString(post["X-WECHAT-UIN"])
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9]+$", string(raw))

	// waitVerifyCode delivers queued codes and gives up on context cancel
	ch := make(chan string, 1)
	ch <- "999"
	code, ok := waitVerifyCode(context.Background(), ch)
	assert.True(t, ok)
	assert.Equal(t, "999", code)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ok = waitVerifyCode(ctx, make(chan string))
	assert.False(t, ok)

}
