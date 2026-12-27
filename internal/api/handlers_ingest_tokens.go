package api

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// ingestTokens serves /api/v1/ingest-tokens (ADR-034): webhook ingest
// credentials are DB-backed and hot-reloadable — create/delete takes effect
// on the running ingest endpoint immediately, no restart.
//
//	GET    /api/v1/ingest-tokens        list (token masked: ***last4)
//	POST   /api/v1/ingest-tokens        create; full token returned ONCE
//	PUT    /api/v1/ingest-tokens/{id}   edit name / default_source
//	DELETE /api/v1/ingest-tokens/{id}   drop (hot)
func (h *Handler) ingestTokens(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/ingest-tokens"), "/")
	idStr, _, _ := strings.Cut(rest, "/")

	switch {
	case r.Method == http.MethodGet && idStr == "":
		h.ingestTokensList(w, r)
	case r.Method == http.MethodPost && idStr == "":
		h.ingestTokensCreate(w, r)
	case r.Method == http.MethodPut && idStr != "":
		h.ingestTokensUpdate(w, r, idStr)
	case r.Method == http.MethodDelete && idStr != "":
		h.ingestTokensDelete(w, r, idStr)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST/PUT/DELETE only")
	}
}

type ingestTokenDTO struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Token         string `json:"token"`
	DefaultSource string `json:"default_source"`
	// BotSecret is write-only (#86): requests may set/clear it, responses
	// only carry the boolean so the credential never leaves the server.
	BotSecret    string `json:"bot_secret,omitempty"`
	HasBotSecret bool   `json:"has_bot_secret"`
	// Heartbeat dead man's switch (migration 005): timeout_s > 0 monitors
	// the source; state is the live watch ("ok"/"alerted", "" = never
	// beat), last_beat_ms echoes the most recent /api/ingest/heartbeat hit.
	Heartbeat struct {
		TimeoutS    int    `json:"timeout_s"`
		State       string `json:"state"`
		LastBeatMS  int64  `json:"last_beat_ms"`
		AlertedAtMS int64  `json:"alerted_at_ms"`
	} `json:"heartbeat"`
}

// maskToken keeps the last 4 chars visible so rows are distinguishable
// without exposing the credential (list responses only).
func maskToken(token string) string {
	if len(token) <= 4 {
		return "***"
	}
	return "***" + token[len(token)-4:]
}

func (h *Handler) requireIngestTokens(w http.ResponseWriter) bool {
	if h.ingestTokensReg == nil {
		writeErr(w, http.StatusInternalServerError, "no_registry", "ingest token registry not wired")
		return false
	}
	return true
}

