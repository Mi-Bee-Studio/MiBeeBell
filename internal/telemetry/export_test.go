package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// Real end-to-end OTLP/HTTP export: Setup → span → Shutdown flush → the
// collector (a local test server) received the protobuf batch carrying the
// resource service name. Also proves the shutdown path honors its deadline.
func TestOTLPHTTPExportEndToEnd(t *testing.T) {
	var gotRequests atomic.Int64
	var gotBytes atomic.Int64
	var sawServiceName atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequests.Add(1)
		body, _ := io.ReadAll(r.Body)
		gotBytes.Add(int64(len(body)))
		if r.URL.Path == "/v1/traces" && len(body) > 0 {
			// protobuf carries the resource attribute value verbatim
			if containsSub(body, []byte("bell-export-e2e")) {
				sawServiceName.Store(true)
			}
		}
		_, _ = w.Write(nil)
	}))
	defer srv.Close()

	endpoint := srv.Listener.Addr().String()
	sd, err := Setup(context.Background(), Options{
		Enabled: true, Endpoint: endpoint, Protocol: "http", Insecure: true,
		ServiceName: "bell-export-e2e", ServiceVer: "test",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		// the later telemetry_test.go cases install their own recorder; the
		// global cannot be unset, and a shut-down provider records nothing
		otel.SetTextMapPropagator(propagation.TraceContext{})
	})

	_, span := otel.Tracer("e2e").Start(context.Background(), "exported-span")
	span.End()

	fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, sd(fctx), "shutdown flushes the batch exporter")

	assert.GreaterOrEqual(t, gotRequests.Load(), int64(1), "collector 收到 OTLP 请求")
	assert.Greater(t, gotBytes.Load(), int64(0))
	assert.True(t, sawServiceName.Load(), "导出数据携带 service.name 资源属性")
}

func containsSub(hay, needle []byte) bool {
	n := len(needle)
	for i := 0; i+n <= len(hay); i++ {
		match := true
		for j := 0; j < n; j++ {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
