// nlquery.go — natural-language alert-history query (ai-roadmap v0.2.x).
// A tier-2 LLM translates the user's question into a strict JSON filter;
// execution is plain querying in the API layer. The model never sees the
// alert data — only the question and the vocabulary of known sources — so
// a hallucination can only produce an over/under-selective filter, never
// data exposure or mutation.
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// QueryFilter is the structured translation of a natural-language query.
// Zero fields = no narrowing (everything, newest first).
type QueryFilter struct {
	SinceHours int    `json:"since_hours,omitempty"` // look-back window; capped at 720 (30d)
	Severity   string `json:"severity,omitempty"`    // info | warning | error | critical
	Source     string `json:"source,omitempty"`      // exact match against the source vocabulary
	Keyword    string `json:"keyword,omitempty"`     // substring for title/body
	Unread     bool   `json:"unread,omitempty"`      // unread only
}

const nlQuerySystem = `You translate natural-language questions about an alert notification history into a JSON filter. Respond with ONLY a JSON object — no prose, no markdown fences. Keys (all optional; omit a key when the question does not ask for it):
- "since_hours": integer look-back window in hours (e.g. "昨天"→24, "过去一周"→168, "3天前"→72; max 720)
- "severity": one of "info", "warning", "error", "critical"
- "source": the exact source name, chosen from the provided vocabulary when it matches (e.g. "摄像头的" might mean mibee-nvr)
- "keyword": one short search term for title/body matching (e.g. "离线"→"离线")
- "unread": true only when the user explicitly asks for unread items
Today's date: %s. Known sources vocabulary: %s.`

// NLQueryFilter asks the tier-2 providers in order to translate the
// question; first successful parse wins. Providers are the same L2 set the
// enrich layer uses (ai.providers).
func NLQueryFilter(ctx context.Context, providers []*OpenAICompat, question string, now time.Time, sources []string, prev *QueryFilter, prevQuestion string) (QueryFilter, error) {
	if len(providers) == 0 {
		return QueryFilter{}, fmt.Errorf("no tier-2 LLM provider configured (settings → AI → providers)")
	}
	if strings.TrimSpace(question) == "" {
		return QueryFilter{}, fmt.Errorf("empty question")
	}
	if len(sources) == 0 {
		sources = []string{"(none yet)"}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	system := fmt.Sprintf(nlQuerySystem, now.Format("2006-01-02"), strings.Join(sources, ", "))
	// Multi-turn (#68): resolve follow-ups against the previous turn. The
	// model must carry forward every key the question does not change —
	// the response is the FULL new filter, not a delta.
	user := question
	if prev != nil {
		prevJSON, _ := json.Marshal(prev)
		system += "\n\nThis is a FOLLOW-UP question in an ongoing conversation. " +
			"Previous question: " + prevQuestion + "\nPrevious filter: " + string(prevJSON) +
			"\nResolve pronouns and ellipsis against that context and return the " +
			"COMPLETE new filter (carry forward every key the question does not change)."
		user = question
	}
	var lastErr error
	for _, p := range providers {
		content, err := p.Chat(ctx, system, user, 200)
		if err != nil {
			lastErr = err
			continue
		}
		f, err := parseQueryFilter(content)
		if err != nil {
			lastErr = err
			continue
		}
		return f, nil
	}
	return QueryFilter{}, fmt.Errorf("query translation failed: %w", lastErr)
}

func parseQueryFilter(content string) (QueryFilter, error) {
	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start < 0 || end <= start {
		return QueryFilter{}, fmt.Errorf("no JSON object in model output: %.120s", content)
	}
	var f QueryFilter
	if err := json.Unmarshal([]byte(content[start:end+1]), &f); err != nil {
		return QueryFilter{}, fmt.Errorf("model JSON invalid: %w", err)
	}
	// sanitize: the filter is advisory, clamp everything to sane bounds
	switch f.Severity {
	case "info", "warning", "error", "critical":
	default:
		f.Severity = ""
	}
	if f.SinceHours < 0 {
		f.SinceHours = 0
	}
	if f.SinceHours > 720 {
		f.SinceHours = 720
	}
	if len(f.Keyword) > 80 {
		f.Keyword = f.Keyword[:80]
	}
	return f, nil
}
