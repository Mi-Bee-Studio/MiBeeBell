package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channelurl"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/importers"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// channelsImport serves POST /api/v1/channels/import (#129):
// body is either JSON {"urls":[...],"items":[{url,name}], "dry_run":bool}
// or plain text with one Apprise/Shoutrrr/bell URL per line.
func (h *Handler) channelsImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_body", err.Error())
		return
	}
	dry := r.URL.Query().Get("dry_run") == "1" || r.URL.Query().Get("apply") == "0"
	if strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		var meta struct {
			DryRun *bool `json:"dry_run"`
		}
		if json.Unmarshal(raw, &meta) == nil && meta.DryRun != nil {
			dry = *meta.DryRun
		}
	}
	rep, err := importers.ParseChannelURLs(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_import", err.Error())
		return
	}
	created := []string{}
	if !dry {
		existing, _ := h.db.ListChannels(r.Context())
		names := map[string]bool{}
		for _, c := range existing {
			names[c.Name] = true
		}
		for _, d := range rep.Channels {
			if names[d.Name] {
				rep.Warnings = append(rep.Warnings, "channel "+d.Name+" already exists — skipped")
				continue
			}
			if _, berr := channel.Build(d.Type, d.Config); berr != nil {
				rep.Unsupported = append(rep.Unsupported, d.Name+" ("+d.Type+"): "+berr.Error())
				continue
			}
			cfgJSON, _ := json.Marshal(d.Config)
			c := &store.Channel{Name: d.Name, Type: d.Type, ConfigJSON: string(cfgJSON), Enabled: true, Mode: store.ChannelModeBroadcast}
			if ierr := h.db.InsertChannel(r.Context(), c); ierr != nil {
				rep.Unsupported = append(rep.Unsupported, d.Name+": "+ierr.Error())
				continue
			}
			names[d.Name] = true
			created = append(created, d.Name)
		}
		if len(created) > 0 {
			h.reload()
			h.configChanged("channels", "imported", 0, "")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run": dry, "created": created, "channels": rep.Channels,
		"unsupported": rep.Unsupported, "warnings": rep.Warnings,
	})
}

// channelsExport serves GET /api/v1/channels/export?include_secrets=1:
// one portable bell:// URL per channel (secrets masked by default).
func (h *Handler) channelsExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	include := r.URL.Query().Get("include_secrets") == "1"
	cs, err := h.db.ListChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	urls := make([]string, 0, len(cs))
	for _, c := range cs {
		var cfg map[string]string
		_ = json.Unmarshal([]byte(c.ConfigJSON), &cfg)
		hidden := map[string]bool{}
		if !include {
			// Capability URLs embed credentials for these platforms.
			capabilityURL := map[string]bool{"discord_webhook": true, "slack_webhook": true, "feishu_robot": true}[c.Type]
			for k := range cfg {
				if capabilityURL && (k == "url" || k == "webhook") {
					hidden[k] = true
					continue
				}
				lk := strings.ToLower(k)
				if strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "password") || strings.Contains(lk, "key") || strings.Contains(lk, "auth") || strings.Contains(lk, "webhook") {
					hidden[k] = true
				}
			}
		}
		urls = append(urls, channelurl.Format(c.Type, cfg, hidden))
	}
	writeJSON(w, http.StatusOK, map[string]any{"urls": urls})
}

// channelNotify sends an arbitrary notification through one channel (#129
// CLI/scripting/CI). Unlike channelTest the caller supplies title/body.
func (h *Handler) channelNotify(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	var req struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
		Lang     string `json:"lang"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Title) == "" {
		writeErr(w, http.StatusBadRequest, "missing", "title is required")
		return
	}
	if req.Severity == "" {
		req.Severity = bellapi.SeverityInfo
	}
	switch req.Severity {
	case bellapi.SeverityInfo, bellapi.SeverityWarning, bellapi.SeverityError, bellapi.SeverityCritical:
	default:
		writeErr(w, http.StatusBadRequest, "bad_severity", "severity must be info|warning|error|critical")
		return
	}
	if req.Lang == "" {
		req.Lang = "zh-CN"
	}
	cs, err := h.db.ListChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	var row *store.Channel
	for i := range cs {
		if cs[i].Name == name {
			row = &cs[i]
			break
		}
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, "not_found", "no such channel")
		return
	}
	if row.EffectiveMode() == store.ChannelModeTemplate {
		writeErr(w, http.StatusBadRequest, "template_channel", "template channels are not broadcast targets")
		return
	}
	var cfg map[string]string
	_ = json.Unmarshal([]byte(row.ConfigJSON), &cfg)
	ch, err := channel.Build(row.Type, cfg)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "build", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	msg := bellapi.RenderedMessage{Title: req.Title, Body: req.Body, Severity: req.Severity, Lang: req.Lang}
	if err := ch.Send(ctx, msg); err != nil {
		writeErr(w, http.StatusBadGateway, "send", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "channel": name})
}

// importAny serves POST /api/v1/import?format=auto&apply=1 (#129): detects
// Apprise URLs, rule packs, Alertmanager, Grafana OnCall or Opsgenie exports
// and returns a draft report with a readable unsupported list. Dry-run by
// default; apply=1 creates the parsed channels and applies rules.
func (h *Handler) importAny(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read_body", err.Error())
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = r.Header.Get("X-Bell-Import-Format")
	}
	dry := r.URL.Query().Get("apply") != "1"
	rep, err := importers.Parse(raw, format)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_import", err.Error())
		return
	}
	createdCh := []string{}
	ruleRep := ruleImportReport{DryRun: dry, Created: []string{}, Updated: []string{}, Unchanged: []string{}, Errors: []string{}}
	if !dry {
		existing, _ := h.db.ListChannels(r.Context())
		names := map[string]bool{}
		for _, c := range existing {
			names[c.Name] = true
		}
		for _, d := range rep.Channels {
			if names[d.Name] {
				continue
			}
			if _, berr := channel.Build(d.Type, d.Config); berr != nil {
				rep.Warnings = append(rep.Warnings, "skipped channel "+d.Name+": "+berr.Error())
				continue
			}
			cfgJSON, _ := json.Marshal(d.Config)
			c := &store.Channel{Name: d.Name, Type: d.Type, ConfigJSON: string(cfgJSON), Enabled: true, Mode: store.ChannelModeBroadcast}
			if ierr := h.db.InsertChannel(r.Context(), c); ierr != nil {
				rep.Warnings = append(rep.Warnings, "channel "+d.Name+": "+ierr.Error())
				continue
			}
			names[d.Name] = true
			createdCh = append(createdCh, d.Name)
		}
		if len(rep.Rules) > 0 {
			ruleRep, err = h.applyRuleBundle(r.Context(), rep.Rules, false)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "rules", err.Error())
				return
			}
		}
		if len(createdCh) > 0 {
			h.reload()
			h.configChanged("channels", "imported", 0, "")
		}
	} else if len(rep.Rules) > 0 {
		// dry-run rule validation still gives a useful preview report
		ruleRep, _ = h.applyRuleBundle(r.Context(), rep.Rules, true)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dry_run": dry, "format": rep.Format, "channels": rep.Channels, "rules": rep.Rules,
		"created_channels": createdCh, "rules_report": ruleRep,
		"unsupported": rep.Unsupported, "warnings": rep.Warnings,
	})
}
