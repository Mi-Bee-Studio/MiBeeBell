package api

import (
	"fmt"
	"net/http"
	"os"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"gopkg.in/yaml.v3"
)

// Settings-section endpoints (ADR-035): every operational knob a maintainer
// may want to turn without SSH lands on the settings page. Each section has
// its own snake_case DTO (config structs are yaml-tagged — json decoding
// them silently drops underscored keys), persists via WriteSections and
// reports restart_required — except the password change, which is hot.

type telemetryDTO struct {
	Enabled     bool              `json:"enabled"`
	Endpoint    string            `json:"endpoint"`
	Protocol    string            `json:"protocol"`
	Insecure    bool              `json:"insecure"`
	Headers     map[string]string `json:"headers"`
	SampleRatio float64           `json:"sample_ratio"`
}

func toTelemetryDTO(o config.Otel) telemetryDTO {
	hdrs := map[string]string{}
	for k, v := range o.Headers {
		if v != "" {
			hdrs[k] = maskedSecret // credentials: masked on read
		} else {
			hdrs[k] = v
		}
	}
	return telemetryDTO{o.Enabled, o.Endpoint, o.Protocol, o.Insecure, hdrs, o.SampleRatio}
}

func (h *Handler) settingsTelemetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, toTelemetryDTO(h.baseCfg.Otel))
		return
	}
	var in telemetryDTO
	if !decodeBody(w, r, &in) {
		return
	}
	next := config.Otel{
		Enabled: in.Enabled, Endpoint: in.Endpoint, Protocol: in.Protocol,
		Insecure: in.Insecure, Headers: map[string]string{}, SampleRatio: in.SampleRatio,
		ServiceName: h.baseCfg.Otel.ServiceName,
	}
	// keep-if-masked headers
	for k, v := range in.Headers {
		if v == maskedSecret {
			if old, ok := h.baseCfg.Otel.Headers[k]; ok {
				v = old
			} else {
				v = ""
			}
		}
		next.Headers[k] = v
	}
	if err := config.ValidateOtelSection(next); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{"otel": next}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.Otel = next
	h.configChanged("settings", "updated", 0, "otel")
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
}

type ingestDTO struct {
	// informational: the lists stay managed by their own surfaces
	MQTTBrokers   int `json:"mqtt_brokers"`
	WebhookTokens int `json:"webhook_tokens"`
}

