// Package importers converts external notification/alerting configuration
// into MiBeeBell drafts (#129): Apprise/Shoutrrr URL lists, rule packs,
// Prometheus Alertmanager route trees, Grafana OnCall and Opsgenie exports.
// Every importer returns a readable report with an explicit unsupported
// list instead of silently dropping fields.
package importers

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channelurl"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rulepack"
	"gopkg.in/yaml.v3"
)

// ChannelDraft is one parsed channel ready for creation/export.
type ChannelDraft struct {
	Name   string            `json:"name"`
	Type   string            `json:"type"`
	Config map[string]string `json:"config"`
}

// Report is the readable import output (drafts + unsupported list).
type Report struct {
	Format      string         `json:"format"`
	Channels    []ChannelDraft `json:"channels"`
	Rules       []rule.Rule    `json:"rules"`
	Unsupported []string       `json:"unsupported"`
	Warnings    []string       `json:"warnings"`
}

// Detect guesses the input format from its shape.
func Detect(content []byte) string {
	s := strings.TrimSpace(string(content))
	if strings.HasPrefix(s, "[") || strings.HasPrefix(s, "{") {
		var v any
		if json.Unmarshal(content, &v) == nil {
			_, ok := v.(map[string]any)
			if ok {
				lower := strings.ToLower(string(content))
				switch {
				case strings.Contains(lower, "escalationpolicies") || strings.Contains(lower, "escalation_policies"):
					return "opsgenie"
				case strings.Contains(lower, "escalation_chains") || strings.Contains(lower, "escalationchains") || strings.Contains(lower, "on_call"):
					return "oncall"
				}
			}
		}
		if strings.Contains(s, "\"rules\"") || strings.Contains(s, "rules:") {
			return "rules"
		}
		if strings.Contains(s, "\"urls\"") || strings.Contains(s, "\"items\"") {
			return "channels"
		}
	}
	if strings.Contains(s, "route:") || strings.Contains(s, "receivers:") || strings.Contains(s, "inhibit_rules:") {
		return "alertmanager"
	}
	// look like URL lines?
	first := s
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = first[:i]
	}
	if strings.Contains(first, "://") {
		return "channels"
	}
	return "unknown"
}

// Parse dispatches to the importer for format (auto/"" detects).
func Parse(content []byte, format string) (Report, error) {
	if format == "" || format == "auto" {
		format = Detect(content)
	}
	switch format {
	case "channels", "apprise", "shoutrrr", "urls":
		return ParseChannelURLs(content)
	case "rules":
		return ParseRules(content)
	case "alertmanager":
		return ParseAlertmanager(content)
	case "oncall", "grafana-oncall", "grafana_oncall":
		return ParseOnCall(content)
	case "opsgenie":
		return ParseOpsgenie(content)
	default:
		return Report{}, fmt.Errorf("unsupported import format %q (want auto|channels|rules|alertmanager|oncall|opsgenie)", format)
	}
}

// ParseChannelURLs parses raw URL lines or a JSON {urls:[...]} / {items:[{url,name}]}.
func ParseChannelURLs(content []byte) (Report, error) {
	rep := Report{Format: "channels", Channels: []ChannelDraft{}, Rules: []rule.Rule{}, Unsupported: []string{}, Warnings: []string{}}
	type item struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	var items []item
	trim := strings.TrimSpace(string(content))
	switch {
	case strings.HasPrefix(trim, "{"):
		var body struct {
			URLs  []string `json:"urls"`
			Items []item   `json:"items"`
		}
		if err := json.Unmarshal(content, &body); err != nil {
			return rep, fmt.Errorf("bad channels json: %w", err)
		}
		for _, u := range body.URLs {
			items = append(items, item{URL: u})
		}
		items = append(items, body.Items...)
	case strings.HasPrefix(trim, "["):
		var raw []any
		if err := json.Unmarshal(content, &raw); err != nil {
			return rep, fmt.Errorf("bad channels json: %w", err)
		}
		for _, r := range raw {
			switch v := r.(type) {
			case string:
				items = append(items, item{URL: v})
			case map[string]any:
				u, _ := v["url"].(string)
				n, _ := v["name"].(string)
				items = append(items, item{URL: u, Name: n})
			}
		}
	default:
		for _, line := range strings.Split(trim, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			items = append(items, item{URL: line})
		}
	}
	if len(items) == 0 {
		rep.Unsupported = append(rep.Unsupported, "no channel URLs found in input")
		return rep, nil
	}
	counts := map[string]int{}
	for _, it := range items {
		d, err := channelurl.Parse(it.URL)
		if err != nil {
			rep.Unsupported = append(rep.Unsupported, it.URL+": "+err.Error())
			continue
		}
		counts[d.Type]++
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = fmt.Sprintf("%s-import-%d", d.Type, counts[d.Type])
		}
		rep.Channels = append(rep.Channels, ChannelDraft{Name: name, Type: d.Type, Config: d.Config})
	}
	return rep, nil
}

