package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// /api/v1/inhibitions (#130): explicit causal suppression rules.
//
//	GET/POST /api/v1/inhibitions
//	GET/PUT/DELETE /api/v1/inhibitions/{id}
//	GET /api/v1/inhibitions/audit?limit=N
func (h *Handler) inhibitions(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/inhibitions"), "/")
	if rest == "audit" {
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		rows, err := h.db.ListInhibitionAudit(r.Context(), limit)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		if rows == nil {
			rows = []store.InhibitionAudit{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"audit": rows})
		return
	}
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			rows, err := h.db.ListInhibitionRules(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "db", err.Error())
				return
			}
			if rows == nil {
				rows = []store.InhibitionRule{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"inhibitions": rows})
		case http.MethodPost:
			var in store.InhibitionRule
			if !decodeBody(w, r, &in) {
				return
			}
			if msg := validateInhibition(&in); msg != "" {
				writeErr(w, http.StatusBadRequest, "invalid", msg)
				return
			}
			in.Enabled = true
			if in.ExpiresAfterS == 0 {
				in.ExpiresAfterS = 3600
			}
			if err := h.db.InsertInhibitionRule(r.Context(), &in); err != nil {
				writeErr(w, http.StatusConflict, "db", err.Error())
				return
			}
			h.configChanged("inhibitions", "created", in.ID, in.Name)
			writeJSON(w, http.StatusCreated, in)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
		}
		return
	}
	id, _ := strconv.ParseInt(rest, 10, 64)
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		ir, err := h.db.GetInhibitionRule(r.Context(), id)
		if err != nil {
			statusAndWrite(w, err)
			return
		}
		writeJSON(w, http.StatusOK, ir)
	case http.MethodPut:
		existing, err := h.db.GetInhibitionRule(r.Context(), id)
		if err != nil {
			statusAndWrite(w, err)
			return
		}
		var in store.InhibitionRule
		if !decodeBody(w, r, &in) {
			return
		}
		in.ID = id
		if in.Name == "" {
			in.Name = existing.Name
		}
		if in.ExpiresAfterS == 0 {
			in.ExpiresAfterS = existing.ExpiresAfterS
		}
		if msg := validateInhibition(&in); msg != "" {
			writeErr(w, http.StatusBadRequest, "invalid", msg)
			return
		}
		if err := h.db.UpdateInhibitionRule(r.Context(), &in); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.configChanged("inhibitions", "updated", id, in.Name)
		writeJSON(w, http.StatusOK, in)
	case http.MethodDelete:
		if err := h.db.DeleteInhibitionRule(r.Context(), id); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.configChanged("inhibitions", "deleted", id, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT/DELETE only")
	}
}

func validateInhibition(in *store.InhibitionRule) string {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return "name is required"
	}
	if in.ExpiresAfterS < 0 || in.ExpiresAfterS > 30*24*3600 {
		return "expires_after_s must be 0..2592000"
	}
	if err := in.TriggersOn.Validate(); err != nil {
		return "triggers_on: " + err.Error()
	}
	if err := in.SuppressMatch.Validate(); err != nil {
		return "suppress_match: " + err.Error()
	}
	if err := in.SourceMatch.Validate(); err != nil {
		return "source_match: " + err.Error()
	}
	if isEmptyMatch(in.TriggersOn) {
		return "triggers_on selector must not be empty"
	}
	if isEmptyMatch(in.SuppressMatch) {
		return "suppress_match selector must not be empty"
	}
	return ""
}

// /api/v1/mute-intervals (#130): named time windows shared by silences and
// subscription quiet hours.
func (h *Handler) muteIntervals(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/mute-intervals"), "/")
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			rows, err := h.db.ListMuteIntervals(r.Context())
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "db", err.Error())
				return
			}
			if rows == nil {
				rows = []store.MuteInterval{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"mute_intervals": rows})
		case http.MethodPost:
			var in store.MuteInterval
			if !decodeBody(w, r, &in) {
				return
			}
			if msg := validateMuteInterval(&in); msg != "" {
				writeErr(w, http.StatusBadRequest, "invalid", msg)
				return
			}
			if err := h.db.InsertMuteInterval(r.Context(), &in); err != nil {
				writeErr(w, http.StatusConflict, "db", err.Error())
				return
			}
			h.configChanged("mute-intervals", "created", in.ID, in.Name)
			writeJSON(w, http.StatusCreated, in)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
		}
		return
	}
	id, _ := strconv.ParseInt(rest, 10, 64)
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		iv, err := h.db.GetMuteInterval(r.Context(), id)
		if err != nil {
			statusAndWrite(w, err)
			return
		}
		writeJSON(w, http.StatusOK, iv)
	case http.MethodPut:
		var in store.MuteInterval
		if !decodeBody(w, r, &in) {
			return
		}
		in.ID = id
		if msg := validateMuteInterval(&in); msg != "" {
			writeErr(w, http.StatusBadRequest, "invalid", msg)
			return
		}
		if err := h.db.UpdateMuteInterval(r.Context(), &in); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.configChanged("mute-intervals", "updated", id, in.Name)
		writeJSON(w, http.StatusOK, in)
	case http.MethodDelete:
		if err := h.db.DeleteMuteInterval(r.Context(), id); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.configChanged("mute-intervals", "deleted", id, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT/DELETE only")
	}
}

func validateMuteInterval(in *store.MuteInterval) string {
	in.Name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in.Name), "@"))
	in.CronExpr = strings.TrimSpace(in.CronExpr)
	in.Timezone = strings.TrimSpace(in.Timezone)
	if in.Name == "" || strings.ContainsAny(in.Name, " \t/?") {
		return "name is required without spaces or URL-hostile characters"
	}
	if err := muteintervalValidate(in.CronExpr, in.Timezone, in.Exceptions); err != nil {
		return err.Error()
	}
	return ""
}

func isEmptyMatch(m rule.Match) bool {
	return m.Source == "" && m.Type == "" && m.SeverityGte == "" && len(m.Tags) == 0 && strings.TrimSpace(m.Expr) == ""
}