func (h *Handler) ingestTokensList(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.ListIngestTokens(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	watches, err := h.db.ListHeartbeatMonitored(r.Context())
	byID := map[int64]store.HeartbeatWatch{}
	if err == nil {
		for _, w := range watches {
			byID[w.TokenID] = w
		}
	} // join failure is non-fatal: the list still renders without state
	out := make([]ingestTokenDTO, 0, len(rows))
	for _, t := range rows {
		dto := ingestTokenDTO{ID: t.ID, Name: t.Name, Token: maskToken(t.Token), DefaultSource: t.DefaultSource, HasBotSecret: t.BotSecret != ""}
		dto.Heartbeat.TimeoutS = t.HeartbeatTimeoutS
		if w, ok := byID[t.ID]; ok {
			dto.Heartbeat.State = string(w.State)
			dto.Heartbeat.LastBeatMS = w.LastBeatMS
			dto.Heartbeat.AlertedAtMS = w.AlertedAtMS
		}
		out = append(out, dto)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

// heartbeatTimeoutMax bounds the dead man's switch window (sanity clamp —
// a year-long "timeout" is almost certainly a units mistake).
const heartbeatTimeoutMax = 7 * 24 * 3600

func clampHeartbeatTimeout(v int) (int, bool) {
	if v < 0 || v > heartbeatTimeoutMax {
		return 0, false
	}
	return v, true
}

func (h *Handler) ingestTokensCreate(w http.ResponseWriter, r *http.Request) {
	if !h.requireIngestTokens(w) {
		return
	}
	var req struct {
		Name              string `json:"name"`
		Token             string `json:"token"` // empty = generate a secure random one
		DefaultSource     string `json:"default_source"`
		HeartbeatTimeoutS int    `json:"heartbeat_timeout_s"`
		// BotSecret (#86): optional platform-signature secret for the compat
		// robot routes; write-only, responses expose has_bot_secret only.
		BotSecret string `json:"bot_secret"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.DefaultSource = strings.TrimSpace(req.DefaultSource)
	timeout, ok := clampHeartbeatTimeout(req.HeartbeatTimeoutS)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad_timeout",
			"heartbeat_timeout_s must be 0..604800 seconds")
		return
	}
	if req.Token == "" {
		raw := make([]byte, 18)
		if _, err := rand.Read(raw); err != nil { // crypto/rand, never math/rand
			writeErr(w, http.StatusInternalServerError, "rand", err.Error())
			return
		}
		req.Token = "bell-" + hex.EncodeToString(raw)
	} else if len(req.Token) < 8 || strings.ContainsAny(req.Token, "/?# \t") {
		writeErr(w, http.StatusBadRequest, "bad_token", "token must be >= 8 chars without URL-hostile characters")
		return
	}
	if req.Name == "" {
		req.Name = req.DefaultSource
		if req.Name == "" {
			req.Name = "custom"
		}
	}
	t := &store.IngestToken{Name: req.Name, Token: req.Token, DefaultSource: req.DefaultSource, BotSecret: strings.TrimSpace(req.BotSecret), HeartbeatTimeoutS: timeout}
	if err := h.db.InsertIngestToken(r.Context(), t); err != nil {
		writeErr(w, http.StatusConflict, "duplicate", err.Error())
		return
	}
	h.ingestTokensReg.AddEntry(t.Token, t.DefaultSource, t.BotSecret) // hot: live immediately
	// full token shown exactly once (create response only)
	dto := ingestTokenDTO{ID: t.ID, Name: t.Name, Token: t.Token, DefaultSource: t.DefaultSource, BotSecret: t.BotSecret, HasBotSecret: t.BotSecret != ""}
	dto.Heartbeat.TimeoutS = t.HeartbeatTimeoutS
	writeJSON(w, http.StatusCreated, dto)
}

func (h *Handler) ingestTokensUpdate(w http.ResponseWriter, r *http.Request, idStr string) {
	if !h.requireIngestTokens(w) {
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_id", "id must be numeric")
		return
	}
	var req struct {
		Name              string `json:"name"`
		DefaultSource     string `json:"default_source"`
		HeartbeatTimeoutS int    `json:"heartbeat_timeout_s"`
		// BotSecret (#86): absent string clears it (full-object PUT semantics).
		BotSecret string `json:"bot_secret"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	timeout, ok := clampHeartbeatTimeout(req.HeartbeatTimeoutS)
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad_timeout",
			"heartbeat_timeout_s must be 0..604800 seconds")
		return
	}
	row, err := h.db.GetIngestToken(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err := h.db.UpdateIngestToken(r.Context(), id,
		strings.TrimSpace(req.Name), strings.TrimSpace(req.DefaultSource), strings.TrimSpace(req.BotSecret), timeout); err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	// re-key the live registry entry (source or secret may have changed)
	h.ingestTokensReg.AddEntry(row.Token, strings.TrimSpace(req.DefaultSource), strings.TrimSpace(req.BotSecret))
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) ingestTokensDelete(w http.ResponseWriter, r *http.Request, idStr string) {
	if !h.requireIngestTokens(w) {
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_id", "id must be numeric")
		return
	}
	row, err := h.db.GetIngestToken(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err := h.db.DeleteIngestToken(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	h.ingestTokensReg.Remove(row.Token) // hot: ingest 404s immediately
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
