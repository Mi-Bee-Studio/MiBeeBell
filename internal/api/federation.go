package api

// ── federation M1 (P2 design §2.3): cross-site silence control plane ────
//
// Two surfaces live here:
//
//   - POST /api/ingest/federation/silence — the MEMBER side. Token-authed
//     like every ingest surface; answers 404 while acceptance is disabled
//     (default) so the surface does not exist until the operator opts in.
//     Inbound silences land as local rows stamped CreatedBy
//     "federation/<origin>"; delete only ever touches federation-sourced
//     rows — the center cannot reach into locally-created windows.
//
//   - GET /api/v1/federation/sites — the AGGREGATOR side. Site registry +
//     last push outcome + forwarding liveness (last event / 24h count by
//     source, plus the heartbeat-timeout convention for dead-man signals).

import (
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/federation"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

const federationCreatedByPrefix = "federation/"

// federationSilencePush handles the member-station accept endpoint.
func (h *Handler) federationSilencePush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	acc := h.baseCfg.Federation.Accept
	if !acc.Enabled {
		// disabled = the surface does not exist; do not reveal config state
		http.NotFound(w, r)
		return
	}
	presented := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !federation.TokenMatches(acc.Token, presented) {
		writeErr(w, http.StatusUnauthorized, "bad_token", "invalid federation token")
		return
	}
	var req federation.Wire
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Origin == "" {
		writeErr(w, http.StatusBadRequest, "bad_origin", "origin is required")
		return
	}
	if !containsOrigin(acc.AllowedOrigins, req.Origin) {
		writeErr(w, http.StatusForbidden, "origin_not_allowed", "origin not in federation.accept.allowed_origins")
		return
	}

	switch req.Op {
	case "upsert":
		s := &store.Silence{
			Match:     req.Silence.Match,
			CronExpr:  req.Silence.Cron,
			Comment:   req.Silence.Comment,
			CreatedBy: federationCreatedByPrefix + req.Origin,
		}
		if err := s.Match.Validate(); err != nil {
			writeMatchErr(w, err)
			return
		}
		if s.CronExpr != "" {
			if !acc.AllowRecurring {
				writeErr(w, http.StatusBadRequest, "recurring_not_allowed",
					"cron silences require federation.accept.allow_recurring: true")
				return
			}
			if err := parseDailyWindowAPI(s.CronExpr); err != nil {
				writeErr(w, http.StatusBadRequest, "bad_cron", err.Error())
				return
			}
		}
		// A missing starts_at (0) means "starting now", never 1970.
		if req.Silence.StartsAt == 0 {
			s.StartsAt = time.Now()
		} else {
			s.StartsAt = time.UnixMilli(req.Silence.StartsAt)
		}
		s.EndsAt = time.UnixMilli(req.Silence.EndsAt)
		if s.CronExpr == "" {
			if !s.EndsAt.After(s.StartsAt) {
				writeErr(w, http.StatusBadRequest, "bad_window", "ends must be after starts")
				return
			}
			// blast-radius cap: a pushed silence cannot outlive the window
			// the member is willing to accept
			if s.EndsAt.Sub(s.StartsAt) > time.Duration(acc.ValidatedMaxDurationHours())*time.Hour {
				writeErr(w, http.StatusBadRequest, "too_long",
					"window exceeds federation.accept.max_duration_hours")
				return
			}
		}
		if err := h.db.InsertSilence(r.Context(), s); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		if h.onSilenceChange != nil {
			h.onSilenceChange("upsert", *s)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": s.ID})
	case "delete":
		// Row ids are station-local and never line up across the federation,
		// so a push deletes by content: the origin plus the window it pushed.
		// (An explicit member-side id is still honored — that is what the
		// upsert response handed back.)
		var (
			victims []store.Silence
			found   bool
		)
		if req.Silence.ID != 0 {
			cur := h.findSilence(req.Silence.ID)
			if cur != nil {
				// Ownership is checked the same way for id and content
				// deletes: an allowed origin may only retract rows its own
				// origin pushed (#118).
				if cur.CreatedBy != federationCreatedByPrefix+req.Origin {
					writeErr(w, http.StatusForbidden, "not_federated",
						"silence does not belong to this federated origin")
					return
				}
				victims, found = []store.Silence{*cur}, true
			}
		} else {
			rows, err := h.db.ListSilences(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "db", err.Error())
				return
			}
			for _, s := range rows {
				if s.CreatedBy == federationCreatedByPrefix+req.Origin &&
					s.StartsAt.UnixMilli() == req.Silence.StartsAt &&
					s.EndsAt.UnixMilli() == req.Silence.EndsAt &&
					s.CronExpr == req.Silence.Cron {
					victims = append(victims, s)
					found = true
				}
			}
		}
		if !found {
			writeErr(w, http.StatusNotFound, "not_found", "no matching federated silence")
			return
		}
		deleted := []int64{}
		for _, v := range victims {
			// the origin may only retract what it created here — never a
			// local window and never another origin's federated row
			if v.CreatedBy != federationCreatedByPrefix+req.Origin {
				writeErr(w, http.StatusForbidden, "not_federated", "silence was not created by this federated origin")
				return
			}
			if err := h.db.DeleteSilence(r.Context(), v.ID); err != nil {
				statusAndWrite(w, err)
				return
			}
			if h.onSilenceChange != nil {
				h.onSilenceChange("delete", v)
			}
			deleted = append(deleted, v.ID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
	default:
		writeErr(w, http.StatusBadRequest, "bad_op", `op must be "upsert" or "delete"`)
	}
}

func containsOrigin(list []string, origin string) bool {
	for _, o := range list {
		if o == origin {
			return true
		}
	}
	return false
}

// federationSites serves the aggregator's site overview: registry, push
// bookkeeping, and forwarding liveness per site.
func (h *Handler) federationSites(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	resp := map[string]any{
		"sites":  []map[string]any{},
		"accept": map[string]any{"enabled": h.baseCfg.Federation.Accept.Enabled},
	}
	var (
		sites    []config.FederationSite
		statuses []federation.SiteStatus
	)
	if h.federationSitesFn != nil {
		sites, statuses = h.federationSitesFn()
	}
	stBy := map[string]federation.SiteStatus{}
	for _, st := range statuses {
		stBy[st.Name] = st
	}
	out := make([]map[string]any, 0, len(sites))
	for _, s := range sites {
		row := map[string]any{
			"name": s.Name,
			"url":  s.URL,
		}
		if st, ok := stBy[s.Name]; ok {
			row["push"] = map[string]any{
				"last_at": st.LastAt, "last_ok": st.LastOK, "has_push": st.HasPush, "error": st.Error,
			}
		}
		last, count := h.db.SourceStats(r.Context(), forwardedSourceName(s.Name))
		row["last_event_at"] = last
		row["events_24h"] = count
		out = append(out, row)
	}
	resp["sites"] = out
	writeJSON(w, http.StatusOK, resp)
}

// forwardedSourceName maps a configured site to the source convention its
// forward channel carries (bell-<site>, docs/multi-tenant.md).
func forwardedSourceName(site string) string { return "bell-" + site }
