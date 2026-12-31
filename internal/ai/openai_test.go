package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func chatSrv(t *testing.T, fn http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fn)
	t.Cleanup(srv.Close)
	return srv
}

func TestOpenAICompatParsesEnrichment(t *testing.T) {
	srv := chatSrv(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer sk-test", r.Header.Get("Authorization"))
		var req map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "deepseek-chat", req["model"])
		msgs := req["messages"].([]any)
		user := msgs[1].(map[string]any)["content"].(string)
		assert.Contains(t, user, `"source_ref":"cam-1"`, "event context travels in the user message")
		assert.Contains(t, user, `"dedup_count":3`)
		assert.Contains(t, user, `"resolved":false`)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"分析如下：\n{\"summary\":\"客厅摄像头夜间高频失联，疑似供电问题\",\"severity_hint\":\"warning\",\"tags\":{\"pattern\":\"夜间高频\",\"confidence\":\"中\"},\"cluster_hint\":\"power-zone-a\"}"}}]}`))
	})

	a := NewOpenAICompat(ProviderConfig{Name: "ds", BaseURL: srv.URL + "/v1",
		APIKey: "sk-test", Model: "deepseek-chat"})
	assert.Equal(t, "openai_compat/ds", a.Name())
	assert.Equal(t, 2, a.Tier())

	enr, err := a.Analyze(context.Background(), &bellapi.Event{
		Source: "mibee-nvr", SourceRef: "cam-1", Type: "device_lost",
		Severity: "critical", Title: "失联", Body: "b", DedupCount: 3, DedupKey: "dk",
	})
	require.NoError(t, err)
	assert.Equal(t, "客厅摄像头夜间高频失联，疑似供电问题", enr.Summary)
	assert.Equal(t, "warning", enr.SeverityHint)
	assert.Equal(t, "夜间高频", enr.Tags["pattern"])
	assert.Equal(t, "power-zone-a", enr.ClusterHint)
}

func TestOpenAICompatMarksResolvedEvents(t *testing.T) {
	srv := chatSrv(t, func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		msgs := req["messages"].([]any)
		system := msgs[0].(map[string]any)["content"].(string)
		user := msgs[1].(map[string]any)["content"].(string)
		assert.Contains(t, system, "恢复事件", "the prompt tells the model how to summarize a recovery")
		assert.Contains(t, user, `"resolved":true`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"NVR-01 的 cam-1 已恢复正常\"}"}}]}`))
	})
	a := NewOpenAICompat(ProviderConfig{Name: "ds", BaseURL: srv.URL, Model: "m"})
	now := time.Now()
	enr, err := a.Analyze(context.Background(), &bellapi.Event{
		Source: "mibee-nvr", SourceRef: "cam-1", Type: "health.restored",
		Severity: "info", Title: "摄像头恢复", Body: "b", ResolvedAt: &now,
	})
	require.NoError(t, err)
	assert.Equal(t, "NVR-01 的 cam-1 已恢复正常", enr.Summary)
}

func TestOpenAICompatFailures(t *testing.T) {
	ev := &bellapi.Event{Source: "s", Type: "t", Severity: "info", Title: "x"}

	t.Run("non-200", func(t *testing.T) {
		srv := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
		a := NewOpenAICompat(ProviderConfig{Name: "x", BaseURL: srv.URL, Model: "m"})
		_, err := a.Analyze(context.Background(), ev)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "503")
	})

	t.Run("no json in output", func(t *testing.T) {
		srv := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"模型拒绝回答"}}]}`))
		})
		a := NewOpenAICompat(ProviderConfig{Name: "x", BaseURL: srv.URL, Model: "m"})
		_, err := a.Analyze(context.Background(), ev)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no JSON")
	})

	t.Run("empty choices", func(t *testing.T) {
		srv := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[]}`))
		})
		a := NewOpenAICompat(ProviderConfig{Name: "x", BaseURL: srv.URL, Model: "m"})
		_, err := a.Analyze(context.Background(), ev)
		require.Error(t, err)
	})

	t.Run("timeout enforced", func(t *testing.T) {
		srv := chatSrv(t, func(w http.ResponseWriter, _ *http.Request) { time.Sleep(400 * time.Millisecond) })
		a := NewOpenAICompat(ProviderConfig{Name: "slow", BaseURL: srv.URL, Model: "m", Timeout: 100 * time.Millisecond})
		start := time.Now()
		_, err := a.Analyze(context.Background(), ev)
		require.Error(t, err)
		assert.Less(t, time.Since(start), 350*time.Millisecond)
	})
}

func TestParseEnrichment(t *testing.T) {
	e, err := parseEnrichment("```json\n{\"summary\":\"s\"}\n```")
	require.NoError(t, err)
	assert.Equal(t, "s", e.Summary)

	_, err = parseEnrichment("plain text")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no JSON")
}
