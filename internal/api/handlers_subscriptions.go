package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/subscription"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ── subscriptions (P2 per-person layer) ────────────────────────────────

// subscriptionNameMax bounds a subscription's display name (runes).
const subscriptionNameMax = 64

// maskOverrides blanks credential-ish recipient overrides (a Bark device
// key, a personal webhook URL) for API responses, like channel config.
func maskOverrides(ov map[string]string) map[string]string {
	if len(ov) == 0 {
		return ov
	}
	out := make(map[string]string, len(ov))
	for k, v := range ov {
		if secret.IsSensitive(k) && v != "" {
			out[k] = maskSentinel
		} else {
			out[k] = v
		}
	}
	return out
}

func maskSubscription(s store.Subscription) store.Subscription {
	s.Overrides = maskOverrides(s.Overrides)
	return s
}

// subscriptions serves GET (list + recipient fields per channel type + 24h
// stats) and POST (create) on /api/v1/subscriptions.
func (h *Handler) subscriptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		subs, err := h.db.ListSubscriptions(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		stats, err := h.db.ListSubscriptionStats(r.Context(), time.Now().Add(-24*time.Hour).UnixMilli())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		out := make([]store.Subscription, 0, len(subs))
		live := make(map[int64]store.SubscriptionStat, len(subs))
		for _, s := range subs {
			out = append(out, maskSubscription(s))
			if st, ok := stats[s.ID]; ok {
				live[s.ID] = st // the ledger keeps deleted subscriptions' history; the list does not
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"subscriptions":  out,
			"recipient_keys": channel.AllRecipientKeys(),
			"stats":          live,
		})
	case http.MethodPost:
		var s store.Subscription
		if !decodeBody(w, r, &s) {
			return
		}
		if !h.validSubscription(w, r.Context(), &s) {
			return
		}
		if err := h.db.InsertSubscription(r.Context(), &s); err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		h.reload()
		h.configChanged("subscriptions", "created", s.ID, s.Name)
		writeJSON(w, http.StatusCreated, maskSubscription(s))
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/POST only")
	}
}

// subscriptionsByID serves GET/PUT/DELETE /api/v1/subscriptions/{id} and
// POST /api/v1/subscriptions/{id}/test.
func (h *Handler) subscriptionsByID(w http.ResponseWriter, r *http.Request) {
	id, rest := pathID(r.URL.Path[len("/api/v1/subscriptions/"):])
	if id == 0 {
		writeErr(w, http.StatusBadRequest, "bad_id", "numeric id required")
		return
	}
	if rest == "test" {
		h.subscriptionTest(w, r, id)
		return
	}
	if rest != "" {
		writeErr(w, http.StatusNotFound, "not_found", "unknown subscription action")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s, err := h.db.GetSubscription(r.Context(), id)
		if err != nil {
			statusAndWrite(w, unwrapNoRows(err))
			return
		}
		writeJSON(w, http.StatusOK, maskSubscription(*s))
	case http.MethodPut:
		var s store.Subscription
		if !decodeBody(w, r, &s) {
			return
		}
		s.ID = id
		// keep-if-masked: a masked credential override that came back
		// untouched keeps its stored value
		if stored, err := h.db.GetSubscription(r.Context(), id); err == nil {
			for k, v := range s.Overrides {
				if v == maskSentinel {
					s.Overrides[k] = stored.Overrides[k]
				}
			}
		}
		if !h.validSubscription(w, r.Context(), &s) {
			return
		}
		if err := h.db.UpdateSubscription(r.Context(), &s); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("subscriptions", "updated", s.ID, s.Name)
		writeJSON(w, http.StatusOK, maskSubscription(s))
	case http.MethodDelete:
		if err := h.db.DeleteSubscription(r.Context(), id); err != nil {
			statusAndWrite(w, err)
			return
		}
		h.reload()
		h.configChanged("subscriptions", "deleted", id, "")
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT/DELETE only")
	}
}

// unwrapNoRows maps a wrapped sql.ErrNoRows onto the bare sentinel the
// shared status writer recognizes.
func unwrapNoRows(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return sql.ErrNoRows
	}
	return err
}

