package api

import (
	"net/http"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
)

// settingsAI serves GET/PUT /api/v1/settings/ai — the frontend AI
// configuration page. AI analyzers and enrich processors are assembled at
// startup, so a successful PUT persists to the yaml and reports
// applied hot via OnConfigChanged (no restart required).
func (h *Handler) settingsAI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.settingsAIGet(w)
	case http.MethodPut:
		h.settingsAIPut(w, r)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET/PUT only")
	}
}

const maskedSecret = "***"

// DTO layer: config structs have no json tags (yaml-only), so the settings
// API speaks its own snake_case wire format.
type aiProviderDTO struct {
	ID             string `json:"id,omitempty"`
	Name           string `json:"name"`
	BaseURL        string `json:"base_url"`
	APIKey         string `json:"api_key"`
	Model          string `json:"model"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Lang           string `json:"lang"`
}

type aiDecisionDTO struct {
	Enabled          bool              `json:"enabled"`
	Embedded         bool              `json:"embedded"`
	Name             string            `json:"name"`
	BaseURL          string            `json:"base_url"`
	Model            string            `json:"model"`
	TimeoutSeconds   int               `json:"timeout_seconds"`
	Instructions     string            `json:"instructions"`
	Criteria         map[string]string `json:"criteria"`
	DowngradeChoices []string          `json:"downgrade_choices"`
	MinConfidence    float64           `json:"min_confidence"`
}

type aiRewriteDTO struct {
	Enabled      bool   `json:"enabled"`
	Instructions string `json:"instructions"`
	// Per-channel tone overrides (#68): match by exact channel name
	// (precedence) or channel type; appended to the base instructions.
	Styles []aiRewriteStyleDTO `json:"styles,omitempty"`
}

type aiRewriteStyleDTO struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
}

type aiDTO struct {
	DailyBudget     int `json:"daily_budget"`
	CacheTTLSeconds int `json:"cache_ttl_seconds"`
	// ADR-032 breaker knobs (-1 = off, 0 = default 3 / 60s)
	BreakerFailureThreshold int             `json:"breaker_failure_threshold"`
	BreakerCooldownSeconds  int             `json:"breaker_cooldown_seconds"`
	Decision                aiDecisionDTO   `json:"decision"`
	Rewrite                 aiRewriteDTO    `json:"rewrite"` // annotate-tier text rewrite
	Providers               []aiProviderDTO `json:"providers"`
}

type enrichDTO struct {
	ID             string            `json:"id,omitempty"`
	Name           string            `json:"name"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Stage          string            `json:"stage"`
	// Disabled persists the yaml switch: previously the DTO dropped it, so
	// any AI settings save resurrected disabled external enrichers (#116).
	Disabled bool `json:"disabled"`
}

func toProviderDTO(p config.AIProvider) aiProviderDTO {
	id := p.ID
	if id == "" {
		id = p.Name
	}
	return aiProviderDTO{ID: id, Name: p.Name, BaseURL: p.BaseURL, APIKey: p.APIKey, Model: p.Model, TimeoutSeconds: p.TimeoutSeconds, Lang: p.Lang}
}

func fromProviderDTO(p aiProviderDTO) config.AIProvider {
	return config.AIProvider{ID: p.ID, Name: p.Name, BaseURL: p.BaseURL, APIKey: p.APIKey, Model: p.Model, TimeoutSeconds: p.TimeoutSeconds, Lang: p.Lang}
}

