package render

import (
	"strings"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
)

func TestRenderZhDefault(t *testing.T) {
	r := &Renderer{}
	msg := r.Render("", Input{
		Title: "客厅摄像头离线", Body: "NVR-01 失联 10 分钟", Severity: bellapi.SeverityError,
		Source: "mibee-nvr", SourceRef: "cam-1", DedupCount: 3, EventID: "e1",
	}, true)
	assert.Equal(t, "zh-CN", msg.Lang)
	assert.Contains(t, msg.Title, "【错误】")
	assert.Contains(t, msg.Title, "客厅摄像头离线")
	assert.Contains(t, msg.Body, "发生 ×3 次")
	assert.Contains(t, msg.Body, "MiBeeBell · mibee-nvr/cam-1")
	assert.True(t, msg.Markdown)
}

func TestRenderEnFallback(t *testing.T) {
	r := &Renderer{}
	msg := r.Render("en-US", Input{
		Title: "camera offline", Severity: bellapi.SeverityWarning, Source: "prometheus",
	}, false)
	assert.Equal(t, "en-US", msg.Lang)
	assert.Contains(t, msg.Title, "【WARNING】")
	assert.NotContains(t, msg.Body, "×", "no count line when 1")
	assert.False(t, msg.Markdown)
}

func TestRenderUnknownLangFallsBackZh(t *testing.T) {
	r := &Renderer{}
	assert.Equal(t, "zh-CN", NormalizeLang("fr-FR"))
	assert.Equal(t, "en-US", NormalizeLang("en-US"))
	msg := r.Render("fr-FR", Input{Title: "x", Severity: bellapi.SeverityCritical}, true)
	assert.Contains(t, msg.Title, "【严重】")
}

func TestRenderEscalatedAndSnapshot(t *testing.T) {
	r := &Renderer{}
	msg := r.Render("zh-CN", Input{
		Title: "down", Severity: bellapi.SeverityCritical, Escalated: true,
		SnapshotURL: "http://nvr/snap/1.jpg", Source: "mibee-nvr",
	}, true)
	assert.Contains(t, msg.Title, "已升级")
	assert.Contains(t, msg.Body, "快照: http://nvr/snap/1.jpg")
}

func TestRenderUnknownSeverityLabel(t *testing.T) {
	r := &Renderer{}
	msg := r.Render("en-US", Input{Title: "x", Severity: "weird"}, true)
	assert.Contains(t, msg.Title, "WEIRD")
}

func TestHTMLEscapes(t *testing.T) {
	r := &Renderer{}
	msg := r.Render("zh-CN", Input{Title: "<b>x</b>", Body: "a<b>c", Severity: bellapi.SeverityInfo, Source: "s"}, false)
	html := r.HTML(msg)
	assert.Contains(t, html, "&lt;b&gt;x&lt;/b&gt;")
	assert.Contains(t, html, "a&lt;b&gt;c")
	assert.Contains(t, html, "<html>")
}

// A recovery is announced as resolved, not with the fault's severity icon
// and label — before the fix "心跳恢复" went out as "❌【错误】…" and an
// Alertmanager resolve was indistinguishable from the firing message.
// Severity and the pairing key ride along for channels that need them.
func TestRenderResolved(t *testing.T) {
	r := &Renderer{}
	zh := r.Render("zh-CN", Input{Title: "HighCPU: CPU > 90%", Severity: bellapi.SeverityCritical,
		Source: "prometheus", DedupKey: "prometheus/g/HighCPU", Resolved: true}, true)
	assert.True(t, strings.HasPrefix(zh.Title, "✅【已恢复】"), zh.Title)
	assert.NotContains(t, zh.Title, "🚨")
	assert.NotContains(t, zh.Title, "【严重】")
	assert.True(t, zh.Resolved)
	assert.Equal(t, bellapi.SeverityCritical, zh.Severity, "what recovered stays visible to channels")
	assert.Equal(t, "prometheus/g/HighCPU", zh.DedupKey)

	en := r.Render("en-US", Input{Title: "HighCPU", Severity: bellapi.SeverityError, Resolved: true, Escalated: true}, true)
	assert.True(t, strings.HasPrefix(en.Title, "✅【RESOLVED】"), en.Title)
	assert.NotContains(t, en.Title, "escalated", "a recovery is never an escalation")

	firing := r.Render("zh-CN", Input{Title: "x", Severity: bellapi.SeverityError, DedupKey: "k"}, true)
	assert.False(t, firing.Resolved)
	assert.Equal(t, "k", firing.DedupKey, "the pairing key reaches channels for firing messages too")
}

// StripPrefix removes only what the renderer itself puts in front of a
// title (idempotent re-render of legacy rows) — a source's own 【…】 tag is
// content and survives. Before the fix any leading "…】" within 24 bytes
// was cut, so "【生产】数据库宕机" reached channels as "❌【错误】数据库宕机".
func TestStripPrefix(t *testing.T) {
	cases := map[string]string{
		"❌【错误】cam-1 离线":   "cam-1 离线",
		"🚨【CRITICAL】disk": "disk",
		"✅【已恢复】心跳恢复":      "心跳恢复",
		"✅【RESOLVED】ok":   "ok",
		"【错误】cam-1 离线":    "cam-1 离线", // label without icon (unknown-severity form)
		"【生产】数据库宕机":       "【生产】数据库宕机",
		"【P1】支付超时":        "【P1】支付超时",
		"❌【生产】x":          "❌【生产】x", // a source's own emoji + tag is content
		"plain title":     "plain title",
		"":                "",
	}
	for in, want := range cases {
		assert.Equal(t, want, StripPrefix(in), in)
	}
	// round trip: rendering an already-rendered title never doubles the prefix
	r := &Renderer{}
	once := r.Render("zh-CN", Input{Title: "【生产】数据库宕机", Severity: bellapi.SeverityError}, true)
	twice := r.Render("zh-CN", Input{Title: StripPrefix(once.Title), Severity: bellapi.SeverityError}, true)
	assert.Equal(t, once.Title, twice.Title)
	assert.Equal(t, "❌【错误】【生产】数据库宕机", once.Title)
}