// validSubscription normalizes and validates a subscription in place,
// answering 400/409 itself when it is not acceptable: a name (unique, ≤64
// runes), an existing channel, overrides limited to that channel type's
// recipient fields, a valid selector and quiet-hours window.
func (h *Handler) validSubscription(w http.ResponseWriter, ctx context.Context, s *store.Subscription) bool {
	s.Name = strings.TrimSpace(s.Name)
	s.Channel = strings.TrimSpace(s.Channel)
	s.QuietHours = strings.TrimSpace(s.QuietHours)
	if s.Name == "" || s.Channel == "" {
		writeErr(w, http.StatusBadRequest, "missing", "name and channel required")
		return false
	}
	if utf8.RuneCountInString(s.Name) > subscriptionNameMax {
		writeErr(w, http.StatusBadRequest, "name_too_long", fmt.Sprintf("name is limited to %d characters", subscriptionNameMax))
		return false
	}
	if err := s.Match.Validate(); err != nil {
		writeMatchErr(w, err)
		return false
	}
	if s.QuietHours != "" {
		if strings.HasPrefix(s.QuietHours, "@") {
			iv, err := h.db.FindMuteIntervalByName(ctx, strings.TrimPrefix(s.QuietHours, "@"))
			if err != nil || iv == nil {
				writeErr(w, http.StatusBadRequest, "bad_quiet_hours", "unknown mute interval "+s.QuietHours)
				return false
			}
		} else if _, _, err := subscription.ParseQuietHours(s.QuietHours); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_quiet_hours", err.Error())
			return false
		}
	}
	trimmed := map[string]string{}
	for k, v := range s.Overrides {
		if v = strings.TrimSpace(v); v != "" {
			trimmed[k] = v
		}
	}
	s.Overrides = trimmed
	channels, err := h.db.ListChannels(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return false
	}
	var chType, chMode string
	for _, c := range channels {
		if c.Name == s.Channel {
			chType = c.Type
			chMode = c.EffectiveMode()
		}
	}
	if chType == "" {
		writeErr(w, http.StatusBadRequest, "unknown_channel", fmt.Sprintf("channel %q does not exist", s.Channel))
		return false
	}
	if err := channel.ValidateOverrides(chType, s.Overrides); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_overrides", err.Error())
		return false
	}
	// A template channel carries no recipient of its own: every recipient
	// field must be supplied per subscriber (v0.3 #111). A broadcast channel
	// may also be used, with optional personal overrides.
	if chMode == store.ChannelModeTemplate {
		var missing []string
		for _, k := range channel.RecipientKeys(chType) {
			if strings.TrimSpace(s.Overrides[k]) == "" {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			writeErr(w, http.StatusBadRequest, "recipient_required",
				fmt.Sprintf("template channel %q needs subscriber overrides for: %s", s.Channel, strings.Join(missing, ", ")))
			return false
		}
	}
	existing, err := h.db.ListSubscriptions(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return false
	}
	for _, e := range existing {
		if e.Name == s.Name && e.ID != s.ID {
			writeErr(w, http.StatusConflict, "name_taken", fmt.Sprintf("a subscription named %q already exists", s.Name))
			return false
		}
	}
	return true
}

// subscriptionTest sends a test message to the subscriber's destination,
// synchronously so the caller sees the channel's answer (like the channel
// test button, bypassing the dispatcher and quiet hours).
func (h *Handler) subscriptionTest(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	s, err := h.db.GetSubscription(r.Context(), id)
	if err != nil {
		statusAndWrite(w, unwrapNoRows(err))
		return
	}
	ch, err := subscription.BuildTarget(r.Context(), h.db, *s)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "build", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	msg := bellapi.RenderedMessage{
		Title: "🧪【信息】MiBeeBell 订阅测试", Body: fmt.Sprintf("subscription test: %s\n— MiBeeBell · admin", s.Name),
		Severity: bellapi.SeverityInfo, Lang: "zh-CN",
	}
	if err := ch.Send(ctx, msg); err != nil {
		writeErr(w, http.StatusBadGateway, "send", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "subscription": s.Name})
}