// ParseRules parses a rule bundle ({rules:[...]}) or bare array (JSON/YAML)
// using the shared portable rulepack wire format.
func ParseRules(content []byte) (Report, error) {
	rep := Report{Format: "rules", Channels: []ChannelDraft{}, Rules: []rule.Rule{}, Unsupported: []string{}, Warnings: []string{}}
	rules, err := rulepack.Parse(content)
	if err != nil {
		return rep, err
	}
	if len(rules) == 0 {
		rep.Unsupported = append(rep.Unsupported, "no rules found in input")
		return rep, nil
	}
	rep.Rules = rules
	return rep, nil
}

// ── Alertmanager ───────────────────────────────────────────────────────

type amRoute struct {
	Receiver string            `yaml:"receiver"`
	GroupBy  []string          `yaml:"group_by"`
	Continue bool              `yaml:"continue"`
	Match    map[string]string `yaml:"match"`
	MatchRE  map[string]string `yaml:"match_re"`
	Routes   []amRoute         `yaml:"routes"`
}

type amConfig struct {
	Global struct {
		SMTP struct {
			Smarthost string `yaml:"smarthost"`
			From      string `yaml:"from"`
		} `yaml:"smtp"`
	} `yaml:"global"`
	Route     *amRoute `yaml:"route"`
	Receivers []struct {
		Name string `yaml:"name"`
	} `yaml:"receivers"`
	InhibitRules []struct {
		SourceMatch map[string]string `yaml:"source_match"`
		TargetMatch map[string]string `yaml:"target_match"`
		Equal       []string          `yaml:"equal"`
	} `yaml:"inhibit_rules"`
}

// ParseAlertmanager converts an Alertmanager config (route tree + receivers)
// into rule drafts and placeholder channel drafts (receiver names).
func ParseAlertmanager(content []byte) (Report, error) {
	rep := Report{Format: "alertmanager", Channels: []ChannelDraft{}, Rules: []rule.Rule{}, Unsupported: []string{}, Warnings: []string{}}
	var cfg amConfig
	if err := yaml.Unmarshal(content, &cfg); err != nil {
		return rep, fmt.Errorf("bad alertmanager yaml: %w", err)
	}
	if cfg.Route == nil {
		rep.Unsupported = append(rep.Unsupported, "no route tree found")
		return rep, nil
	}
	seenRecv := map[string]bool{}
	for _, r := range cfg.Receivers {
		if r.Name == "" || seenRecv[r.Name] {
			continue
		}
		seenRecv[r.Name] = true
		rep.Channels = append(rep.Channels, ChannelDraft{
			Name: r.Name, Type: "webhook", Config: map[string]string{"url": ""},
		})
		rep.Warnings = append(rep.Warnings, "receiver "+r.Name+" → placeholder webhook channel: fill in the destination URL")
	}
	n := 0
	var walk func(rt *amRoute, parentReceiver string)
	walk = func(rt *amRoute, parentReceiver string) {
		recv := rt.Receiver
		if recv == "" {
			recv = parentReceiver
		}
		if len(rt.Match) > 0 || len(rt.MatchRE) > 0 {
			n++
			rl := rule.Rule{
				Name:     fmt.Sprintf("am-%s-%d", sanitize(recv), n),
				Match:    amMatch(rt.Match, rt.MatchRE, &rep),
				Channels: []string{recv}, CooldownSeconds: 300, DedupSeconds: 60, PersistFilter: 1,
				NotifyResolved: true, Enabled: true, Priority: 100 + n,
			}
			if rl.Priority > 200 {
				rl.Priority = 200
			}
			rep.Rules = append(rep.Rules, rl)
		}
		if rt.Continue {
			rep.Unsupported = append(rep.Unsupported, "route continue=true is approximated by priority ordering")
		}
		if len(rt.GroupBy) > 0 {
			rep.Unsupported = append(rep.Unsupported, "route group_by "+strings.Join(rt.GroupBy, ",")+" (Bell dedups by dedup_key)")
		}
		for i := range rt.Routes {
			walk(&rt.Routes[i], recv)
		}
	}
	walk(cfg.Route, "")
	if cfg.Route.Receiver != "" && !seenRecv[cfg.Route.Receiver] {
		rep.Warnings = append(rep.Warnings, "route receiver "+cfg.Route.Receiver+" is not declared under receivers")
	}
	for _, ir := range cfg.InhibitRules {
		rep.Unsupported = append(rep.Unsupported, fmt.Sprintf("inhibit_rules source=%v target=%v equal=%v (create an explicit inhibition via /api/v1/inhibitions)", ir.SourceMatch, ir.TargetMatch, ir.Equal))
	}
	if cfg.Global.SMTP.Smarthost != "" {
		rep.Warnings = append(rep.Warnings, "global.smtp "+cfg.Global.SMTP.Smarthost+" not imported automatically (create an smtp channel)")
	}
	if len(rep.Rules) == 0 {
		rep.Warnings = append(rep.Warnings, "no route with match/match_re produced a rule; add match matchers to route branches")
	}
	return rep, nil
}

