package render

import (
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
