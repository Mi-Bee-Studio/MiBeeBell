// rewrite.go — AI notification-text rewrite (ai-roadmap v0.2.x, annotate
// tier). A tier-2 LLM rewrites the rendered title/body to be concise and
// actionable; everything else about the delivery is untouched and the
// original notification stays persisted (the rewrite layer is purely
// cosmetic on the outbound text — its failure sends the template text).
package ai

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// defaultRewriteInstructions is used when the config leaves instructions
// empty; owners can override for per-deployment tone (no hard lock-in).
const defaultRewriteInstructions = `You rewrite alert notification text. Rules: keep the input language; be concise and actionable; lead with what is wrong and what to do; never invent facts, numbers, device names or times that are not in the input; keep the severity unchanged. Respond with ONLY a JSON object: {"title": "...", "body": "..."}.`

// Rewriter rewrites rendered notification text via the tier-2 providers.
// Nil-safe by construction: NewRewriter returns nil when no providers are
// configured (AI rewrite off).
type Rewriter struct {
	providers    []*OpenAICompat
	instructions string
	styles       []RewriteStyle
}

// RewriteStyle is one per-channel tone override (#68): match by exact
// channel name (takes precedence) or by channel type; the first matching
// entry wins. Its instructions are APPENDED to the base instructions (the
// base hard rules — never invent facts, keep severity — always hold).
type RewriteStyle struct {
	ChannelName  string
	ChannelType  string
	Instructions string
}

// RewriteConfig mirrors config.AI.Rewrite (yaml), kept here as the ai
// package's view so config stays a plain data struct.
type RewriteConfig struct {
	Enabled      bool
	Instructions string
	Styles       []RewriteStyle
}

// NewRewriter builds the rewriter, or nil when disabled / no providers.
func NewRewriter(cfg RewriteConfig, providers []*OpenAICompat) *Rewriter {
	if !cfg.Enabled || len(providers) == 0 {
		return nil
	}
	instr := cfg.Instructions
	if strings.TrimSpace(instr) == "" {
		instr = defaultRewriteInstructions
	}
	return &Rewriter{providers: providers, instructions: instr, styles: cfg.Styles}
}

// styleFor returns the instructions for one delivery target: the first
// style whose channel name matches wins, then the first whose channel type
// matches; no match falls back to the base instructions.
func (rw *Rewriter) styleFor(channelName, channelType string) string {
	for _, s := range rw.styles {
		if s.ChannelName != "" && s.ChannelName == channelName && strings.TrimSpace(s.Instructions) != "" {
			return rw.instructions + "\n\nChannel style: " + s.Instructions
		}
	}
	for _, s := range rw.styles {
		if s.ChannelType != "" && s.ChannelType == channelType && strings.TrimSpace(s.Instructions) != "" {
			return rw.instructions + "\n\nChannel style: " + s.Instructions
		}
	}
	return rw.instructions
}

// Rewrite returns a message with only Title/Body replaced. ok=false on
// any failure — the caller then sends the original text (degradation is
// silent by design: a cosmetic layer must not delay or drop deliveries).
// channelName/channelType pick the per-channel style (#68).
func (rw *Rewriter) Rewrite(ctx context.Context, msg bellapi.RenderedMessage, channelName, channelType string) (bellapi.RenderedMessage, bool) {
	instructions := rw.styleFor(channelName, channelType)
	for _, p := range rw.providers {
		out, ok := rw.rewriteOne(ctx, p, instructions, msg)
		if ok {
			metrics.AIRewrite.WithLabelValues("ok").Inc()
			return out, true
		}
	}
	metrics.AIRewrite.WithLabelValues("error").Inc()
	return msg, false
}

func (rw *Rewriter) rewriteOne(ctx context.Context, p *OpenAICompat, instructions string, msg bellapi.RenderedMessage) (bellapi.RenderedMessage, bool) {
	payload, err := json.Marshal(map[string]string{
		"title": msg.Title, "body": msg.Body, "severity": msg.Severity,
		"lang": msg.Lang,
	})
	if err != nil {
		return msg, false
	}
	content, err := p.Chat(ctx, instructions, string(payload), 500)
	if err != nil {
		return msg, false
	}
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return msg, false
	}
	var parsed struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &parsed); err != nil {
		return msg, false
	}
	if strings.TrimSpace(parsed.Title) == "" || strings.TrimSpace(parsed.Body) == "" {
		return msg, false
	}
	out := msg
	out.Title = parsed.Title
	out.Body = parsed.Body
	return out, true
}
