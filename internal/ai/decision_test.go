package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

type decisionFixture struct {
	handler http.HandlerFunc
}

func (f decisionFixture) server(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(f.handler)
	t.Cleanup(s.Close)
	return s
}

func testEvent() *bellapi.Event {
	return &bellapi.Event{
		Source: "mibee-steward", Type: "device_lost", Severity: "error",
		Title: "Device Lost: cam-01", Body: "motion trigger, 3 frames",
		SourceRef: "aa:bb:cc", DedupCount: 2,
		Tags: map[string]string{"device_name": "cam-01"},
	}
}

func answerJSON(choice string, confidence float64, abstention bool) string {
	b, _ := json.Marshal(map[string]any{
		"answers": map[string]any{
			"triage": map[string]any{"choice": choice, "confidence": confidence, "abstention": abstention},
		},
		"routing": map[string]any{"model": "multilingual"},
	})
	return string(b)
}

func TestDecisionAnalyzer_RequestShape(t *testing.T) {
	var gotBody map[string]any
	s := decisionFixture{handler: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/predict" {
			t.Errorf("path = %s, want /predict", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(answerJSON("needs_attention", 0.91, false)))
	}}.server(t)

	a := NewDecisionAnalyzer(DecisionConfig{
		BaseURL: s.URL, Model: "multilingual",
		Question: DecisionQuestion{
			Instructions:     "triage?",
			Criteria:         map[string]string{"a": "x", "b": "y"},
			DowngradeChoices: []string{"a"},
		},
	})
	if _, err := a.Analyze(context.Background(), testEvent()); err != nil {
		t.Fatalf("analyze: %v", err)
	}

	// state carries the event fields the model needs for triage
	state, _ := gotBody["state"].(map[string]any)
	for _, k := range []string{"source", "type", "severity", "title", "body", "source_ref", "dedup_count", "tags"} {
		if _, ok := state[k]; !ok {
			t.Errorf("state missing %q", k)
		}
	}
	if gotBody["model"] != "multilingual" {
		t.Errorf("model pin not forwarded: %v", gotBody["model"])
	}
	// one typed choice question named triage
	qs, _ := gotBody["questions"].(map[string]any)
	q, ok := qs["triage"].(map[string]any)
	if !ok {
		t.Fatalf("questions.triage missing: %v", qs)
	}
	if q["type"] != "choice" || q["instructions"] != "triage?" {
		t.Errorf("question shape wrong: %v", q)
	}
	if crit, _ := q["criteria"].(map[string]any); len(crit) != 2 {
		t.Errorf("criteria not forwarded: %v", q["criteria"])
	}
}

func TestDecisionAnalyzer_DowngradeOnlyOnConfiguredHit(t *testing.T) {
	cases := []struct {
		name       string
		choice     string
		confidence float64
		wantHint   bool
	}{
		{"hit-above-bar", "likely_false_alarm", 0.9, true},
		{"hit-below-bar", "likely_false_alarm", 0.5, false},
		{"non-downgrade-choice", "needs_attention", 0.95, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(answerJSON(tc.choice, tc.confidence, false)))
			}}.server(t)
			a := NewDecisionAnalyzer(DecisionConfig{
				BaseURL: s.URL,
				Question: DecisionQuestion{
					Criteria:         map[string]string{"likely_false_alarm": "x", "needs_attention": "y"},
					DowngradeChoices: []string{"likely_false_alarm"},
				},
			})
			enr, err := a.Analyze(context.Background(), testEvent())
			if err != nil {
				t.Fatalf("analyze: %v", err)
			}
			if tc.wantHint && enr.SeverityHint != "info" {
				t.Errorf("SeverityHint = %q, want info", enr.SeverityHint)
			}
			if !tc.wantHint && enr.SeverityHint != "" {
				t.Errorf("SeverityHint = %q, want empty", enr.SeverityHint)
			}
			if enr.Tags["ai_decision"] != tc.choice {
				t.Errorf("ai_decision tag = %q", enr.Tags["ai_decision"])
			}
			if enr.ClusterHint != tc.choice {
				t.Errorf("ClusterHint = %q", enr.ClusterHint)
			}
		})
	}
}

func TestDecisionAnalyzer_AbstentionAnnotatesWithoutHint(t *testing.T) {
	s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(answerJSON("likely_false_alarm", 0.4, true)))
	}}.server(t)
	a := NewDecisionAnalyzer(DecisionConfig{
		BaseURL: s.URL,
		Question: DecisionQuestion{
			Criteria:         map[string]string{"likely_false_alarm": "x"},
			DowngradeChoices: []string{"likely_false_alarm"},
		},
	})
	enr, err := a.Analyze(context.Background(), testEvent())
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if enr.Tags["ai_decision"] != "abstained" {
		t.Errorf("ai_decision = %q, want abstained", enr.Tags["ai_decision"])
	}
	if enr.SeverityHint != "" || enr.ClusterHint != "" {
		t.Errorf("abstention must not hint: %+v", enr)
	}
}

func TestDecisionAnalyzer_Failures(t *testing.T) {
	ev := testEvent()
	ctx := context.Background()

	t.Run("non-200", func(t *testing.T) {
		s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}}.server(t)
		if _, err := NewDecisionAnalyzer(DecisionConfig{BaseURL: s.URL}).Analyze(ctx, ev); err == nil {
			t.Fatal("want error on 500")
		}
	})
	t.Run("malformed-json", func(t *testing.T) {
		s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}}.server(t)
		if _, err := NewDecisionAnalyzer(DecisionConfig{BaseURL: s.URL}).Analyze(ctx, ev); err == nil {
			t.Fatal("want error on malformed body")
		}
	})
	t.Run("no-answer", func(t *testing.T) {
		s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"answers":{}}`))
		}}.server(t)
		if _, err := NewDecisionAnalyzer(DecisionConfig{BaseURL: s.URL}).Analyze(ctx, ev); err == nil {
			t.Fatal("want error on missing answer")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		s := decisionFixture{handler: func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(500 * time.Millisecond)
			_, _ = w.Write([]byte(answerJSON("needs_attention", 0.9, false)))
		}}.server(t)
		a := NewDecisionAnalyzer(DecisionConfig{BaseURL: s.URL, Timeout: 50 * time.Millisecond})
		if _, err := a.Analyze(ctx, ev); err == nil {
			t.Fatal("want timeout error")
		}
	})
}

func TestDecisionAnalyzer_Defaults(t *testing.T) {
	a := NewDecisionAnalyzer(DecisionConfig{BaseURL: "http://127.0.0.1:8000"})
	if a.Name() != "decision/laya" {
		t.Errorf("Name = %q", a.Name())
	}
	if a.Tier() != 1 {
		t.Errorf("Tier = %d, want 1", a.Tier())
	}
	if a.cfg.Timeout != DefaultTimeout {
		t.Errorf("Timeout = %v, want %v", a.cfg.Timeout, DefaultTimeout)
	}
	if len(a.cfg.Question.Criteria) == 0 || len(a.cfg.Question.DowngradeChoices) == 0 {
		t.Error("default question not filled")
	}
	if a.cfg.MinConfidence != 0.7 {
		t.Errorf("MinConfidence = %v", a.cfg.MinConfidence)
	}
}
