package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDecisionEnabledRequiresEmbeddedOrBaseURL(t *testing.T) {
	bad := Config{AI: AI{Decision: AIDecision{Enabled: true}}}
	require.Error(t, bad.ValidateAIEnrich(), "enabled local decision needs embedded or base_url")
	ok := Config{AI: AI{Decision: AIDecision{Enabled: true, Embedded: true}}}
	require.NoError(t, ok.ValidateAIEnrich())
	remote := Config{AI: AI{Decision: AIDecision{Enabled: true, BaseURL: "http://127.0.0.1:8000"}}}
	require.NoError(t, remote.ValidateAIEnrich())
}

func TestLegacyDecisionEnabledWithoutModelRepairsToEmbedded(t *testing.T) {
	c := Config{AI: AI{Decision: AIDecision{Enabled: true}}}
	c.ApplyDefaults()
	require.True(t, c.AI.Decision.Embedded, "legacy no-op config must normalize to embedded, not brick boot")
	require.NoError(t, c.ValidateAIEnrich())
}
