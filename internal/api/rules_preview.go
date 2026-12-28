package api

import (
	"context"
	"math"
	"net/http"
	"slices"
	"sort"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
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
		// Batch dry-run (#130): preview many candidate selects in one call.
		Rules []struct {
			Name     string     `json:"name"`
			Match    rule.Match `json:"match"`
			RuleID   int64      `json:"rule_id"`
			Priority *int       `json:"priority"`
		} `json:"rules"`
	}
	if !decodeBody(w, r, &req) {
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
	if len(req.Rules) > 0 {
		type batchResult struct {
			Name    string        `json:"name"`
			Match   rule.Match    `json:"match"`
			Preview previewResult `json:"preview"`
			Error   string        `json:"error,omitempty"`
		}
		out := make([]batchResult, 0, len(req.Rules))
		for _, item := range req.Rules {
			br := batchResult{Name: item.Name, Match: item.Match}
			if verr := item.Match.Validate(); verr != nil {
				br.Error = verr.Error()
				out = append(out, br)
				continue
			}
			res, perr := h.previewOne(r.Context(), evs, item.Match, item.RuleID, item.Priority)
			if perr != nil {
				br.Error = perr.Error()
			} else {
				br.Preview = res
			}
			out = append(out, br)
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": out})
		return
	}
	if err := req.Match.Validate(); err != nil {
		writeMatchErr(w, err)
		return
	}
	res, err := h.previewOne(r.Context(), evs, req.Match, req.RuleID, req.Priority)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// previewOne evaluates one candidate selector/rule against the event window.
func (h *Handler) previewOne(ctx context.Context, evs []bellapi.Event, match rule.Match, ruleID int64, priority *int) (previewResult, error) {
	res := previewResult{Ranked: priority != nil,
		TakenFrom: []ruleCount{}, ShadowedBy: []ruleCount{}, Samples: []previewSample{}}
	var others, all []rule.Rule
	cand := rule.Rule{ID: ruleID, Name: "(preview)", Match: match, Enabled: true}
	if res.Ranked {
		rs, err := h.db.ListRules(ctx)
		if err != nil {
			return res, err
		}
		for _, x := range rs {
			if x.ID != ruleID {
				others = append(others, x)
			}
		}
		cand.Priority = *priority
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
		if !match.Matches(ev) {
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
	return res, nil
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