func amMatch(match, matchRE map[string]string, rep *Report) rule.Match {
	m := rule.Match{}
	for k, v := range match {
		switch strings.ToLower(k) {
		case "source", "job":
			m.Source = v
		case "severity":
			m.SeverityGte = severityGte(v)
		case "alertname", "type":
			m.Type = v
		default:
			if m.Tags == nil {
				m.Tags = map[string]string{}
			}
			m.Tags[k] = v
		}
	}
	for k, v := range matchRE {
		// common exact anchor like ^(a|b)$ or ^foo$ → exact tag/source; else expr.
		repo := strings.TrimPrefix(strings.TrimSuffix(v, "$"), "^")
		if !strings.ContainsAny(repo, ".*+?[](){}|\\") {
			switch strings.ToLower(k) {
			case "source", "job":
				if m.Source == "" {
					m.Source = repo
				}
			case "alertname", "type":
				if m.Type == "" {
					m.Type = repo
				}
			default:
				if m.Tags == nil {
					m.Tags = map[string]string{}
				}
				m.Tags[k] = repo
			}
			continue
		}
		rep.Unsupported = append(rep.Unsupported, "match_re "+k+"="+v+" (complex regex; rewrite as match.expr)")
	}
	return m
}

func severityGte(v string) string {
	switch strings.ToLower(v) {
	case "critical":
		return "error"
	case "warning", "warn", "info":
		return ""
	}
	return v
}

func sanitize(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "default"
	}
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, s)
}

// ── Grafana OnCall / Opsgenie JSON ─────────────────────────────────────