// diskIngest re-reads the ingest section straight from the yaml: the lists
// this DTO does not expose must survive a section rewrite even when the
// file was edited behind the process's back.
func (h *Handler) diskIngest() (mqtt []config.MQTTBroker, tokens []config.WebhookToken) {
	raw, err := os.ReadFile(h.cfgPath) // #nosec G304 -- admin-owned config path wired at startup
	if err != nil {
		return h.baseCfg.Ingest.MQTT, h.baseCfg.Ingest.WebhookTokens
	}
	var doc struct {
		Ingest config.Ingest `yaml:"ingest"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return h.baseCfg.Ingest.MQTT, h.baseCfg.Ingest.WebhookTokens
	}
	return doc.Ingest.MQTT, doc.Ingest.WebhookTokens
}

func (h *Handler) settingsIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	mqtt, tokens := h.diskIngest()
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, ingestDTO{
			MQTTBrokers: len(mqtt), WebhookTokens: len(tokens),
		})
		return
	}
	var in ingestDTO
	if !decodeBody(w, r, &in) {
		return
	}
	next := config.Ingest{
		MQTT: mqtt, WebhookTokens: tokens, // disk truth rides along unchanged
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{"ingest": next}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.Ingest = next
	h.configChanged("settings", "updated", 0, "ingest")
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
}

type renderDTO struct {
	DefaultLang string `json:"default_lang"`
	Timezone    string `json:"timezone"`
}

func (h *Handler) settingsRender(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, renderDTO{h.baseCfg.Render.DefaultLang, h.baseCfg.Render.Timezone})
		return
	}
	var in renderDTO
	if !decodeBody(w, r, &in) {
		return
	}
	next := config.Render{DefaultLang: in.DefaultLang, Timezone: in.Timezone}
	if err := config.ValidateRenderSection(next); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{"render": next}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.Render = next
	h.configChanged("settings", "updated", 0, "render")
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
}

type retentionDTO struct {
	Events        string `json:"events"`
	Notifications string `json:"notifications"`
	Deliveries    string `json:"deliveries"`
	StaleSources  string `json:"stale_sources"`
}

func (h *Handler) settingsRetention(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	if r.Method == http.MethodGet {
		rt := h.baseCfg.Storage.Retention
		writeJSON(w, http.StatusOK, retentionDTO{rt.Events, rt.Notifications, rt.Deliveries, rt.StaleSources})
		return
	}
	var in retentionDTO
	if !decodeBody(w, r, &in) {
		return
	}
	next := config.Retention{Events: in.Events, Notifications: in.Notifications, Deliveries: in.Deliveries, StaleSources: in.StaleSources}
	if err := config.ValidateRetentionSection(next); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{
		"storage": config.Storage{
			Driver: h.baseCfg.Storage.Driver, Path: h.baseCfg.Storage.Path, Retention: next,
		},
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.Storage.Retention = next
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
}

// changePassword serves POST /api/v1/auth/password — hot admin password
// change: verify the current password, persist the new bcrypt hash, then
// re-derive the JWT signing key so every existing session stops working
// immediately (re-login required, by design).
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	h.pwMu.Lock()
	defer h.pwMu.Unlock()
	if h.password == "" {
		writeErr(w, http.StatusForbidden, "login_disabled", "no password hash configured")
		return
	}
	if !config.CheckPassword(h.password, req.CurrentPassword) {
		writeErr(w, http.StatusForbidden, "wrong_current", "current password does not match")
		return
	}
	if len(req.NewPassword) < 8 {
		writeErr(w, http.StatusBadRequest, "too_short", "new password must be at least 8 characters")
		return
	}
	hash, err := config.HashPassword(req.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{
		"auth": config.Auth{PasswordHash: hash},
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.password = hash
	h.cfgMu.Lock()
	h.baseCfg.Auth.PasswordHash = hash
	h.cfgMu.Unlock()
	if h.auth != nil {
		h.auth.Reset(hash) // all existing tokens die now
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "changed", "relogin_required": true})
}

// ── channel health probe (P0-2) ─────────────────────────────────────────

type healthCheckDTO struct {
	Enabled         bool `json:"enabled"`
	IntervalSeconds int  `json:"interval_seconds"`
	TimeoutSeconds  int  `json:"timeout_seconds"`
}

// settingsHealthCheck GET/PUT the periodic channel probe cadence. Each
// probe sends a real message to every enabled channel, so the interval is
// clamped to a 5-minute floor. Restart required (same as the other
// operational sections).
func (h *Handler) settingsHealthCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	if r.Method == http.MethodGet {
		hc := h.baseCfg.HealthCheck
		writeJSON(w, http.StatusOK, healthCheckDTO{hc.Enabled, hc.IntervalSeconds, hc.TimeoutSeconds})
		return
	}
	var in healthCheckDTO
	if !decodeBody(w, r, &in) {
		return
	}
	if in.Enabled && in.IntervalSeconds < 300 {
		writeErr(w, http.StatusBadRequest, "invalid", "interval_seconds must be >= 300 when enabled (each probe messages every channel)")
		return
	}
	if in.IntervalSeconds > 604800 {
		writeErr(w, http.StatusBadRequest, "invalid", "interval_seconds must be <= 604800 (7d)")
		return
	}
	next := config.HealthCheck{
		Enabled:         in.Enabled,
		IntervalSeconds: in.IntervalSeconds,
		TimeoutSeconds:  in.TimeoutSeconds,
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{"health_check": next}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.HealthCheck = next
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
}

// ── daily digest (P0-3) ────────────────────────────────────────────────

type digestDTO struct {
	Enabled  bool     `json:"enabled"`
	Hour     int      `json:"hour"`
	Channels []string `json:"channels"`
	MinCount int      `json:"min_count"`
}

// settingsDigest GET/PUT the daily summary cadence. Delivery bypasses the
// pipeline (a digest is a report, not an alert); restart required.
func (h *Handler) settingsDigest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
		return
	}
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	if r.Method == http.MethodGet {
		h.cfgMu.RLock()
		defer h.cfgMu.RUnlock()
	} else {
		h.cfgMu.Lock()
		defer h.cfgMu.Unlock()
	}
	if r.Method == http.MethodGet {
		d := h.baseCfg.Digest
		writeJSON(w, http.StatusOK, digestDTO{d.Enabled, d.Hour, d.Channels, d.MinCount})
		return
	}
	var in digestDTO
	if !decodeBody(w, r, &in) {
		return
	}
	if in.Hour < 0 || in.Hour > 23 {
		writeErr(w, http.StatusBadRequest, "invalid", "hour must be 0..23")
		return
	}
	if in.Enabled && len(in.Channels) == 0 {
		writeErr(w, http.StatusBadRequest, "invalid", "channels must not be empty when enabled")
		return
	}
	if in.MinCount < 0 || in.MinCount > 1000 {
		writeErr(w, http.StatusBadRequest, "invalid", "min_count must be 0..1000")
		return
	}
	// digest is a broadcast surface: template channels are subscription-only
	if chs, err := h.db.ListChannels(r.Context()); err == nil {
		modeByName := make(map[string]string, len(chs))
		for _, c := range chs {
			modeByName[c.Name] = c.EffectiveMode()
		}
		for _, name := range in.Channels {
			if modeByName[name] == store.ChannelModeTemplate {
				writeErr(w, http.StatusBadRequest, "template_channel",
					fmt.Sprintf("channel %q is a subscription template and cannot receive the daily digest", name))
				return
			}
		}
	}
	next := config.Digest{
		Enabled: in.Enabled, Hour: in.Hour,
		Channels: in.Channels, MinCount: in.MinCount,
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{"digest": next}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	h.baseCfg.Digest = next
	// hot: the runner reads the live config each minute tick
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": false})
}

// settingsDigestTest force-runs one digest delivery for the CURRENT
// yesterday window without consuming the day's delivery-once slot —
// the settings page "试发" button. The response reports what actually
// happened (sent / skipped + reason), not an unconditional "sent".
func (h *Handler) settingsDigestTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	if h.digestTick == nil {
		writeErr(w, http.StatusServiceUnavailable, "no_runner", "digest runner not wired")
		return
	}
	res := h.digestTick(r.Context(), true)
	if res.Sent {
		writeJSON(w, http.StatusOK, map[string]any{"status": "sent", "notifications": res.Count})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "skipped", "reason": res.Skipped, "notifications": res.Count})
}
