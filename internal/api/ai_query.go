package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// aiQuery serves POST /api/v1/ai/query — natural-language alert-history
// search (ai-roadmap v0.2.x). A tier-2 LLM translates the question into a
// structured filter (ai.NLQueryFilter, injected as AIQuery so tests can
// stub it); the filter then narrows the recent notification window in Go.
// Read-only by construction: the model only ever sees the question and the
// source vocabulary, never the notifications themselves.
func (h *Handler) aiQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	if h.aiQueryFn == nil {
		writeErr(w, http.StatusServiceUnavailable, "no_l2", "no tier-2 LLM provider configured (settings → AI → providers)")
		return
	}
	var req struct {
		Q string `json:"q"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Q) == "" {
		writeErr(w, http.StatusBadRequest, "empty_q", "q is required")
		return
	}

	// recent window feeds the source vocabulary (grounding) and is also
	// the candidate set the filter narrows — 400 newest rows is plenty
	// for a household/soho alert history.
	rows, err := h.db.ListNotifications(r.Context(), store.NotificationFilter{Limit: 400})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	seen := map[string]bool{}
	var sources []string
	for _, n := range rows {
		if n.Source != "" && !seen[n.Source] {
			seen[n.Source] = true
			sources = append(sources, n.Source)
		}
	}

	filter, err := h.aiQueryFn(r.Context(), req.Q, sources)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "ai_failed", err.Error())
		return
	}

	var sinceMs int64
	if filter.SinceHours > 0 {
		sinceMs = time.Now().Add(-time.Duration(filter.SinceHours) * time.Hour).UnixMilli()
	}
	keyword := strings.ToLower(filter.Keyword)
	out := make([]store.Notification, 0, 50)
	for _, n := range rows {
		if sinceMs > 0 && n.CreatedAt.UnixMilli() < sinceMs {
			continue
		}
		if filter.Severity != "" && n.Severity != filter.Severity {
			continue
		}
		if filter.Source != "" && n.Source != filter.Source {
			continue
		}
		if filter.Unread && n.ReadAt != nil {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(n.Title+" "+n.Body), keyword) {
			continue
		}
		out = append(out, n)
		if len(out) >= 50 {
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filter":        filter,
		"total":         len(out),
		"notifications": out,
	})
}
