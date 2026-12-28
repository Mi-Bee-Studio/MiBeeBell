package protocol

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValid(t *testing.T) {
	for _, k := range All {
		assert.True(t, Valid(k), "%q is a known protocol", k)
	}
	assert.False(t, Valid("bogus"))
	assert.False(t, Valid(""))
}

func TestDedup(t *testing.T) {
	assert.Equal(t, []string{"grafana", "dingtalk"},
		Dedup([]string{"grafana", "bogus", "dingtalk", "grafana"}),
		"unknown keys dropped, duplicates collapsed, order preserved")
	assert.Empty(t, Dedup([]string{"bogus"}))
	assert.Empty(t, Dedup(nil))
	assert.Equal(t, []string{Webhook}, Dedup([]string{"webhook"}))
}
