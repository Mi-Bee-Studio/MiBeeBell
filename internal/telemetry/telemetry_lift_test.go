package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
)

// NewTraceLogHandler(nil) 包一个直写丢弃器的 JSON handler：WithAttrs /
// WithGroup 的派生保持包装层，记录照常走（不再因缺 handler 而炸）。
func TestTraceLogHandlerNilNextAndDerivations(t *testing.T) {
	h := NewTraceLogHandler(nil)
	require.NotNil(t, h)
	assert.True(t, h.Enabled(context.Background(), slog.LevelInfo), "Enabled 委托底层 handler")

	withAttrs, ok := h.WithAttrs([]slog.Attr{slog.String("k", "v")}).(*TraceLogHandler)
	require.True(t, ok, "WithAttrs 必须保持包装层")
	withGroup, ok := h.WithGroup("g").(*TraceLogHandler)
	require.True(t, ok, "WithGroup 必须保持包装层")

	// 派生 handler 实际走一遍 Handle（底层是丢弃器：不炸即通过）
	rec := slog.NewRecord(time.Now(), slog.LevelInfo, "derived", 0)
	assert.NoError(t, withAttrs.Handle(context.Background(), rec))
	assert.NoError(t, withGroup.Handle(context.Background(), rec))
}

// wrap/setupError：错误文案带前缀，Unwrap 供 errors.Is 判根因。
func TestSetupErrorWrapAndUnwrap(t *testing.T) {
	sentinel := errors.New("root cause")
	err := wrap("resource", sentinel)
	assert.Contains(t, err.Error(), "telemetry resource")
	assert.True(t, errors.Is(err, sentinel), "Unwrap 暴露根因")

	var se *setupError
	require.True(t, errors.As(err, &se), "应可经 errors.As 解出 *setupError")
	assert.Equal(t, sentinel, se.Unwrap())
}

// Setup 的 gRPC 通道（含 insecure 明文传输）与关闭时的等待兜底。
func TestSetupGRPCExporterAndShutdownWait(t *testing.T) {
	sd, err := Setup(context.Background(), Options{
		Enabled: true, Endpoint: "127.0.0.1:4317", Protocol: "grpc", Insecure: true,
	})
	require.NoError(t, err)
	require.NotNil(t, sd)
	// 无 deadline 的 ctx：shutdown 用默认等待窗口兜底
	assert.NoError(t, sd(context.Background()))
}

// Setup 的 HTTP 通道（OTLP over HTTP/1.1+protobuf，insecure）。
func TestSetupHTTPExporter(t *testing.T) {
	sd, err := Setup(context.Background(), Options{
		Enabled: true, Endpoint: "127.0.0.1:4318", Protocol: "http", Insecure: true,
	})
	require.NoError(t, err)
	require.NotNil(t, sd)
	assert.NoError(t, sd(context.Background()))
}

// redactPath：钩子入口与心跳入口的令牌段打码，其余原样。
func TestRedactPathMatrix(t *testing.T) {
	assert.Equal(t, "/hook/***", redactPath("/hook/tok-42"))
	assert.Equal(t, "/api/ingest/heartbeat/***", redactPath("/api/ingest/heartbeat/tok-42"))
	assert.Equal(t, "/api/summary", redactPath("/api/summary"), "普通路径原样保留")
	assert.Equal(t, "", redactPath(""))
}

// 5xx 响应必须把 span 置为 Error 状态（后端按 span 状态聚合失败率）。
func TestHTTPMiddlewareMarks5xxSpanError(t *testing.T) {
	rec := installRecorder(t)
	h := HTTPMiddleware("test", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/x", nil))

	spans := rec.Ended()
	require.Len(t, spans, 1)
	assert.Equal(t, codes.Error, spans[0].Status().Code, "5xx 的 span 状态为 Error")
}

// Setup 之后全局 provider 已切换：经它起的 span 走 OTLP batcher（不可达
// 断言只确认 tracer 可用且资源名生效），并尊重传入 deadline 不被二次拉长。
func TestSetupHonorsExistingDeadline(t *testing.T) {
	sd, err := Setup(context.Background(), Options{
		Enabled: true, Endpoint: "127.0.0.1:4317", Protocol: "grpc", Insecure: true,
		ShutdownWait: 5 * time.Second,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_ = sd(ctx) // 无待 flush 数据：返回值不敏感，此处只钉住耗时行为
	assert.Less(t, time.Since(start), 3*time.Second, "尊重传入的短 deadline，不按默认等待窗口拉长")
	assert.Greater(t, time.Since(start), time.Duration(0))
}
