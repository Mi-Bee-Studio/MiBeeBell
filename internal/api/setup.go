package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// Server-side onboarding state (#108): the checklist/wizard milestones are
// derived from the real tables and the completion/dismiss flags live in the
// meta table (no longer localStorage-only).
const (
	setupCompletedMeta = "setup.wizard_completed"
	setupDismissedMeta = "setup.checklist_dismissed"
)

type setupStatusDTO struct {
	Channel            bool   `json:"channel"`
	Rule               bool   `json:"rule"`
	Token              bool   `json:"token"`
	Notified           bool   `json:"notified"`
	Complete           bool   `json:"complete"`
	WizardCompleted    bool   `json:"wizard_completed"`
	ChecklistDismissed bool   `json:"checklist_dismissed"`
	SetupDefaultRuleID int64  `json:"setup_default_rule_id,omitempty"`
	SetupDefaultRule   string `json:"setup_default_rule,omitempty"`
	At                 int64  `json:"at"`
}

func (h *Handler) buildSetupStatus(ctx context.Context) setupStatusDTO {
	var st setupStatusDTO
	if chs, err := h.db.ListChannels(ctx); err == nil {
		for _, c := range chs {
			if c.EffectiveMode() == store.ChannelModeBroadcast {
				st.Channel = true
				break
			}
		}
	}
	if rs, err := h.db.ListRules(ctx); err == nil {
		st.Rule = len(rs) > 0
		for i := range rs {
			if rs[i].Name == "setup-default" {
				st.SetupDefaultRuleID = rs[i].ID
				st.SetupDefaultRule = rs[i].Name
				break
			}
		}
	}
	if n, err := h.db.CountIngestTokens(ctx); err == nil {
		st.Token = n > 0
	}
	if ns, err := h.db.ListNotifications(ctx, store.NotificationFilter{Limit: 1}); err == nil {
		st.Notified = len(ns) > 0
	}
	if v, _, err := h.db.GetMeta(ctx, setupCompletedMeta); err == nil {
		st.WizardCompleted = v == "1"
	}
	if v, _, err := h.db.GetMeta(ctx, setupDismissedMeta); err == nil {
		st.ChecklistDismissed = v == "1"
	}
	st.Complete = st.Channel && st.Rule && st.Token && st.Notified
	st.At = time.Now().UnixMilli()
	return st
}

// setupStatusAPI serves GET/POST /api/v1/setup/status: derived milestones
// plus persisted wizard_completed / checklist_dismissed flags.
func (h *Handler) setupStatusAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, h.buildSetupStatus(r.Context()))
	case http.MethodPost, http.MethodPut:
		var req struct {
			Completed *bool `json:"completed"`
			Dismissed *bool `json:"dismissed"`
			Reset     bool  `json:"reset"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Reset {
			_ = h.db.SetMeta(r.Context(), setupCompletedMeta, "")
			_ = h.db.SetMeta(r.Context(), setupDismissedMeta, "")
		}
		if req.Completed != nil {
			v := ""
			if *req.Completed {
				v = "1"
			}
			if err := h.db.SetMeta(r.Context(), setupCompletedMeta, v); err != nil {
				writeErr(w, http.StatusInternalServerError, "db", err.Error())
				return
			}
		}
		if req.Dismissed != nil {
			v := ""
			if *req.Dismissed {
				v = "1"
			}
			if err := h.db.SetMeta(r.Context(), setupDismissedMeta, v); err != nil {
				writeErr(w, http.StatusInternalServerError, "db", err.Error())
				return
			}
		}
		writeJSON(w, http.StatusOK, h.buildSetupStatus(r.Context()))
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
	}
}

// setupDiagnose serves GET /api/v1/setup/diagnose?source_ref=... (or
// event_id=...): the pipeline verdict for the most recent matching event —
// which gate dropped it and why, or the notification it produced — so a
// failing setup self-test shows an actionable reason (#108).
func (h *Handler) setupDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("source_ref"))
	eventID := strings.TrimSpace(r.URL.Query().Get("event_id"))
	if ref == "" && eventID == "" {
		writeErr(w, http.StatusBadRequest, "missing", "source_ref or event_id required")
		return
	}
	match := func(o pipeline.Outcome) bool {
		if eventID != "" && o.EventID == eventID {
			return true
		}
		return ref != "" && o.SourceRef == ref
	}
	if h.outcomesFn != nil {
		for _, o := range h.outcomesFn() {
			if match(o) {
				writeJSON(w, http.StatusOK, map[string]any{"found": true, "outcome": o})
				return
			}
		}
	}
	// Fallback: the outcome ring is in-memory (restart loses it) — look at
	// stored events and their notification for a best-effort answer.
	if h.db != nil {
		evs, err := h.db.ListEvents(r.Context(), store.EventFilter{Limit: 200})
		if err == nil {
			for i := range evs {
				ev := &evs[i]
				if (eventID != "" && ev.ID == eventID) || (ref != "" && ev.SourceRef == ref) {
					o := pipeline.Outcome{
						EventID: ev.ID, Source: ev.Source, SourceRef: ev.SourceRef,
						Type: ev.Type, Title: ev.Title, At: ev.CreatedAt,
						Outcome: "stored", Reason: "event persisted but its pipeline verdict is no longer in memory",
					}
					if n, nerr := h.db.LatestNotificationForEvent(r.Context(), ev.ID); nerr == nil {
						o.Outcome = "notified"
						o.NotificationID = n.ID
						o.Reason = ""
					}
					writeJSON(w, http.StatusOK, map[string]any{"found": true, "outcome": o})
					return
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"found": false})
}
