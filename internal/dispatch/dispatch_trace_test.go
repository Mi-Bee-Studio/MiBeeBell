package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// ADR-033: the async delivery worker joins the notification's pipeline
// trace via the remote span context captured at enqueue time.
func TestDeliverySpanJoinsPipelineTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	db := newTestDB(t)
	seedChannel(t, db, "ok1", "test_ok")
	d := New(Config{Store: db, RetryBase: time.Millisecond})
	require.NoError(t, d.Reload(context.Background()))
	defer d.Close()

	// a "pipeline" trace to inherit
	pctx, parent := otel.Tracer("pipeline").Start(context.Background(), "bell.pipeline")
	n := notif()
	persistNotif(t, db, n)
	d.NotifyWithContext(pctx, n, []string{"ok1"}, nil)
	parent.End()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(rec.Ended()) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	var channel sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.Name() == "bell.channel" {
			channel = s
		}
	}
	require.NotNil(t, channel, "bell.channel span 必须存在")
	assert.Equal(t, parent.SpanContext().TraceID(), channel.SpanContext().TraceID(),
		"渠道投递 span 与管道同 trace（异步不丢链路）")
	for _, kv := range channel.Attributes() {
		if string(kv.Key) == "bell.channel.result" {
			assert.Equal(t, "sent", kv.Value.AsString())
		}
	}
}
