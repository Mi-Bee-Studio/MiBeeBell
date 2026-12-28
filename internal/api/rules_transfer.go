package api

import (
	"context"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"gopkg.in/yaml.v3"
)

// ruleBundle is the portable rules pack (#130): export → import is lossless
// for every rule field, JSON or YAML.
type ruleBundle struct {
	Version    int         `json:"version" yaml:"version"`
	ExportedAt string      `json:"exported_at,omitempty" yaml:"exported_at,omitempty"`
	Rules      []rule.Rule `json:"rules" yaml:"rules"`
}

// rulesExport serves GET /api/v1/rules/export[?format=yaml].
func (h *Handler) rulesExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method", "GET only")
		return
	}
	rules, err := h.db.ListRules(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	if rules == nil {
		rules = []rule.Rule{}
	}
	bundle := ruleBundle{Version: 1, ExportedAt: time.Now().UTC().Format(time.RFC3339), Rules: rules}
	if strings.EqualFold(r.URL.Query().Get("format"), "yaml") {
		out, yerr := yaml.Marshal(bundle)
		if yerr != nil {
			writeErr(w, http.StatusInternalServerError, "yaml", yerr.Error())
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		_, _ = w.Write(out)
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

// ruleImportReport is the readable import diff report (dry-run safe).
type ruleImportReport struct {
	DryRun    bool     `json:"dry_run"`
	Created   []string `json:"created"`
	Updated   []string `json:"updated"`
	Unchanged []string `json:"unchanged"`
	Errors    []string `json:"errors"`
}

// rulesImport serves POST /api/v1/rules/import[?dry_run=1]. Body may be JSON
// or YAML: either the bundle shape above or a bare rules array. Matching is
// by rule name; existing rules are updated in place (kept: id, last_triggered).
func (h *Handler) rulesImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	body := make([]byte, 0, 4096)
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			body = append(body, buf[:n]...)
			if len(body) > 4<<20 {
				writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "rules pack > 4MB")
				return
			}
		}
		if err != nil {
			break
		}
	}
	var bundle ruleBundle
	var arr []rule.Rule
	if err := yaml.Unmarshal(body, &bundle); err != nil || len(bundle.Rules) == 0 {
		if err2 := yaml.Unmarshal(body, &arr); err2 != nil {
			writeErr(w, http.StatusBadRequest, "bad_json", "expected a rules bundle or array (JSON/YAML)")
			return
		}
		bundle.Rules = arr
	}
	dry := r.URL.Query().Get("dry_run") == "1" || r.URL.Query().Get("dry_run") == "true"
	report, err := h.applyRuleBundle(r.Context(), bundle.Rules, dry)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// applyRuleBundle validates and (unless dryRun) applies a rules pack diff.
func (h *Handler) applyRuleBundle(ctx context.Context, in []rule.Rule, dry bool) (ruleImportReport, error) {
	report := ruleImportReport{DryRun: dry, Created: []string{}, Updated: []string{}, Unchanged: []string{}, Errors: []string{}}
	existing, err := h.db.ListRules(ctx)
	if err != nil {
		return report, err
	}
	byName := map[string]rule.Rule{}
	for _, e := range existing {
		byName[e.Name] = e
	}
	channels, _ := h.db.ListChannels(ctx)
	chNames := map[string]bool{}
	for _, c := range channels {
		chNames[c.Name] = true
	}
	seen := map[string]bool{}
	changed := false
	for i := range in {
		rl := in[i]
		rl.Name = strings.TrimSpace(rl.Name)
		if rl.Name == "" {
			report.Errors = append(report.Errors, "rule #"+strconv.Itoa(i)+": name is required")
			continue
		}
		if seen[rl.Name] {
			report.Errors = append(report.Errors, rl.Name+": duplicate name in bundle")
			continue
		}
		seen[rl.Name] = true
		if err := rl.Match.Validate(); err != nil {
			report.Errors = append(report.Errors, rl.Name+": match: "+err.Error())
			continue
		}
		if len(rl.Channels) == 0 {
			report.Errors = append(report.Errors, rl.Name+": channels is required")
			continue
		}
		badCh := false
		for _, ch := range rl.Channels {
			if !chNames[ch] {
				report.Errors = append(report.Errors, rl.Name+": unknown channel "+ch)
				badCh = true
			}
		}
		if badCh {
			continue
		}
		if rl.CooldownSeconds == 0 {
			rl.CooldownSeconds = 300
		}
		if rl.DedupSeconds == 0 {
			rl.DedupSeconds = 60
		}
		if rl.PersistFilter == 0 {
			rl.PersistFilter = 1
		}
		if rl.Priority == 0 {
			rl.Priority = 100
		}
		if old, ok := byName[rl.Name]; ok {
			rl.ID = old.ID
			if sameRule(old, rl) {
				report.Unchanged = append(report.Unchanged, rl.Name)
				continue
			}
			report.Updated = append(report.Updated, rl.Name)
			if !dry {
				if err := h.db.UpdateRule(ctx, &rl); err != nil {
					report.Errors = append(report.Errors, rl.Name+": "+err.Error())
					continue
				}
				changed = true
			}
		} else {
			report.Created = append(report.Created, rl.Name)
			if !dry {
				if err := h.db.InsertRule(ctx, &rl); err != nil {
					report.Errors = append(report.Errors, rl.Name+": "+err.Error())
					continue
				}
				changed = true
			}
		}
	}
	if changed {
		h.reload()
		h.configChanged("rules", "imported", 0, "")
	}
	return report, nil
}

func sameRule(a, b rule.Rule) bool {
	a.ID, b.ID = 0, 0
	return reflect.DeepEqual(a, b)
}
