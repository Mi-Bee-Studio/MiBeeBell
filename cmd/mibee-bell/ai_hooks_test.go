package main

import (
	"context"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/eventbus"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/require"
)

// Regression: hot AI settings reload must keep the operational self-alert
// hook; previously ReloadAI received a hand-built AIConfig without
// OnAnalyzerDegraded, so breaker trips stopped producing the
// "AI 分析器熔断" notification after any AI setting save.
func TestAIRunnerConfigKeepsSelfAlertsAfterReloadShape(t *testing.T) {
	bus := eventbus.New(8)
	cfg := config.Config{}
	cfg.AI.DailyBudget = 7
	ac := aiRunnerConfig(cfg, nil, bus, "node-a")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events := make(chan *bellapi.Event, 4)
	go bus.Consume(ctx, func(ev *bellapi.Event) { events <- ev })

	require.NotNil(t, ac.OnAnalyzerDegraded)
	ac.OnAnalyzerDegraded("openai_compat/x", "timeout")
	select {
	case ev := <-events:
		require.Equal(t, "mibee-bell", ev.Source)
		require.Equal(t, "ai.analyzer_degraded", ev.Type)
		require.Equal(t, bellapi.SeverityError, ev.Severity)
		require.Equal(t, "AI 分析器熔断", ev.Title)
		require.Contains(t, ev.Body, "openai_compat/x")
		require.Contains(t, ev.Body, "timeout")
		require.Equal(t, "ai-degraded-openai_compat/x", ev.DedupKey)
		require.Equal(t, "node-a", ev.Node)
	case <-time.After(time.Second):
		t.Fatal("no analyzer_degraded self-alert event published")
	}

	require.NotNil(t, ac.OnBudgetExhausted)
	ac.OnBudgetExhausted(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	select {
	case ev := <-events:
		require.Equal(t, "ai.budget_exhausted", ev.Type)
		require.Contains(t, ev.Body, "7")
	case <-time.After(time.Second):
		t.Fatal("no budget_exhausted self-alert event published")
	}
}
