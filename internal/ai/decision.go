// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Copyright (c) 2026 Mi-Bee Studio. All rights reserved.
//
// This file is part of MiBeeBell, distributed under the GNU Affero General
// Public License v3.0 or later. See the LICENSE file for the full text.

package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// DecisionConfig is the local System One decision-model mount (ADR-028 axis
// three, tier 1). It talks to a laya-serve-style HTTP endpoint
// (POST /predict with typed questions) running on the LAN or the same host —
// never inside the Bell process (CGO-free iron rule: no in-process ONNX).
type DecisionConfig struct {
	Name     string // registry identity suffix, default "laya"
	BaseURL  string // e.g. http://127.0.0.1:8000
	Model    string // optional checkpoint pin, e.g. "multilingual"
	Timeout  time.Duration
	Question DecisionQuestion
	// MinConfidence is the calibrated-confidence bar for the downgrade hint.
	MinConfidence float64
}

// DecisionQuestion is the ONE typed question Bell asks per event. A choice
// question with caller-defined criteria keeps the contract generic over any
// System One decision server (Laya today, Jev-style services via a shim).
type DecisionQuestion struct {
	Instructions     string
	Criteria         map[string]string // choice → criteria description
	DowngradeChoices []string          // hits (>= MinConfidence) may hint a severity DOWNGRADE
}

// Default decision question: alert triage. Deliberately conservative — the
// model can only suggest "this looks like a false alarm"; it never invents
// new severity tiers and never escalates (enrich gate enforces that anyway).
var defaultDecisionQuestion = DecisionQuestion{
	Instructions: "这条告警更接近哪种情况？（网络摄像头场景：光影变化/树影摆动常为误报；真实离线/断流为需关注）",
	Criteria: map[string]string{
		// 2026-10-28 中文评估（docs/decision-model.md §质量评估）定稿措辞：
		// LFA 限定"无真实人员"、NA 显式收编人形/入侵——高置信危险错判 1→0。
		"likely_false_alarm": "仅光影变化、树影、雨雪、画面噪点等环境干扰，画面中无真实人员",
		"normal_fluctuation": "短暂抖动，历史上自动恢复，无需打扰",
		"needs_attention":    "真实故障、持续离线、断流、断网；画面中出现真实人员活动或疑似入侵",
	},
	DowngradeChoices: []string{"likely_false_alarm", "normal_fluctuation"},
}

// DecisionAnalyzer is the tier 1 (local) System One analyzer.
type DecisionAnalyzer struct {
	cfg    DecisionConfig
	client *http.Client
}

// NewDecisionAnalyzer builds the analyzer, filling defaults (name, timeout,
// question, confidence bar) for zero values.
func NewDecisionAnalyzer(cfg DecisionConfig) *DecisionAnalyzer {
	if cfg.Name == "" {
		cfg.Name = "laya"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.Question.Instructions == "" && len(cfg.Question.Criteria) == 0 {
		cfg.Question = defaultDecisionQuestion
	}
	if cfg.MinConfidence <= 0 {
		cfg.MinConfidence = 0.7
	}
	return &DecisionAnalyzer{cfg: cfg, client: &http.Client{Timeout: cfg.Timeout}}
}

// Name is the registry identity: decision/<name>.
func (d *DecisionAnalyzer) Name() string { return "decision/" + d.cfg.Name }

// Tier is always 1 (local decision model).
func (d *DecisionAnalyzer) Tier() int { return 1 }

// predictRequest is the laya-serve /predict body: a state plus typed
// questions. Model pins the checkpoint when set (Chinese alerts want
// "multilingual"; empty lets the laya Router detect the script itself).
type predictRequest struct {
	State     map[string]any            `json:"state"`
	Questions map[string]map[string]any `json:"questions"`
	Model     string                    `json:"model,omitempty"`
}

// predictResponse is the subset of the laya-serve answer Bell consumes:
// answers.<question>.{choice, confidence, abstention} plus routing.model.
type predictResponse struct {
	Answers map[string]struct {
		Choice     string  `json:"choice"`
		Confidence float64 `json:"confidence"`
		Abstention bool    `json:"abstention"`
	} `json:"answers"`
	Routing struct {
		Model string `json:"model"`
	} `json:"routing"`
}

// Analyze asks the decision model one typed question about the event and maps
// the calibrated answer onto the Enrichment contract. Decision models never
// generate text, so Summary stays empty (that is L2's job); the value is the
// typed tag + a possible downgrade hint, both append-only and gate-guarded.
func (d *DecisionAnalyzer) Analyze(ctx context.Context, ev *bellapi.Event) (bellapi.Enrichment, error) {
	state := map[string]any{
		"source": ev.Source, "type": ev.Type, "severity": ev.Severity,
		"title": ev.Title, "body": ev.Body, "source_ref": ev.SourceRef,
		"dedup_count": ev.DedupCount,
	}
	if len(ev.Tags) > 0 {
		state["tags"] = ev.Tags
	}
	q := map[string]any{
		"type":         "choice",
		"instructions": d.cfg.Question.Instructions,
	}
	criteria := d.cfg.Question.Criteria
	if criteria == nil {
		criteria = defaultDecisionQuestion.Criteria
	}
	q["criteria"] = criteria

	body, err := json.Marshal(predictRequest{
		State:     state,
		Questions: map[string]map[string]any{"triage": q},
		Model:     d.cfg.Model,
	})
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: marshal request: %w", d.Name(), err)
	}

	url := strings.TrimRight(d.cfg.BaseURL, "/") + "/predict"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: build request: %w", d.Name(), err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: call %s: %w", d.Name(), url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return bellapi.Enrichment{}, fmt.Errorf("%s: status %d from %s", d.Name(), resp.StatusCode, url)
	}
	var out predictResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return bellapi.Enrichment{}, fmt.Errorf("%s: decode response: %w", d.Name(), err)
	}
	ans, ok := out.Answers["triage"]
	if !ok || ans.Choice == "" {
		return bellapi.Enrichment{}, fmt.Errorf("%s: no triage answer", d.Name())
	}

	enr := bellapi.Enrichment{
		Tags: map[string]string{
			"ai_decision": ans.Choice,
		},
		ClusterHint: ans.Choice,
	}
	if ans.Confidence > 0 {
		enr.Tags["ai_decision_confidence"] = fmt.Sprintf("%.2f", ans.Confidence)
	}
	if out.Routing.Model != "" {
		enr.Tags["ai_decision_model"] = out.Routing.Model
	}
	// Abstention means the model itself declined to answer at the calibrated
	// bar: annotate but never hint a downgrade on a refused question.
	if ans.Abstention {
		enr.Tags["ai_decision"] = "abstained"
		enr.ClusterHint = ""
		return enr, nil
	}
	for _, c := range d.cfg.Question.DowngradeChoices {
		if c == ans.Choice && ans.Confidence >= d.cfg.MinConfidence {
			enr.SeverityHint = "info" // downgrade-only; the enrich gate enforces direction
			break
		}
	}
	return enr, nil
}

// Timeout declares this analyzer's call ceiling (settings timeout_seconds)
// so the enrich gate does not clip it at the 2s iron-rule default — remote
// laya instances on weak hosts average ~2s and need headroom.
func (d *DecisionAnalyzer) Timeout() time.Duration { return d.cfg.Timeout }
