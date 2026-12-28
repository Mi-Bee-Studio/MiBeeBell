package api

import (
	"net/http"
	"strconv"
	"time"
)

// overview serves GET /api/v1/overview?day_start_ms=N — authoritative DB
// counters for the UI's summary cards and navigation badge. Counting the
// truncated notification page in the browser undercounts as soon as more
// than `limit` notifications exist; this endpoint never does.
func (h *Handler) overview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	dayStartMS := int64(0)
	if v := r.URL.Query().Get("day_start_ms"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "param", "day_start_ms must be a non-negative unix-ms integer")
			return
		}
		dayStartMS = n
	}
	st, err := h.db.Overview(r.Context(), dayStartMS, time.Now().UnixMilli())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// flowStats serves GET /api/v1/flow/stats?window_days=N — full retained-
// notification aggregates for the data-flow graph, so node/edge counts match
// the DB instead of the 50-row browser window. Sources with no traffic in the
// last N days (default 7, owner ruling 2026-12-28) are folded away server-
// side and only counted in pruned_sources: they remain in history/retention
// (the janitor deletes entryless ones after storage.retention.stale_sources,
// default 30d), the graph just stops resurrecting months-old test sources.
// window_days=0 disables the fold.
const defaultFlowWindowDays = 7

func (h *Handler) flowStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	windowDays := int64(defaultFlowWindowDays)
	if v := r.URL.Query().Get("window_days"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "param", "window_days must be a non-negative integer")
			return
		}
		windowDays = n
	}
	st, err := h.db.FlowStats(r.Context(), windowDays, time.Now().UnixMilli())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}
