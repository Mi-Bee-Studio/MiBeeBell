package api

import (
	"math"
	"net/http"
	"slices"
	"sort"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
)

const (
	previewDefaultLimit = 500
	previewMaxLimit     = 2000
	previewSamples      = 10
)

type previewSample struct {
	ID        string            `json:"id"`
	CreatedAt int64             `json:"created_at"`
	Source    string            `json:"source"`
	SourceRef string            `json:"source_ref,omitempty"`
	Type      string            `json:"type"`
	Severity  string            `json:"severity"`
	Title     string            `json:"title"`
	Tags      map[string]string `json:"tags,omitempty"`
	Current   string            `json:"current,omitempty"` // rule that gets it without the previewed one
	Wins      bool              `json:"wins"`
}

type ruleCount struct {
	Rule  string `json:"rule"`
	Count int    `json:"count"`
}

type previewResult struct {
	Scanned    int             `json:"scanned"` // firing events examined
	Since      int64           `json:"since"`   // created_at (ms) of the oldest examined, 0 = none
	Matched    int             `json:"matched"`
	Ranked     bool            `json:"ranked"` // priority given → wins/shadowed below are meaningful
	Wins       int             `json:"wins"`
	Unrouted   int             `json:"unrouted"`   // wins no other rule would route
	TakenFrom  []ruleCount     `json:"taken_from"` // wins another rule would route otherwise
	Shadowed   int             `json:"shadowed"`
	ShadowedBy []ruleCount     `json:"shadowed_by"`
	Samples    []previewSample `json:"samples"`
}

// rulesPreview dry-runs a selector against recent events (POST
// /api/v1/rules/preview): how many it matches and — when a priority is
// given — how many the rule would actually win under Pick order versus lose
// to a higher-precedence rule. Read-only. Resolve events are skipped (they
// mirror their firing twin). The stored event is the ingested form, so tags
// a pre-route processor adds later are not visible here.
func (h *Handler) rulesPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method", "POST only")
		return
	}
	var req struct {
		Match    rule.Match `json:"match"`
		RuleID   int64      `json:"rule_id"`  // rule being edited: excluded from the competitors
		Priority *int       `json:"priority"` // nil = selector only (silences)
		Limit    int        `json:"limit"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if err := req.Match.Validate(); err != nil {
		writeMatchErr(w, err)
		return
	}
	limit := req.Limit
	if limit <= 0 {
		limit = previewDefaultLimit
	}
	limit = min(limit, previewMaxLimit)
	evs, err := h.db.ListEvents(r.Context(), store.EventFilter{Limit: limit})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}

	res := previewResult{Ranked: req.Priority != nil,
		TakenFrom: []ruleCount{}, ShadowedBy: []ruleCount{}, Samples: []previewSample{}}
	var others, all []rule.Rule
	cand := rule.Rule{ID: req.RuleID, Name: "(preview)", Match: req.Match, Enabled: true}
	if res.Ranked {
		rs, err := h.db.ListRules(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "db", err.Error())
			return
		}
		for _, x := range rs {
			if x.ID != req.RuleID {
				others = append(others, x)
			}
		}
		cand.Priority = *req.Priority
		if cand.ID == 0 {
			cand.ID = math.MaxInt64 // a new rule gets the next id: priority ties go to existing rules
		}
		all = append(slices.Clone(others), cand)
	}

	taken, shadowed := map[string]int{}, map[string]int{}
	for i := range evs {
		ev := &evs[i]
		if ev.IsResolved() {
			continue
		}
		res.Scanned++
		res.Since = ev.CreatedAt.UnixMilli() // newest first: the last one is the oldest
		if !req.Match.Matches(ev) {
			continue
		}
		res.Matched++
		s := previewSample{ID: ev.ID, CreatedAt: ev.CreatedAt.UnixMilli(), Source: ev.Source,
			SourceRef: ev.SourceRef, Type: ev.Type, Severity: ev.Severity, Title: ev.Title, Tags: ev.Tags}
		if res.Ranked {
			cur := rule.Pick(others, ev)
			if cur != nil {
				s.Current = cur.Name
			}
			if win := rule.Pick(all, ev); win != nil && win.ID == cand.ID {
				s.Wins = true
				res.Wins++
				if cur == nil {
					res.Unrouted++
				} else {
					taken[cur.Name]++
				}
			} else if win != nil {
				res.Shadowed++
				shadowed[win.Name]++
			}
		}
		if len(res.Samples) < previewSamples {
			res.Samples = append(res.Samples, s)
		}
	}
	res.TakenFrom = sortedCounts(taken)
	res.ShadowedBy = sortedCounts(shadowed)
	writeJSON(w, http.StatusOK, res)
}

// sortedCounts orders per-rule tallies by count desc, then name.
func sortedCounts(m map[string]int) []ruleCount {
	out := make([]ruleCount, 0, len(m))
	for k, v := range m {
		out = append(out, ruleCount{Rule: k, Count: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Rule < out[j].Rule
	})
	return out
}