func (h *Handler) settingsAIGet(w http.ResponseWriter) {
	if h.baseCfg == nil {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	c := h.baseCfg
	out := struct {
		AI     aiDTO       `json:"ai"`
		Enrich []enrichDTO `json:"enrich"`
	}{
		AI: aiDTO{
			DailyBudget:             c.AI.DailyBudget,
			CacheTTLSeconds:         c.AI.CacheTTLSeconds,
			BreakerFailureThreshold: c.AI.BreakerFailureThreshold,
			BreakerCooldownSeconds:  c.AI.BreakerCooldownSeconds,
			Decision: aiDecisionDTO{
				Enabled: c.AI.Decision.Enabled, Embedded: c.AI.Decision.Embedded,
				Name: c.AI.Decision.Name, BaseURL: c.AI.Decision.BaseURL,
				Model: c.AI.Decision.Model, TimeoutSeconds: c.AI.Decision.TimeoutSeconds,
				Instructions: c.AI.Decision.Instructions, Criteria: c.AI.Decision.Criteria,
				DowngradeChoices: c.AI.Decision.DowngradeChoices, MinConfidence: c.AI.Decision.MinConfidence,
			},
			Rewrite: aiRewriteDTO{
				Enabled:      c.AI.Rewrite.Enabled,
				Instructions: c.AI.Rewrite.Instructions,
				Styles:       rewriteStylesDTO(c.AI.Rewrite.Styles),
			},
		},
	}
	for _, p := range c.AI.Providers {
		d := toProviderDTO(p)
		if d.APIKey != "" {
			d.APIKey = maskedSecret
		}
		out.AI.Providers = append(out.AI.Providers, d)
	}
	for _, e := range c.Enrich {
		hdrs := map[string]string{}
		for k, v := range e.Headers {
			if v != "" {
				hdrs[k] = maskedSecret
			} else {
				hdrs[k] = v
			}
		}
		id := e.ID
		if id == "" {
			id = e.Name
		}
		out.Enrich = append(out.Enrich, enrichDTO{ID: id, Name: e.Name, URL: e.URL, Headers: hdrs, TimeoutSeconds: e.TimeoutSeconds, Stage: e.Stage, Disabled: e.Disabled})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) settingsAIPut(w http.ResponseWriter, r *http.Request) {
	if h.baseCfg == nil || h.cfgPath == "" {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
	var body struct {
		AI     aiDTO       `json:"ai"`
		Enrich []enrichDTO `json:"enrich"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	newAI := config.AI{
		DailyBudget:             body.AI.DailyBudget,
		CacheTTLSeconds:         body.AI.CacheTTLSeconds,
		BreakerFailureThreshold: body.AI.BreakerFailureThreshold,
		BreakerCooldownSeconds:  body.AI.BreakerCooldownSeconds,
		Decision: config.AIDecision{
			Enabled: body.AI.Decision.Enabled, Embedded: body.AI.Decision.Embedded,
			Name: body.AI.Decision.Name, BaseURL: body.AI.Decision.BaseURL,
			Model: body.AI.Decision.Model, TimeoutSeconds: body.AI.Decision.TimeoutSeconds,
			Instructions: body.AI.Decision.Instructions, Criteria: body.AI.Decision.Criteria,
			DowngradeChoices: body.AI.Decision.DowngradeChoices, MinConfidence: body.AI.Decision.MinConfidence,
		},
		Rewrite: config.AIRewrite{
			Enabled:      body.AI.Rewrite.Enabled,
			Instructions: body.AI.Rewrite.Instructions,
			Styles:       rewriteStylesCfg(body.AI.Rewrite.Styles),
		},
	}
	// keep-if-masked: credential fields echoed back as *** retain the
	// stored value. Match by stable ID first, then name, then endpoint
	// identity (url+model / url+stage) so renaming an entry keeps its
	// stored credential instead of silently wiping it (#116).
	findOldProvider := func(cp config.AIProvider) *config.AIProvider {
		for i := range h.baseCfg.AI.Providers {
			old := &h.baseCfg.AI.Providers[i]
			if cp.ID != "" && old.ID == cp.ID {
				return old
			}
		}
		for i := range h.baseCfg.AI.Providers {
			old := &h.baseCfg.AI.Providers[i]
			if old.Name == cp.Name {
				return old
			}
		}
		for i := range h.baseCfg.AI.Providers {
			old := &h.baseCfg.AI.Providers[i]
			if old.BaseURL == cp.BaseURL && old.Model == cp.Model {
				return old
			}
		}
		return nil
	}
	for _, p := range body.AI.Providers {
		cp := fromProviderDTO(p)
		old := findOldProvider(cp)
		if old != nil {
			if cp.APIKey == maskedSecret {
				cp.APIKey = old.APIKey
			}
			if cp.ID == "" {
				if old.ID != "" {
					cp.ID = old.ID
				} else {
					cp.ID = old.Name
				}
			}
		} else if cp.ID == "" {
			cp.ID = cp.Name
		}
		if cp.APIKey == maskedSecret {
			cp.APIKey = "" // no stored counterpart: treat as unset
		}
		newAI.Providers = append(newAI.Providers, cp)
	}
	findOldEnrich := func(ce config.EnrichEndpoint) *config.EnrichEndpoint {
		for i := range h.baseCfg.Enrich {
			old := &h.baseCfg.Enrich[i]
			if ce.ID != "" && old.ID == ce.ID {
				return old
			}
		}
		for i := range h.baseCfg.Enrich {
			old := &h.baseCfg.Enrich[i]
			if old.Name == ce.Name {
				return old
			}
		}
		for i := range h.baseCfg.Enrich {
			old := &h.baseCfg.Enrich[i]
			if old.URL == ce.URL && old.Stage == ce.Stage {
				return old
			}
		}
		return nil
	}
	var newEnrich []config.EnrichEndpoint
	for _, e := range body.Enrich {
		ce := config.EnrichEndpoint{ID: e.ID, Name: e.Name, URL: e.URL, Headers: map[string]string{}, TimeoutSeconds: e.TimeoutSeconds, Stage: e.Stage, Disabled: e.Disabled}
		old := findOldEnrich(ce)
		if old != nil {
			if ce.ID == "" {
				if old.ID != "" {
					ce.ID = old.ID
				} else {
					ce.ID = old.Name
				}
			}
		} else if ce.ID == "" {
			ce.ID = ce.Name
		}
		for k, v := range e.Headers {
			if v == maskedSecret && old != nil {
				if oldV, ok := old.Headers[k]; ok {
					v = oldV
				}
			}
			if v == maskedSecret {
				v = ""
			}
			ce.Headers[k] = v
		}
		newEnrich = append(newEnrich, ce)
	}
	// mirror ApplyDefaults: providers>0 with budget/cache 0 means "unset",
	// not "off" — the startup path would fill 100/600, so persist the same
	// values the next boot would otherwise inject.
	if len(newAI.Providers) > 0 {
		if newAI.DailyBudget == 0 {
			newAI.DailyBudget = 100
		}
		if newAI.CacheTTLSeconds == 0 {
			newAI.CacheTTLSeconds = 600
		}
	}
	probe := &config.Config{AI: newAI, Enrich: newEnrich}
	if err := probe.ValidateAIEnrich(); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	if err := config.WriteSections(h.cfgPath, map[string]any{
		"ai":     newAI,
		"enrich": newEnrich,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "persist", err.Error())
		return
	}
	// in-memory copy follows the file so a GET right after PUT is truthful
	h.baseCfg.AI = newAI
	h.baseCfg.Enrich = newEnrich
	h.configChanged("settings", "updated", 0, "ai")
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": false})
}

// rewriteStylesDTO / rewriteStylesCfg convert between the wire shape and the
// config shape for ai.rewrite.styles (#68 per-channel tone overrides).
func rewriteStylesDTO(in []config.AIRewriteStyle) []aiRewriteStyleDTO {
	out := make([]aiRewriteStyleDTO, 0, len(in))
	for _, s := range in {
		out = append(out, aiRewriteStyleDTO{Name: s.Name, Type: s.Type, Instructions: s.Instructions})
	}
	return out
}

func rewriteStylesCfg(in []aiRewriteStyleDTO) []config.AIRewriteStyle {
	out := make([]config.AIRewriteStyle, 0, len(in))
	for _, s := range in {
		out = append(out, config.AIRewriteStyle{
			Name: strings.TrimSpace(s.Name), Type: strings.TrimSpace(s.Type),
			Instructions: strings.TrimSpace(s.Instructions),
		})
	}
	return out
}
