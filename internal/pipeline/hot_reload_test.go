package pipeline

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunnerHotReloadAIAndLang(t *testing.T) {
	r := NewRunner(Config{Lang: "zh-CN", AI: AIConfig{DailyBudget: 100}})
	old, ok := r.processor("enrich")
	require.True(t, ok)

	r.ReloadAI(AIConfig{DailyBudget: 7, CacheTTL: time.Minute, BreakerThreshold: 3}, 9*time.Second)
	r.SetLang("en-US")
	assert.Equal(t, 7, r.AIStatus().DailyBudget)
	assert.Equal(t, 9*time.Second, r.budget)
	assert.Equal(t, "en-US", r.lang)
	next, ok := r.processor("enrich")
	require.True(t, ok)
	assert.NotSame(t, old, next, "enrich gate swapped in place without restart")
}
