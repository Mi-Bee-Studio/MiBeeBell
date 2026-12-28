package api

import (
	"net/http"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// notificationTrace serves GET /api/v1/notifications/{id}/trace — the
// one-screen end-to-end timeline (#125): ingress event → gate decision →
// matched rule → notification → channel deliveries → subscription fan-out →
// escalation → trace id. Every section is nullable/omitempty because
// retention may have pruned the event while the notification survives.
func (h *Handler) notificationTrace(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	ctx := r.Context()
	n, err := h.db.GetNotification(ctx, id)
	if err != nil {
		statusAndWrite(w, err)
		return
	}
	resp := map[string]any{
		"notification": n,
		"trace_id":     n.TraceID,
		"deliveries":   []store.Delivery{},
		"escalations":  []store.Escalation{},
		"recipients":   []store.TraceRecipient{},
		"silences":     []store.Silence{},
	}
	if n.EventID != "" {
		if ev, err := h.db.GetEvent(ctx, n.EventID); err == nil {
			resp["event"] = ev
		}
	}
	if n.RuleID > 0 {
		if rl, err := h.db.GetRule(ctx, n.RuleID); err == nil {
			resp["rule"] = rl
		}
	}
	if h.outcomesFn != nil {
		for _, o := range h.outcomesFn() {
			if o.EventID != "" && o.EventID == n.EventID {
				oc := o
				resp["outcome"] = oc
				break
			}
		}
		if _, ok := resp["outcome"]; !ok {
			for _, o := range h.outcomesFn() {
				if o.NotificationID != "" && o.NotificationID == n.ID {
					oc := o
					resp["outcome"] = oc
					break
				}
			}
		}
	}
	if ds, err := h.db.ListDeliveries(ctx, n.ID, 0); err == nil && ds != nil {
		resp["deliveries"] = ds
	}
	if es, err := h.db.ListEscalationsForNotification(ctx, n.ID); err == nil && es != nil {
		resp["escalations"] = es
	}
	if rs, err := h.db.ListNotificationRecipients(ctx, n.ID); err == nil && rs != nil {
		resp["recipients"] = rs
	}
	if ss, err := h.db.ListSilences(ctx); err == nil && ss != nil {
		resp["silences"] = ss
	}
	writeJSON(w, http.StatusOK, resp)
}

var _ = pipeline.Outcome{}
var _ = rule.Rule{}
var _ = bellapi.Event{}
