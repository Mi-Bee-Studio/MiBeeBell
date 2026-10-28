// Package render turns a notification into the final human-facing text
// (docs/channels.md §4): a (severity × language) matrix with channel-family
// variants — markdown for IM channels, HTML for SMTP, structured fields for
// webhooks (the webhook adapter builds its JSON from the same fields).
package render

import (
	"fmt"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Renderer renders notifications; zero value is ready.
type Renderer struct {
	// Timezone label for footers is delegated to the caller (v0.1 uses
	// local time of the node).
}

// Input is everything the renderer needs.
type Input struct {
	Title       string
	Body        string
	Severity    string
	Source      string
	SourceRef   string
	SnapshotURL string
	DedupCount  int // >1 appends "×N"
	EventID     string
	Escalated   bool
}

var severityLabels = map[string]map[string]string{
	"zh-CN": {"info": "信息", "warning": "警告", "error": "错误", "critical": "严重"},
	"en-US": {"info": "INFO", "warning": "WARNING", "error": "ERROR", "critical": "CRITICAL"},
}

var severityIcons = map[string]string{
	bellapi.SeverityInfo: "ℹ️", bellapi.SeverityWarning: "⚠️",
	bellapi.SeverityError: "❌", bellapi.SeverityCritical: "🚨",
}

// NormalizeLang falls back to zh-CN (the product default) for unknown codes.
func NormalizeLang(lang string) string {
	if lang == "en-US" {
		return "en-US"
	}
	return "zh-CN"
}

// Render builds the final message for a language. Markdown controls whether
// title/body carry IM markdown sugar (SMTP callers pass false and wrap HTML).
func (r *Renderer) Render(lang string, in Input, markdown bool) bellapi.RenderedMessage {
	lang = NormalizeLang(lang)
	sev := severityLabels[lang][in.Severity]
	if sev == "" {
		sev = strings.ToUpper(in.Severity)
	}
	icon := severityIcons[in.Severity]

	title := fmt.Sprintf("%s【%s】%s", icon, sev, in.Title)
	if in.Escalated {
		if lang == "en-US" {
			title = "⏫ " + title + " (escalated)"
		} else {
			title = "⏫ " + title + "（已升级）"
		}
	}

	var lines []string
	if in.Body != "" {
		lines = append(lines, in.Body)
	}
	if in.DedupCount > 1 {
		if lang == "en-US" {
			lines = append(lines, fmt.Sprintf("(seen ×%d)", in.DedupCount))
		} else {
			lines = append(lines, fmt.Sprintf("（发生 ×%d 次）", in.DedupCount))
		}
	}
	if in.SnapshotURL != "" {
		if lang == "en-US" {
			lines = append(lines, "snapshot: "+in.SnapshotURL)
		} else {
			lines = append(lines, "快照: "+in.SnapshotURL)
		}
	}
	body := strings.Join(lines, "\n")
	footer := fmt.Sprintf("— MiBeeBell · %s", in.Source)
	if in.SourceRef != "" {
		footer += "/" + in.SourceRef
	}
	body = body + "\n" + footer

	return bellapi.RenderedMessage{
		Title:       title,
		Body:        body,
		Markdown:    markdown,
		Severity:    in.Severity,
		SnapshotURL: in.SnapshotURL,
		Lang:        lang,
		EventID:     in.EventID,
	}
}

// HTML wraps a rendered message into a minimal HTML email body.
func (r *Renderer) HTML(msg bellapi.RenderedMessage) string {
	esc := func(s string) string {
		s = strings.ReplaceAll(s, "&", "&amp;")
		s = strings.ReplaceAll(s, "<", "&lt;")
		s = strings.ReplaceAll(s, ">", "&gt;")
		s = strings.ReplaceAll(s, "\n", "<br>")
		return s
	}
	return fmt.Sprintf(
		"<html><body style=\"font-family:system-ui,sans-serif\"><h3>%s</h3><p>%s</p></body></html>",
		esc(msg.Title), esc(msg.Body))
}
