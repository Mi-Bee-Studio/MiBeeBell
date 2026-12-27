package api

import (
	"net/http"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
)

// settingsAI serves GET/PUT /api/v1/settings/ai — the frontend AI
// configuration page. AI analyzers and enrich processors are assembled at
// startup, so a successful PUT persists to the yaml and reports
// restart_required (no hot reload for this axis).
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

type aiGatesDTO struct {
	Enabled       bool    `json:"enabled"`
	Shadow        bool    `json:"shadow"`
	Suppress      bool    `json:"suppress"`
	Aggregate     bool    `json:"aggregate"`
	Dispatch      bool    `json:"dispatch"`
	MinConfidence float64 `json:"min_confidence"`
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
	Gates                   aiGatesDTO      `json:"gates"`   // ADR-036 high-risk pipeline intervention
	Rewrite                 aiRewriteDTO    `json:"rewrite"` // annotate-tier text rewrite
	Providers               []aiProviderDTO `json:"providers"`
}

type enrichDTO struct {
	Name           string            `json:"name"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Stage          string            `json:"stage"`
}

func toProviderDTO(p config.AIProvider) aiProviderDTO {
	return aiProviderDTO{p.Name, p.BaseURL, p.APIKey, p.Model, p.TimeoutSeconds, p.Lang}
}

func fromProviderDTO(p aiProviderDTO) config.AIProvider {
	return config.AIProvider{Name: p.Name, BaseURL: p.BaseURL, APIKey: p.APIKey, Model: p.Model, TimeoutSeconds: p.TimeoutSeconds, Lang: p.Lang}
}

func (h *Handler) settingsAIGet(w http.ResponseWriter) {
	if h.baseCfg == nil {
		writeErr(w, http.StatusInternalServerError, "no_config", "config source not wired")
		return
	}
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
			Gates: aiGatesDTO{
				Enabled: c.AI.Gates.Enabled, Shadow: c.AI.Gates.Shadow,
				Suppress: c.AI.Gates.Suppress, Aggregate: c.AI.Gates.Aggregate,
				Dispatch: c.AI.Gates.Dispatch, MinConfidence: c.AI.Gates.MinConfidence,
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
		out.Enrich = append(out.Enrich, enrichDTO{Name: e.Name, URL: e.URL, Headers: hdrs, TimeoutSeconds: e.TimeoutSeconds, Stage: e.Stage})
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
		Gates: config.AIGates{
			Enabled: body.AI.Gates.Enabled, Shadow: body.AI.Gates.Shadow,
			Suppress: body.AI.Gates.Suppress, Aggregate: body.AI.Gates.Aggregate,
			Dispatch: body.AI.Gates.Dispatch, MinConfidence: body.AI.Gates.MinConfidence,
		},
		Rewrite: config.AIRewrite{
			Enabled:      body.AI.Rewrite.Enabled,
			Instructions: body.AI.Rewrite.Instructions,
			Styles:       rewriteStylesCfg(body.AI.Rewrite.Styles),
		},
	}
	// keep-if-masked: credential fields echoed back as *** retain the
	// stored value (same semantics as channel configs).
	for _, p := range body.AI.Providers {
		cp := fromProviderDTO(p)
		if cp.APIKey == maskedSecret {
			for _, old := range h.baseCfg.AI.Providers {
				if old.Name == cp.Name {
					cp.APIKey = old.APIKey
					break
				}
			}
		}
		if cp.APIKey == maskedSecret {
			cp.APIKey = "" // no stored counterpart: treat as unset
		}
		newAI.Providers = append(newAI.Providers, cp)
	}
	var newEnrich []config.EnrichEndpoint
	for _, e := range body.Enrich {
		ce := config.EnrichEndpoint{Name: e.Name, URL: e.URL, Headers: map[string]string{}, TimeoutSeconds: e.TimeoutSeconds, Stage: e.Stage}
		for k, v := range e.Headers {
			if v == maskedSecret {
				for _, old := range h.baseCfg.Enrich {
					if old.Name == e.Name {
						if oldV, ok := old.Headers[k]; ok {
							v = oldV
						}
						break
					}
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
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "restart_required": true})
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
