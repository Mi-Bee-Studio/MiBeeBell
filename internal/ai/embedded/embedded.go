// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Copyright (c) 2026 MiBee Studio. All rights reserved.
//
// This file is part of MiBeeBell, distributed under the GNU Affero General
// Public License v3.0 or later. See the LICENSE file for the full text.

// Package embedded hosts the in-process System One triage model (ADR-028
// axis three, tier 1 "embedded" mode): a distilled student of the Laya
// multilingual decision model. The teacher labeled an offline corpus
// (tools/train-triage, 2026-10-28) with Bell's default triage question and
// the student — hashed n-gram softmax regression, ~1.5 MB weights compiled
// into the binary — approximates that decision function with zero external
// processes, zero network and µs-class inference. It answers the DEFAULT
// question only; custom triage questions still need the remote decision
// analyzer. See docs/decision-model.md §内嵌模式.
package embedded

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

//go:embed triage_model.bin
var modelBin []byte

// Buckets is the feature-hash space. MUST equal tools/train-triage/train.py.
const Buckets = 1 << 17

// abstainThreshold mirrors laya's calibrated-refusal semantics: below this
// softmax mass the model annotates instead of judging (no downgrade hint).
const abstainThreshold = 0.55

// ModelName tags enrichment output (ai_decision_model).
const ModelName = "embedded/triage-v1"

var classes = [3]string{"likely_false_alarm", "normal_fluctuation", "needs_attention"}

var errBadModel = errors.New("embedded model asset malformed")

// Model is the loaded student classifier.
type Model struct {
	bias    [3]float32
	weights []float32 // class-major: [c*Buckets + bucket]
}

// Load parses the compiled-in weights.
func Load() (*Model, error) { return LoadFrom(modelBin) }

// LoadFrom parses a BTR1-format model (exported by train.py).
func LoadFrom(data []byte) (*Model, error) {
	if len(data) < 12 || string(data[:4]) != "BTR1" {
		return nil, errBadModel
	}
	buckets := binary.LittleEndian.Uint32(data[4:8])
	nclasses := binary.LittleEndian.Uint32(data[8:12])
	if buckets != Buckets || nclasses != 3 {
		return nil, fmt.Errorf("%w: buckets=%d classes=%d", errBadModel, buckets, nclasses)
	}
	need := 12 + 4*3 + 4*3*Buckets
	if len(data) != need {
		return nil, fmt.Errorf("%w: size %d != %d", errBadModel, len(data), need)
	}
	m := &Model{weights: make([]float32, 3*Buckets)}
	off := 12
	for c := range m.bias {
		m.bias[c] = math.Float32frombits(binary.LittleEndian.Uint32(data[off:]))
		off += 4
	}
	for i := range m.weights {
		m.weights[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[off:]))
		off += 4
	}
	return m, nil
}

// fnv1a matches Python's FNV-1a 32-bit over UTF-8 bytes.
func fnv1a(s string) uint32 {
	const (
		offset = 2166136261
		prime  = 16777619
	)
	h := uint32(offset)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime
	}
	return h
}

// featureBuckets extracts hashed n-gram buckets, deduplicated — training
// sums each unique bucket once (np.unique), so inference must too.
// Feature scheme MUST match train.py: word uni+bigrams (underscore join),
// char 3+4-grams over the space-stripped text (rune slices, Python str
// indexing semantics).
func featureBuckets(text string) []uint32 {
	words := strings.Fields(text)
	feats := make([]string, 0, len(words)*2+len(text))
	feats = append(feats, words...)
	for i := 0; i+1 < len(words); i++ {
		feats = append(feats, words[i]+"_"+words[i+1])
	}
	runes := []rune(strings.ReplaceAll(text, " ", ""))
	n := len(runes)
	for i := 0; i+3 <= n; i++ {
		feats = append(feats, string(runes[i:i+3]))
	}
	for i := 0; i+4 <= n; i++ {
		feats = append(feats, string(runes[i:i+4]))
	}
	seen := make(map[uint32]struct{}, len(feats))
	out := make([]uint32, 0, len(feats))
	for _, f := range feats {
		b := fnv1a(f) & (Buckets - 1)
		if _, dup := seen[b]; !dup {
			seen[b] = struct{}{}
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Answer mirrors the laya /predict answer shape the remote analyzer consumes.
type Answer struct {
	Choice     string
	Confidence float64
	Abstention bool
}

// Predict triages the rendered state text.
func (m *Model) Predict(text string) Answer {
	buckets := featureBuckets(text)
	logits := make([]float64, 3)
	for c := 0; c < 3; c++ {
		logits[c] = float64(m.bias[c])
		base := c * Buckets
		for _, b := range buckets {
			logits[c] += float64(m.weights[base+int(b)])
		}
	}
	// softmax (float64, max-shifted — same numerics as train.py)
	maxl := math.Inf(-1)
	for _, l := range logits {
		if l > maxl {
			maxl = l
		}
	}
	var sum float64
	probs := make([]float64, 3)
	for c, l := range logits {
		probs[c] = math.Exp(l - maxl)
		sum += probs[c]
	}
	best, bestP := 0, 0.0
	for c, p := range probs {
		p /= sum
		probs[c] = p
		if p > bestP {
			best, bestP = c, p
		}
	}
	return Answer{
		Choice:     classes[best],
		Confidence: bestP,
		Abstention: bestP < abstainThreshold,
	}
}

// RenderState is the exact input rendering the student was distilled on —
// MUST stay identical to tools/train-triage/label.py render().
func RenderState(ev *bellapi.Event) string {
	return ev.Source + " " + ev.Type + " " + ev.Severity + " " + ev.Title + " " + ev.Body
}

// Decision adapts the embedded model to the Analyzer contract. Semantics
// mirror ai.DecisionAnalyzer: tags ai_decision*/downgrade-only severity
// hint/abstention annotates but never downgrades.
type Decision struct {
	model         *Model
	minConfidence float64
	downgrade     map[string]bool
}

// NewDecision loads the compiled-in model. minConfidence <= 0 → 0.7 (same
// default as the remote analyzer).
func NewDecision(minConfidence float64) (*Decision, error) {
	m, err := Load()
	if err != nil {
		return nil, err
	}
	if minConfidence <= 0 {
		minConfidence = 0.7
	}
	return &Decision{
		model:         m,
		minConfidence: minConfidence,
		downgrade: map[string]bool{
			"likely_false_alarm": true,
			"normal_fluctuation": true,
		},
	}, nil
}

// Name is the registry identity.
func (d *Decision) Name() string { return "decision/embedded" }

// Tier is always 1 (local).
func (d *Decision) Tier() int { return 1 }

// Analyze triages the event with the embedded student.
func (d *Decision) Analyze(_ context.Context, ev *bellapi.Event) (bellapi.Enrichment, error) {
	ans := d.model.Predict(RenderState(ev))

	enr := bellapi.Enrichment{
		Tags: map[string]string{
			"ai_decision":            ans.Choice,
			"ai_decision_confidence": fmt.Sprintf("%.2f", ans.Confidence),
			"ai_decision_model":      ModelName,
		},
		ClusterHint: ans.Choice,
	}
	if ans.Abstention {
		enr.Tags["ai_decision"] = "abstained"
		enr.ClusterHint = ""
		return enr, nil
	}
	if d.downgrade[ans.Choice] && ans.Confidence >= d.minConfidence {
		enr.SeverityHint = "info" // downgrade-only; the enrich gate enforces direction
	}
	return enr, nil
}
