// Package grafana parses native Grafana alerting webhook JSON so Grafana
// attaches without configuring an Alertmanager contact (Grafana's sender
// cannot customize payload or headers — grafana/alerting#134). Covers the
// unified-alerting shape (receiver/status/alertUid/ruleTitle/evalMatches)
// and the legacy dashboard-alert shape (ruleName/ruleId/evalMatches/state).
// Formerly the standalone /api/ingest/grafana endpoint, now a parse library
// for the universal /hook entry (protocol key "grafana").
package grafana

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// MaxBodyBytes caps a Grafana webhook payload (evalMatches of a big panel
// can be chatty).
const MaxBodyBytes = 4 << 20

// Parse decodes a native Grafana webhook body into one normalized event
// (exported for the universal /hook entry).
func Parse(raw []byte, node string, now time.Time) (*bellapi.Event, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Title == "" && p.RuleTitle == "" && p.RuleName == "" && p.Message == "" {
		return nil, errEmpty
	}
	ev := BuildEvent(now, p)
	ev.Node = node
	return ev, nil
}

var errEmpty = errNoContent{}

type errNoContent struct{}

func (errNoContent) Error() string { return "payload carries no title/rule/message" }

type payload struct {
	// unified alerting
	Receiver    string            `json:"receiver"`
	Status      string            `json:"status"` // firing | resolved (unified)
	AlertUID    string            `json:"alertUid"`
	OrgName     string            `json:"orgName"`
	RuleTitle   string            `json:"ruleTitle"`
	RuleID      int64             `json:"ruleId"`
	RuleURL     string            `json:"ruleUrl"`
	RuleTags    map[string]string `json:"ruleTags"`
	ImageURL    string            `json:"imageUrl"`
	ValueString string            `json:"valueString"`
	// shared / legacy
	Title       string `json:"title"`
	Message     string `json:"message"`
	RuleName    string `json:"ruleName"`
	State       string `json:"state"` // legacy: alerting|ok|no_data|pending...
	EvalMatches []struct {
		Value  float64           `json:"value"`
		Metric string            `json:"metric"`
		Tags   map[string]string `json:"tags"`
	} `json:"evalMatches"`
}

// Severity maps Grafana status/state + rule tags onto a Bell severity.
// ruleTags.severity wins when present; firing/alerting defaults to error,
// no_data to warning, everything else to info.
func Severity(status, state string, ruleTags map[string]string) string {
	if s, ok := ruleTags["severity"]; ok {
		switch s {
		case bellapi.SeverityCritical, bellapi.SeverityError,
			bellapi.SeverityWarning, bellapi.SeverityInfo:
			return s
		}
	}
	switch {
	case status == "firing" || state == "alerting":
		return bellapi.SeverityError
	case state == "no_data" || state == "execution_error":
		return bellapi.SeverityWarning
	default:
		return bellapi.SeverityInfo
	}
}

// BuildEvent converts one Grafana webhook to a normalized Bell event
// (exported for tests). firing/resolved pair via alertUid (unified) or
// ruleName (legacy) in the dedup key.
func BuildEvent(now time.Time, p payload) *bellapi.Event {
	resolved := p.Status == "resolved" || p.State == "ok" ||
		p.State == "normal" || p.State == "paused"

	title := p.Title
	rule := p.RuleTitle
	if rule == "" {
		rule = p.RuleName
	}
	if title == "" {
		title = rule
	}
	if title == "" {
		title = "grafana alert"
	}

	body := p.Message
	if body == "" {
		body = rule
	}
	if p.RuleURL != "" {
		body += "\n" + p.RuleURL
	}
	for _, m := range p.EvalMatches {
		body += "\n" + m.Metric + " = " + trimFloat(m.Value)
	}
	if p.ValueString != "" && len(p.EvalMatches) == 0 {
		body += "\n" + p.ValueString
	}

	tags := map[string]string{}
	for k, v := range p.RuleTags {
		tags[k] = v
	}
	if p.OrgName != "" {
		tags["grafana_org"] = p.OrgName
	}
	for _, m := range p.EvalMatches {
		if len(m.Tags) > 0 {
			b, _ := json.Marshal(m.Tags)
			tags["grafana_match_"+m.Metric] = string(b)
		}
	}

	pairKey := p.AlertUID
	if pairKey == "" {
		if p.RuleID != 0 {
			pairKey = itoa(p.RuleID)
		} else {
			pairKey = rule
		}
	}

	sev := Severity(p.Status, p.State, p.RuleTags)
	if resolved {
		sev = bellapi.SeverityInfo
	}

	ev := &bellapi.Event{
		ID:          bellapi.NewEventID(),
		Source:      "grafana",
		SourceRef:   rule,
		Type:        "grafana." + rule,
		Severity:    sev,
		Title:       title,
		Body:        body,
		Tags:        tags,
		DedupKey:    "grafana/" + pairKey,
		Node:        "",
		FiredAt:     now,
		CreatedAt:   now,
		SnapshotURL: p.ImageURL,
	}
	if resolved {
		t := now
		ev.ResolvedAt = &t
	}
	if raw, err := json.Marshal(p); err == nil {
		ev.RawJSON = string(raw)
	}
	return ev
}

func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