// ParseOnCall converts a Grafana OnCall export into channels and rules.
func ParseOnCall(content []byte) (Report, error) {
	rep := Report{Format: "oncall", Channels: []ChannelDraft{}, Rules: []rule.Rule{}, Unsupported: []string{}, Warnings: []string{}}
	var root map[string]any
	if err := json.Unmarshal(content, &root); err != nil {
		return rep, fmt.Errorf("bad Grafana OnCall json: %w", err)
	}
	// integrations → placeholder channels
	if arr, ok := root["integrations"].([]any); ok {
		for i, it := range arr {
			m, _ := it.(map[string]any)
			name := str(m["name"])
			if name == "" {
				name = fmt.Sprintf("oncall-integration-%d", i+1)
			}
			typ, cfg := mapIntegration(m)
			rep.Channels = append(rep.Channels, ChannelDraft{Name: name, Type: typ, Config: cfg})
			if typ == "webhook" && cfg["url"] == "" {
				rep.Warnings = append(rep.Warnings, "integration "+name+" → placeholder webhook channel: fill in the destination URL")
			}
		}
	}
	// escalation chains / policies → rules with escalation delay
	var chains []any
	if v, ok := root["escalation_chains"].([]any); ok {
		chains = v
	} else if v, ok := root["escalation_policies"].([]any); ok {
		chains = v
	} else if v, ok := root["escalationPolicies"].([]any); ok {
		chains = v
	}
	for i, ch := range chains {
		m, _ := ch.(map[string]any)
		name := str(m["name"])
		if name == "" {
			name = fmt.Sprintf("oncall-escalation-%d", i+1)
		}
		delay, targets := escalationSteps(m, &rep)
		rl := rule.Rule{
			Name: name, Match: rule.Match{},
			Channels: targets, EscalateAfterSeconds: delay, EscalateTo: targets,
			CooldownSeconds: 300, DedupSeconds: 60, PersistFilter: 1, NotifyResolved: true, Enabled: true, Priority: 100,
		}
		rep.Rules = append(rep.Rules, rl)
	}
	if arr, ok := root["routes"].([]any); ok {
		for i, rt := range arr {
			m, _ := rt.(map[string]any)
			name := str(m["name"])
			if name == "" {
				name = fmt.Sprintf("oncall-route-%d", i+1)
			}
			matches, _ := m["match"].(map[string]any)
			mm := map[string]string{}
			for k, v := range matches {
				mm[k] = str(v)
			}
			ch, _ := m["channel"].(string)
			if ch == "" {
				ch = str(m["integration"])
			}
			if ch == "" {
				rep.Unsupported = append(rep.Unsupported, "route "+name+": missing channel/integration target")
				continue
			}
			rl := rule.Rule{
				Name: name, Match: amMatch(mm, nil, &rep), Channels: []string{ch},
				CooldownSeconds: 300, DedupSeconds: 60, PersistFilter: 1, NotifyResolved: true, Enabled: true, Priority: 100 + i,
			}
			rep.Rules = append(rep.Rules, rl)
		}
	}
	for k := range root {
		switch k {
		case "integrations", "escalation_chains", "escalation_policies", "escalationPolicies", "routes":
		default:
			rep.Unsupported = append(rep.Unsupported, "oncall top-level field "+k+" not imported")
		}
	}
	return rep, nil
}

// ParseOpsgenie converts an Opsgenie export into channels and rules.
func ParseOpsgenie(content []byte) (Report, error) {
	rep := Report{Format: "opsgenie", Channels: []ChannelDraft{}, Rules: []rule.Rule{}, Unsupported: []string{}, Warnings: []string{}}
	var root map[string]any
	if err := json.Unmarshal(content, &root); err != nil {
		return rep, fmt.Errorf("bad Opsgenie json: %w", err)
	}
	// integrations (array or map) → placeholder channels
	switch arr := root["integrations"].(type) {
	case []any:
		for i, it := range arr {
			m, _ := it.(map[string]any)
			name := str(m["name"])
			if name == "" {
				name = fmt.Sprintf("opsgenie-integration-%d", i+1)
			}
			typ, cfg := mapIntegration(m)
			rep.Channels = append(rep.Channels, ChannelDraft{Name: name, Type: typ, Config: cfg})
			if typ == "webhook" && cfg["url"] == "" {
				rep.Warnings = append(rep.Warnings, "integration "+name+" → placeholder webhook channel: fill in the destination URL")
			}
		}
	case map[string]any:
		keys := make([]string, 0, len(arr))
		for k := range arr {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			rep.Channels = append(rep.Channels, ChannelDraft{Name: k, Type: "webhook", Config: map[string]string{"url": ""}})
		}
	}
	var policies []any
	if v, ok := root["escalationPolicies"].([]any); ok {
		policies = v
	} else if v, ok := root["escalation_policies"].([]any); ok {
		policies = v
	} else if v, ok := root["policies"].([]any); ok {
		policies = v
	}
	for i, p := range policies {
		m, _ := p.(map[string]any)
		name := str(m["name"])
		if name == "" {
			name = fmt.Sprintf("opsgenie-policy-%d", i+1)
		}
		delay, targets := escalationSteps(m, &rep)
		rep.Rules = append(rep.Rules, rule.Rule{
			Name: name, Match: rule.Match{}, Channels: targets,
			EscalateAfterSeconds: delay, EscalateTo: targets,
			CooldownSeconds: 300, DedupSeconds: 60, PersistFilter: 1, NotifyResolved: true, Enabled: true, Priority: 100,
		})
	}
	// alert tags/filters if present
	if arr, ok := root["alertFilters"].([]any); ok {
		for i, f := range arr {
			m, _ := f.(map[string]any)
			name := str(m["name"])
			if name == "" {
				name = fmt.Sprintf("opsgenie-filter-%d", i+1)
			}
			cond, _ := m["conditions"].(map[string]any)
			mm := map[string]string{}
			for k, v := range cond {
				mm[k] = str(v)
			}
			rep.Rules = append(rep.Rules, rule.Rule{
				Name: name, Match: amMatch(mm, nil, &rep), Channels: []string{"opsgenie-default"},
				CooldownSeconds: 300, DedupSeconds: 60, PersistFilter: 1, NotifyResolved: true, Enabled: true, Priority: 100 + i,
			})
		}
	}
	for k := range root {
		switch k {
		case "integrations", "escalationPolicies", "escalation_policies", "policies", "alertFilters", "teams":
			if k == "teams" {
				rep.Unsupported = append(rep.Unsupported, "teams/schedules not imported (Bell is single-admin; map teams to sources or subscriptions)")
			}
		default:
			rep.Unsupported = append(rep.Unsupported, "opsgenie top-level field "+k+" not imported")
		}
	}
	return rep, nil
}

