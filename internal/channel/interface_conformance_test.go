package channel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// every adapter satisfies the interface and declares a sane rate limit
func TestAllAdaptersInterfaceConformance(t *testing.T) {
	builds := map[string]map[string]string{
		"wecom_robot":     {"key": "K", "api_base": "http://127.0.0.1:1/x"},
		"dingtalk_robot":  {"token": "T", "api_base": "http://127.0.0.1:1/x"},
		"feishu_robot":    {"webhook": "http://127.0.0.1:1/x"},
		"smtp":            {"host": "h", "from": "f", "to": "a@x"},
		"telegram":        {"token": "T", "chat_id": "1", "api_base": "http://127.0.0.1:1/x"},
		"slack_webhook":   {"url": "http://127.0.0.1:1/x"},
		"discord_webhook": {"url": "http://127.0.0.1:1/x"},
		"webhook":         {"url": "http://127.0.0.1:1/x"},
		"scout":           {},
	}
	for typeName, cfg := range builds {
		t.Run(typeName, func(t *testing.T) {
			ch, err := Build(typeName, cfg)
			require.NoError(t, err)
			assert.Equal(t, typeName, ch.Name())
			burst, window := ch.RateLimit()
			assert.Greater(t, burst, 0)
			assert.Greater(t, int64(window), int64(0))
		})
	}
}
