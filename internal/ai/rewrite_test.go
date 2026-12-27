package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewRewriterDisabledReturnsNil(t *testing.T) {
	p := fakeL2(t, `{}`)
	assert.Nil(t, NewRewriter(RewriteConfig{Enabled: false}, []*OpenAICompat{p}), "off by default")
	assert.Nil(t, NewRewriter(RewriteConfig{Enabled: true}, nil), "no providers = off")
}

func TestRewriterReplacesTextOnly(t *testing.T) {
	p := fakeL2(t, "```json\n{\"title\":\"客厅摄像头离线，请检查电源\",\"body\":\"已失联 10 分钟；恢复后会自动发Resolved。\"}\n```")
	rw := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{p})
	require.NotNil(t, rw)
	orig := bellapi.RenderedMessage{
		Title: "device_lost cam-1", Body: "raw template body", Severity: "error",
		Markdown: true, Lang: "zh-CN", SnapshotURL: "http://x/1.jpg", EventID: "e1", DedupKey: "dk",
	}
	out, ok := rw.Rewrite(context.Background(), orig, "", "")
	require.True(t, ok)
	assert.Equal(t, "客厅摄像头离线，请检查电源", out.Title)
	assert.Contains(t, out.Body, "10 分钟")
	// everything but the text carries over untouched
	assert.Equal(t, orig.Severity, out.Severity)
	assert.Equal(t, orig.SnapshotURL, out.SnapshotURL)
	assert.Equal(t, orig.Markdown, out.Markdown)
	assert.Equal(t, orig.Lang, out.Lang)
	assert.Equal(t, orig.EventID, out.EventID)
	assert.Equal(t, orig.DedupKey, out.DedupKey)
}

func TestRewriterDegradesToOriginalOnError(t *testing.T) {
	bad := NewOpenAICompat(ProviderConfig{Name: "bad", BaseURL: "http://127.0.0.1:1", Model: "m", Timeout: 300 * time.Millisecond})
	rw := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{bad})
	orig := bellapi.RenderedMessage{Title: "T", Body: "B"}
	out, ok := rw.Rewrite(context.Background(), orig, "", "")
	assert.False(t, ok)
	assert.Equal(t, orig, out, "failure must return the original unchanged")
}

func TestRewriterRejectsEmptyOrGarbage(t *testing.T) {
	empty := fakeL2(t, `{"title":"  ","body":"b"}`)
	rw := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{empty})
	_, ok := rw.Rewrite(context.Background(), bellapi.RenderedMessage{Title: "T", Body: "B"}, "", "")
	assert.False(t, ok, "blank rewrite is rejected — never send an empty title")

	garbage := fakeL2(t, "no json here")
	rw2 := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{garbage})
	_, ok = rw2.Rewrite(context.Background(), bellapi.RenderedMessage{Title: "T", Body: "B"}, "", "")
	assert.False(t, ok)
}

// recordingFakeL2 answers like fakeL2 but captures the system prompt of the
// last Chat call (per-channel style assertions, #68).
type recordingFakeL2 struct {
	*OpenAICompat
	mu       sync.Mutex
	lastSys  string
	response string
}

func newRecordingFakeL2(t *testing.T, response string) *recordingFakeL2 {
	t.Helper()
	rec := &recordingFakeL2{response: response}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		rec.mu.Lock()
		for _, m := range body.Messages {
			if m.Role == "system" {
				rec.lastSys = m.Content
			}
		}
		rec.mu.Unlock()
		payload, _ := json.Marshal(rec.response)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":` + string(payload) + `}}]}`))
	}))
	t.Cleanup(srv.Close)
	rec.OpenAICompat = NewOpenAICompat(ProviderConfig{Name: "rec", BaseURL: srv.URL, Model: "m", Timeout: 2 * time.Second})
	return rec
}

func (r *recordingFakeL2) sys() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastSys
}

func TestPerChannelStyleOverride(t *testing.T) {
	// style matching: exact channel name wins over type; no match uses the
	// base instructions. The recording fake captures the system prompt so
	// the assertions see which style instructions were actually sent.
	p := newRecordingFakeL2(t, `{"title":"t","body":"b"}`)
	rw := NewRewriter(RewriteConfig{
		Enabled: true,
		Styles: []RewriteStyle{
			{ChannelType: "sms", Instructions: "be ultra terse, under 100 chars"},
			{ChannelName: "feishu-ops", Instructions: "be verbose for ops review"},
		},
	}, []*OpenAICompat{p.OpenAICompat})
	require.NotNil(t, rw)

	// name match beats the type entry (feishu-ops has no sms style conflict,
	// but the base rules stay present in every prompt)
	msg := bellapi.RenderedMessage{Title: "T", Body: "B"}
	_, ok := rw.Rewrite(context.Background(), msg, "feishu-ops", "feishu")
	require.True(t, ok)
	assert.Contains(t, p.sys(), "be verbose for ops review")
	assert.Contains(t, p.sys(), "never invent facts", "base hard rules always appended")

	// type match for a different channel of the same type
	_, ok = rw.Rewrite(context.Background(), msg, "sms-2", "sms")
	require.True(t, ok)
	assert.Contains(t, p.sys(), "be ultra terse")
	assert.NotContains(t, p.sys(), "be verbose")

	// no match → base instructions only
	_, ok = rw.Rewrite(context.Background(), msg, "other", "other")
	require.True(t, ok)
	assert.NotContains(t, p.sys(), "Channel style:")
}
