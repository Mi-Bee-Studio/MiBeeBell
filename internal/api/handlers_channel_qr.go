package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/qrconnect"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

// ── channel QR onboarding (ClawBot / QQ official bot) ──────────────────

// saveQRChannel persists the credentials returned by a confirmed QR flow.
// Existing channels keep every other config field and their mode; new ones
// are created enabled in broadcast mode (the flow supplies the recipient
// key). Credentials are encrypted at rest by the store cipher automatically.
func (h *Handler) saveQRChannel(ctx context.Context, meta qrconnect.SaveContext, creds map[string]string) (int64, string, error) {
	if len(creds) == 0 {
		return 0, "", errors.New("QR flow returned no credentials")
	}
	saveCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if meta.ChannelID > 0 {
		row, err := h.db.GetChannel(saveCtx, meta.ChannelID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return 0, "", errors.New("channel no longer exists")
			}
			return 0, "", fmt.Errorf("load channel: %w", err)
		}
		if row.Type != meta.Type {
			return 0, "", fmt.Errorf("channel %q is type %s, not %s", row.Name, row.Type, meta.Type)
		}
		cfg := map[string]string{}
		if strings.TrimSpace(row.ConfigJSON) != "" {
			if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
				return 0, "", errors.New("existing channel config is not valid JSON")
			}
		}
		if cfg == nil {
			cfg = map[string]string{}
		}
		for k, v := range creds {
			if v != "" {
				cfg[k] = v
			}
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return 0, "", fmt.Errorf("marshal channel config: %w", err)
		}
		row.ConfigJSON = string(b)
		if row.Name == "" {
			return 0, "", errors.New("channel has no name")
		}
		if err := h.db.UpdateChannel(saveCtx, &row); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return 0, "", errors.New("channel no longer exists")
			}
			return 0, "", qrChannelSaveErr(err, row.Name)
		}
		h.reload()
		h.configChanged("channels", "updated", row.ID, row.Name)
		return row.ID, row.Name, nil
	}
	name := strings.TrimSpace(meta.Name)
	if name == "" {
		return 0, "", errors.New("channel name is required")
	}
	cfg := map[string]string{}
	for k, v := range creds {
		if v != "" {
			cfg[k] = v
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return 0, "", fmt.Errorf("marshal channel config: %w", err)
	}
	row := &store.Channel{
		Name:       name,
		Type:       meta.Type,
		ConfigJSON: string(b),
		Enabled:    true,
		Mode:       store.ChannelModeBroadcast,
	}
	if err := h.db.InsertChannel(saveCtx, row); err != nil {
		return 0, "", qrChannelSaveErr(err, name)
	}
	h.reload()
	h.configChanged("channels", "created", row.ID, row.Name)
	return row.ID, row.Name, nil
}

// qrChannelSaveErr keeps raw SQL out of the user-visible QR session message
// while making the common duplicate-name failure actionable.
func qrChannelSaveErr(err error, name string) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate") {
		return fmt.Errorf("a channel named %q already exists", name)
	}
	return fmt.Errorf("save channel: %w", err)
}

func (h *Handler) channelQRStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	var req qrconnect.StartRequest
	if !decodeBody(w, r, &req) {
		return
	}
	req.Type = strings.TrimSpace(req.Type)
	req.Name = strings.TrimSpace(req.Name)
	if req.Type != "clawbot" && req.Type != "qqbot" {
		writeErr(w, http.StatusBadRequest, "bad_type", "QR connect supports clawbot and qqbot only")
		return
	}
	if req.ChannelID > 0 {
		row, err := h.db.GetChannel(r.Context(), req.ChannelID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "not_found", "no such channel")
				return
			}
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		if row.Type != req.Type {
			writeErr(w, http.StatusBadRequest, "type_mismatch",
				fmt.Sprintf("channel %q is type %s, not %s", row.Name, row.Type, req.Type))
			return
		}
		req.Name = row.Name
	} else {
		if req.Name == "" {
			writeErr(w, http.StatusBadRequest, "missing_name", "name is required for a new channel")
			return
		}
		rows, err := h.db.ListChannels(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		for _, c := range rows {
			if c.Name == req.Name {
				writeErr(w, http.StatusBadRequest, "name_exists", "a channel with that name already exists")
				return
			}
		}
	}
	snap, err := h.qr.Start(r.Context(), req)
	if err != nil {
		if errors.Is(err, qrconnect.ErrBadRequest) {
			writeErr(w, http.StatusBadRequest, "qr_start", err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, "qr_start", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *Handler) channelQRByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(r.URL.Path[len("/api/v1/channels/qr/"):], "/")
	parts := strings.SplitN(rest, "/", 2)
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	if id == "" {
		writeErr(w, http.StatusNotFound, "not_found", "missing session id")
		return
	}
	switch action {
	case "verify":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
			return
		}
		var body struct {
			Code string `json:"code"`
		}
		if !decodeBody(w, r, &body) {
			return
		}
		if err := h.qr.Verify(id, body.Code); err != nil {
			switch {
			case errors.Is(err, qrconnect.ErrNotFound):
				writeErr(w, http.StatusNotFound, "not_found", "qr session not found")
			case errors.Is(err, qrconnect.ErrBadRequest), errors.Is(err, qrconnect.ErrNotAwaitingCode):
				writeErr(w, http.StatusBadRequest, "verify", err.Error())
			default:
				writeErr(w, http.StatusInternalServerError, "verify", err.Error())
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "":
		switch r.Method {
		case http.MethodGet:
			snap, err := h.qr.Get(id)
			if err != nil {
				if errors.Is(err, qrconnect.ErrNotFound) {
					writeErr(w, http.StatusNotFound, "not_found", "qr session not found")
					return
				}
				writeErr(w, http.StatusInternalServerError, "qr_get", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, snap)
		case http.MethodDelete:
			if _, err := h.qr.Cancel(id); err != nil {
				if errors.Is(err, qrconnect.ErrNotFound) {
					writeErr(w, http.StatusNotFound, "not_found", "qr session not found")
					return
				}
				writeErr(w, http.StatusInternalServerError, "qr_cancel", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
		default:
			writeErr(w, http.StatusMethodNotAllowed, "method", "GET/DELETE only")
		}
	default:
		writeErr(w, http.StatusNotFound, "not_found", "unknown qr action")
	}
}
