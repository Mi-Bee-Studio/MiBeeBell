package metrics

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMetricsEndpointAndCounters(t *testing.T) {
	EventsIngested.WithLabelValues("mibee-nvr").Inc()
	EventsDropped.WithLabelValues("dedup").Add(3)
	NotificationsTotal.WithLabelValues("error").Inc()
	Deliveries.WithLabelValues("wecom-ops", "sent").Inc()

	var once sync.Once
	RegisterGaugeFunc("bell_test_gauge", "test gauge", func() float64 {
		once.Do(func() {})
		return 42
	})

	srv := httptest.NewServer(Handler())
	t.Cleanup(srv.Close)

	resp, err := srv.Client().Get(srv.URL)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body := make([]byte, 1<<20)
	n, _ := resp.Body.Read(body)
	text := string(body[:n])

	assert.Contains(t, text, "bell_events_ingested_total{source=\"mibee-nvr\"} 1")
	assert.Contains(t, text, "bell_events_dropped_total{stage=\"dedup\"} 3")
	assert.Contains(t, text, "bell_notifications_total{severity=\"error\"} 1")
	assert.Contains(t, text, "bell_deliveries_total{channel=\"wecom-ops\",status=\"sent\"} 1")
	assert.Contains(t, text, "bell_test_gauge 42")
	assert.True(t, strings.Contains(text, "# HELP bell_events_ingested_total"))
}
