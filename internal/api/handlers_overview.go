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
	dayStartMS, _ := strconv.ParseInt(r.URL.Query().Get("day_start_ms"), 10, 64)
	st, err := h.db.Overview(r.Context(), dayStartMS, time.Now().UnixMilli())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// flowStats serves GET /api/v1/flow/stats — full retained-notification
// aggregates for the data-flow graph, so node/edge counts match the DB
// instead of the 50-row browser window.
func (h *Handler) flowStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	st, err := h.db.FlowStats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}