func mapIntegration(m map[string]any) (string, map[string]string) {
	typ := strings.ToLower(str(m["type"]))
	cfg := map[string]string{}
	urlStr := str(m["url"])
	if urlStr == "" {
		urlStr = str(m["webhook_url"])
	}
	switch {
	case strings.Contains(typ, "slack") || strings.Contains(typ, "discord"):
		if urlStr != "" {
			if d, err := channelurl.Parse(urlStr); err == nil {
				return d.Type, d.Config
			}
			if strings.Contains(typ, "slack") {
				return "slack_webhook", map[string]string{"url": urlStr}
			}
			return "discord_webhook", map[string]string{"url": urlStr}
		}
		if strings.Contains(typ, "slack") {
			return "slack_webhook", map[string]string{"url": ""}
		}
		return "discord_webhook", map[string]string{"url": ""}
	case strings.Contains(typ, "telegram"):
		cfg["token"] = str(m["bot_token"])
		if cfg["token"] == "" {
			cfg["token"] = "replace-me"
		}
		return "telegram", cfg
	case strings.Contains(typ, "feishu") || strings.Contains(typ, "lark"):
		return "feishu_robot", map[string]string{"webhook": urlStr}
	case strings.Contains(typ, "wecom") || strings.Contains(typ, "wechat"):
		return "wecom_robot", map[string]string{"key": urlStr}
	case strings.Contains(typ, "dingtalk"):
		return "dingtalk_robot", map[string]string{"token": urlStr}
	case strings.Contains(typ, "email") || strings.Contains(typ, "smtp"):
		if urlStr != "" {
			if d, err := channelurl.Parse(urlStr); err == nil {
				return d.Type, d.Config
			}
		}
		return "smtp", map[string]string{}
	default:
		if urlStr != "" {
			return "webhook", map[string]string{"url": urlStr}
		}
		return "webhook", map[string]string{"url": ""}
	}
}

func escalationSteps(m map[string]any, rep *Report) (int, []string) {
	var delay int
	var targets []string
	stepsAny, _ := m["steps"].([]any)
	if stepsAny == nil {
		stepsAny, _ = m["rules"].([]any)
	}
	for _, st := range stepsAny {
		sm, _ := st.(map[string]any)
		d := intOf(sm["after"]) * 60
		if d == 0 {
			d = intOf(sm["delay"]) * 60
		}
		if d == 0 {
			d = intOf(sm["delayMinutes"]) * 60
		}
		if d == 0 {
			d = intOf(sm["delay_minutes"]) * 60
		}
		if d > 0 && delay == 0 {
			delay = d
		}
		if to := str(sm["notify"]); to != "" {
			targets = append(targets, to)
		}
		if to := str(sm["channel"]); to != "" {
			targets = append(targets, to)
		}
		if arr, ok := sm["notify_to_users_queue"].([]any); ok {
			for _, x := range arr {
				if s := str(x); s != "" {
					targets = append(targets, s)
				}
			}
		}
	}
	if len(targets) == 0 {
		rep.Warnings = append(rep.Warnings, "escalation has no explicit channel targets; assign channels before saving")
	}
	return delay, dedupStrings(targets)
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return ""
}

func intOf(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}
