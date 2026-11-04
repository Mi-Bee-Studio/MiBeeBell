package ai

import (
	"context"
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
	out, ok := rw.Rewrite(context.Background(), orig)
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
	out, ok := rw.Rewrite(context.Background(), orig)
	assert.False(t, ok)
	assert.Equal(t, orig, out, "failure must return the original unchanged")
}

func TestRewriterRejectsEmptyOrGarbage(t *testing.T) {
	empty := fakeL2(t, `{"title":"  ","body":"b"}`)
	rw := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{empty})
	_, ok := rw.Rewrite(context.Background(), bellapi.RenderedMessage{Title: "T", Body: "B"})
	assert.False(t, ok, "blank rewrite is rejected — never send an empty title")

	garbage := fakeL2(t, "no json here")
	rw2 := NewRewriter(RewriteConfig{Enabled: true}, []*OpenAICompat{garbage})
	_, ok = rw2.Rewrite(context.Background(), bellapi.RenderedMessage{Title: "T", Body: "B"})
	assert.False(t, ok)
}
