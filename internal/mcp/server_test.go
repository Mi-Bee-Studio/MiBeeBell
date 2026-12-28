package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPProtocolAndAuditedTools(t *testing.T) {
	var seenAuth, seenActor string
	var seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenActor = r.Header.Get("X-Bell-Actor")
		seenPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	m := New(srv.URL, "tok-123", log)
	ctx := context.Background()

	// initialize
	resp := m.Handle(ctx, rpcRequest{JSONRPC: "2.0", ID: 1, Method: "initialize"})
	require.NotNil(t, resp)
	assert.Contains(t, resp.Result.(map[string]any)["serverInfo"].(map[string]any)["name"], "mibee-bell")

	// tools/list: read/controlled surface only
	resp = m.Handle(ctx, rpcRequest{JSONRPC: "2.0", ID: 2, Method: "tools/list"})
	tools := resp.Result.(map[string]any)["tools"].([]map[string]any)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl["name"].(string)] = true
	}
	for _, want := range []string{"list_notifications", "get_notification_trace", "preview_rule", "test_channel", "create_silence", "export_rules"} {
		assert.True(t, names[want], "tool "+want)
	}
	for _, banned := range []string{"update_rules", "update_channels", "update_settings", "ai_gate"} {
		assert.False(t, names[banned], "no privileged mutation tool "+banned)
	}

	// tools/call → HTTP request with Bearer token + auditable actor header
	params, _ := json.Marshal(map[string]any{"name": "list_notifications", "arguments": map[string]any{"limit": 5}})
	resp = m.Handle(ctx, rpcRequest{JSONRPC: "2.0", ID: 3, Method: "tools/call", Params: params})
	out := resp.Result.(map[string]any)["content"].([]map[string]any)[0]["text"].(string)
	assert.Contains(t, out, `"ok":true`)
	assert.Equal(t, "Bearer tok-123", seenAuth)
	assert.Equal(t, "mcp/single-admin", seenActor)
	assert.Equal(t, "/api/v1/notifications", seenPath)
	assert.Contains(t, buf.String(), "mcp tool call")
	assert.Contains(t, buf.String(), "actor=mcp/single-admin")

	// error for unknown tool, no panic
	bad, _ := json.Marshal(map[string]any{"name": "delete_everything"})
	resp = m.Handle(ctx, rpcRequest{JSONRPC: "2.0", ID: 4, Method: "tools/call", Params: bad})
	assert.True(t, resp.Result.(map[string]any)["isError"].(bool))

	// Serve loop: initialize then ping then EOF
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","id":2,"method":"ping"}
`)
	var outBuf strings.Builder
	require.NoError(t, m.Serve(ctx, in, &outBuf))
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	assert.Len(t, lines, 2)
	var rpc struct {
		Result map[string]any `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &rpc))
	assert.Equal(t, "2024-11-05", rpc.Result["protocolVersion"])
	_ = io.EOF
}
