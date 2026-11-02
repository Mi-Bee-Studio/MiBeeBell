package telemetry

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Setup disabled → noop shutdown, no error.
func TestSetupDisabledIsNoop(t *testing.T) {
	sd, err := Setup(context.Background(), Options{})
	require.NoError(t, err)
	require.NotNil(t, sd)
	assert.NoError(t, sd(context.Background()))
}

// Setup enabled without endpoint → error (caller logs and continues).
func TestSetupEnabledRequiresEndpoint(t *testing.T) {
	_, err := Setup(context.Background(), Options{Enabled: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "endpoint")
}

func TestSetupRejectsUnknownProtocol(t *testing.T) {
	_, err := Setup(context.Background(), Options{Enabled: true, Endpoint: "col:4317", Protocol: "smtp"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grpc or http")
}

// installRecorder swaps in a recording global tracer provider + W3C
// propagator and restores the previous provider on cleanup.
func installRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})
	return rec
}

// HTTP middleware: W3C traceparent extracted → server span joins the
// caller's trace; response echoes a traceparent; attributes recorded.
func TestHTTPMiddlewareExtractsAndInjects(t *testing.T) {
	rec := installRecorder(t)

	// an upstream "caller" trace to inherit
	ctx, parent := otel.Tracer("caller").Start(context.Background(), "caller-span")
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/x", nil)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	parent.End()

	var handlerTraceID string
	h := HTTPMiddleware("test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerTraceID = TraceID(r.Context())
		w.WriteHeader(http.StatusTeapot)
	}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	assert.NotEmpty(t, handlerTraceID, "handler joins the extracted trace")
	assert.Equal(t, parent.SpanContext().TraceID().String(), handlerTraceID)
	assert.Equal(t, http.StatusTeapot, w.Code)
	assert.NotEmpty(t, w.Header().Get("Traceparent"), "response carries traceparent")

	spans := rec.Ended()
	var httpSpan sdktrace.ReadOnlySpan
	for _, s := range spans {
		if s.Name() == "bell.http" {
			httpSpan = s
		}
	}
	require.NotNil(t, httpSpan, "bell.http span 必须存在")
	assert.Equal(t, parent.SpanContext().TraceID(), httpSpan.SpanContext().TraceID(),
		"server span continues the caller trace")
}

// slog correlation: records inside a span gain trace_id/span_id; records
// outside stay clean.
func TestTraceLogHandlerCorrelates(t *testing.T) {
	installRecorder(t)
	buf := &lineSink{}
	logger := slog.New(NewTraceLogHandler(slog.NewTextHandler(buf, nil)))

	logger.InfoContext(context.Background(), "outside")
	sctx, span := otel.Tracer("t").Start(context.Background(), "s")
	logger.InfoContext(sctx, "inside")
	logger.InfoContext(context.Background(), "outside-plain")
	span.End()

	lines := buf.lines()
	require.Len(t, lines, 3)
	assert.NotContains(t, lines[0], "trace_id=")
	assert.Contains(t, lines[1], "trace_id=", "span 内日志携带 trace_id")
	assert.Contains(t, lines[1], "span_id=")
	assert.NotContains(t, lines[2], "trace_id=")
}

func TestTraceIDEmptyWithoutSpan(t *testing.T) {
	assert.Empty(t, TraceID(context.Background()))
}

// lineSink is a tiny io.Writer collecting whole lines.
type lineSink struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *lineSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *lineSink) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, l := range strings.Split(s.b.String(), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

var _ io.Writer = (*lineSink)(nil)

// ADR-033 leak fix: ingest tokens ride the URL — span attributes must carry
// the redacted path, never the credential.
func TestHTTPMiddlewareRedactsIngestToken(t *testing.T) {
	rec := installRecorder(t)
	h := HTTPMiddleware("test", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/ingest/webhook/super-secret-tok-42", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)

	spans := rec.Ended()
	require.Len(t, spans, 1)
	var path string
	var all strings.Builder
	for _, kv := range spans[0].Attributes() {
		if string(kv.Key) == "url.path" {
			path = kv.Value.AsString()
		}
		all.WriteString(kv.Value.AsString())
	}
	assert.Equal(t, "/api/ingest/webhook/***", path)
	assert.NotContains(t, all.String(), "super-secret-tok-42")
}
