package api

// 覆盖率提升批次 7（最终收尾）：通知中心子资源、事件详情/反馈、session、
// silences 写入各分支（duration/ends_at/cron/@命名区间）、AI 相关端点守卫、
// X-Bell-Actor 主体覆盖头。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func TestNotificationsSubResources(t *testing.T) {
	db, h, token := newTestAPI(t)

	// read-all 走 POST-only 分支（GET 应 405）
	w, _ := get(t, h, token, "/api/v1/notifications/read-all")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications/read-all", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, req)
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Contains(t, w2.Body.String(), "read")

	// 空 id → 400
	w3, _ := get(t, h, token, "/api/v1/notifications/")
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Contains(t, w3.Body.String(), "bad_id")

	// 非法动作组合 → 405
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notifications/n-xyz/read", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w4.Code)

	// 不存在的通知标记已读 → 404
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications/n-xyz/read", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w5 := httptest.NewRecorder()
	h.ServeHTTP(w5, req)
	assert.Equal(t, http.StatusNotFound, w5.Code)

	// 真实通知 → 标记已读成功
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: "ev-n1", Source: "t", Type: "x", Severity: bellapi.SeverityError,
		Title: "e", DedupKey: "dk", FiredAt: time.Now(),
	}))
	require.NoError(t, db.InsertNotification(context.Background(), quickNotif("n1", "ev-n1")))
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications/n1/read", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w6 := httptest.NewRecorder()
	h.ServeHTTP(w6, req)
	require.Equal(t, http.StatusOK, w6.Code)
	assert.Contains(t, w6.Body.String(), "read")
}

// quickNotif 构造最小可入库通知。
func quickNotif(id, eventID string) *store.Notification {
	return &store.Notification{ID: id, EventID: eventID, Severity: "error", Title: "t", Body: "b"}
}

func TestEventsDetailAndFeedback(t *testing.T) {
	db, h, token := newTestAPI(t)

	// 空 id → 400
	w, _ := get(t, h, token, "/api/v1/events/")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 单事件 GET（不存在 → 404）
	w2, _ := get(t, h, token, "/api/v1/events/ev-x")
	assert.Equal(t, http.StatusNotFound, w2.Code)

	// 反馈动作非法 → 400
	req := httptest.NewRequest(http.MethodPost, "/api/v1/events/ev-x/feedback",
		strings.NewReader(`{"action":"like"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w3 := httptest.NewRecorder()
	h.ServeHTTP(w3, req)
	assert.Equal(t, http.StatusBadRequest, w3.Code)
	assert.Contains(t, w3.Body.String(), "confirm|false_positive|ack")

	// 动作合法但事件不存在 → 404
	req = httptest.NewRequest(http.MethodPost, "/api/v1/events/ev-x/feedback",
		strings.NewReader(`{"action":"confirm","actor":"bob"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w4 := httptest.NewRecorder()
	h.ServeHTTP(w4, req)
	assert.Equal(t, http.StatusNotFound, w4.Code)

	// 全链路：事件 + 通知 → 反馈落库
	require.NoError(t, db.InsertEvent(context.Background(), &bellapi.Event{
		ID: "ev-f1", Source: "t", Type: "x", Severity: bellapi.SeverityError,
		Title: "e", DedupKey: "dk1", FiredAt: time.Now(),
	}))
	require.NoError(t, db.InsertNotification(context.Background(), quickNotif("n-f1", "ev-f1")))
	w5, body := get(t, h, token, "/api/v1/events/ev-f1")
	require.Equal(t, http.StatusOK, w5.Code)
	assert.Contains(t, body, "ID")

	req = httptest.NewRequest(http.MethodPost, "/api/v1/events/ev-f1/feedback",
		strings.NewReader(`{"action":"ack","actor":"bob"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w6 := httptest.NewRecorder()
	h.ServeHTTP(w6, req)
	require.Equal(t, http.StatusOK, w6.Code)
	assert.Contains(t, w6.Body.String(), "recorded")

	// GET /{id}/feedback → 405
	req = httptest.NewRequest(http.MethodGet, "/api/v1/events/ev-f1/feedback", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w7 := httptest.NewRecorder()
	h.ServeHTTP(w7, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w7.Code)
}

func TestSessionViaJWT(t *testing.T) {
	_, h, token := newTestAPI(t)
	w, body := get(t, h, token, "/api/v1/auth/session")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "jwt", body["via"])
	assert.Equal(t, true, body["admin"])
}

func TestActorHeaderOverridesPrincipal(t *testing.T) {
	_, h, token := newTestAPI(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/notifications", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Bell-Actor", "ops-oncall")
	req.Header.Set("X-Bell-Scope", "operator")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "主体覆盖头不应影响正常鉴权")
}

func TestSilenceWriteBranches(t *testing.T) {
	_, h, token := newTestAPI(t)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/silences", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// duration 非法 → 400
	w := post(`{"match":{"source":"nvr"},"duration":"xx"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "bad_duration")

	// duration 合法 → 201
	w = post(`{"match":{"source":"nvr"},"duration":"30m"}`)
	require.Equal(t, http.StatusCreated, w.Code)

	// ends_at 早于 starts（默认现在）→ 400 bad_window
	w = post(`{"match":{"source":"nvr"},"ends_at":1000}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "bad_window")

	// cron 日窗口合法 → 201
	w = post(`{"match":{"source":"nvr"},"cron":"23:00-07:00"}`)
	require.Equal(t, http.StatusCreated, w.Code)

	// cron 非法格式 → 400
	w = post(`{"match":{"source":"nvr"},"cron":"nonsense"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "bad_cron")

	// cron @未命名区间 → 400
	w = post(`{"match":{"source":"nvr"},"cron":"@nope"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "unknown mute interval")
}

func TestAICorrelateGuards(t *testing.T) {
	_, h, token := newTestAPI(t)

	// POST → 405
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ai/correlate", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// hours 超上限 → 钳到 720 并 200
	w2, body := get(t, h, token, "/api/v1/ai/correlate?hours=99999")
	require.Equal(t, http.StatusOK, w2.Code)
	assert.Equal(t, float64(720), body["hours"])

	// hours 非法 → 默认 24
	w3, body3 := get(t, h, token, "/api/v1/ai/correlate?hours=abc")
	require.Equal(t, http.StatusOK, w3.Code)
	assert.Equal(t, float64(24), body3["hours"])
}

func TestAIQueryMethodGuard(t *testing.T) {
	_, mux, token := newQueryAPI(t, nil)

	// GET → 405（POST-only）
	req := httptest.NewRequest(http.MethodGet, "/api/v1/ai/query", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
