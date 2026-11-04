package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// aiCorrelate serves GET /api/v1/ai/correlate?hours=N — root-cause
// correlation over the recent notification window (ai-roadmap v0.2.x).
// Read-only: pure-algorithm clustering (time proximity + source/dedup
// relations) with an optional LLM one-liner per cluster (AICorrelate
// injected; nil = algorithmic summaries only).
func (h *Handler) aiCorrelate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	hours, err := strconv.Atoi(r.URL.Query().Get("hours"))
	if err != nil || hours <= 0 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	rows, err := h.db.ListNotifications(r.Context(), store.NotificationFilter{Limit: 400, Since: since.UnixMilli()})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	items := make([]ai.CorrelateItem, 0, len(rows))
	for _, n := range rows {
		// DedupKey is not carried on notification rows; the algorithm
		// clusters on source + source_ref (+ prefix cascades) and titles.
		items = append(items, ai.CorrelateItem{
			ID: n.ID, Title: n.Title, Source: n.Source, SourceRef: n.SourceRef,
			Severity: n.Severity, CreatedAt: n.CreatedAt,
		})
	}
	clusters := ai.Correlate(items, ai.CorrelateConfig{Window: 10 * time.Minute, MaxClusters: 20})
	if h.aiCorrelateFn != nil {
		h.aiCorrelateFn(r.Context(), clusters)
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": clusters, "hours": hours})
}
