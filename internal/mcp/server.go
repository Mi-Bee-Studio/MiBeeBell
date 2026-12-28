// Package mcp implements a minimal, auditable MCP (Model Context Protocol)
// stdio server for MiBeeBell (#129). Tools are read/controlled only:
// query notifications/trace/rules/channels, preview rule matches, test a
// channel, create an explicit silence, export rules. There is deliberately
// no tool that changes pipeline/AI configuration or disables any gate —
// AI is never a gate and MCP cannot suppress pipeline safety.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Server is an MCP stdio server bound to the Bell management API.
type Server struct {
	BaseURL string
	Token   string
	Client  *http.Client
	Logger  *slog.Logger
	Actor   string
}

// New builds a server against baseURL with the single-admin token.
func New(baseURL, token string, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		Client:  &http.Client{Timeout: 20 * time.Second},
		Logger:  logger,
		Actor:   "mcp/single-admin",
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads newline-delimited JSON-RPC requests from r and writes responses to w.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	dec := json.NewDecoder(r)
	enc := json.NewEncoder(w)
	for {
		var req rpcRequest
		if err := dec.Decode(&req); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		resp := s.Handle(ctx, req)
		if resp == nil {
			continue // notification (no id): no response
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
}

// Handle processes one JSON-RPC request (exported for tests and embedding).
func (s *Server) Handle(ctx context.Context, req rpcRequest) *rpcResponse {
	resp := &rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		resp.Result = map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "mibee-bell", "version": "0.3.0"},
		}
	case "notifications/initialized", "ping":
		if req.ID == nil {
			return nil
		}
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": toolDefs()}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Error = &rpcError{Code: -32602, Message: "invalid params"}
			return resp
		}
		out, err := s.callTool(ctx, p.Name, p.Arguments)
		if err != nil {
			resp.Result = map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			}
			return resp
		}
		resp.Result = map[string]any{
			"content": []map[string]any{{"type": "text", "text": out}},
		}
	default:
		if req.ID == nil {
			return nil
		}
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
	return resp
}

func toolDefs() []map[string]any {
	tool := func(name, desc string, props map[string]any, required []string) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return map[string]any{"name": name, "description": desc, "inputSchema": schema}
	}
	strProp := map[string]any{"type": "string"}
	return []map[string]any{
		tool("list_notifications", "List recent notifications (read-only).", map[string]any{
			"limit": map[string]any{"type": "integer"},
		}, nil),
		tool("get_notification_trace", "Get the end-to-end trace for one notification (read-only).", map[string]any{
			"notification_id": strProp,
		}, []string{"notification_id"}),
		tool("list_channels", "List configured channels (secrets masked, read-only).", map[string]any{}, nil),
		tool("list_rules", "List routing rules (read-only).", map[string]any{}, nil),
		tool("preview_rule", "Dry-run a rule selector against recent events (read-only).", map[string]any{
			"match":    map[string]any{"type": "object"},
			"priority": map[string]any{"type": "integer"},
		}, []string{"match"}),
		tool("test_channel", "Send one test notification through a named channel (audited).", map[string]any{
			"name": strProp,
		}, []string{"name"}),
		tool("list_silences", "List silence windows (read-only).", map[string]any{}, nil),
		tool("create_silence", "Create an explicit silence window (audited; requires match or global=true).", map[string]any{
			"match":    map[string]any{"type": "object"},
			"global":   map[string]any{"type": "boolean"},
			"duration": strProp,
			"comment":  strProp,
		}, nil),
		tool("export_rules", "Export the rules pack as JSON (read-only).", map[string]any{}, nil),
		tool("get_overview", "Get today's overview counters (read-only).", map[string]any{}, nil),
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (string, error) {
	args := map[string]any{}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", fmt.Errorf("bad arguments: %w", err)
		}
	}
	// Audit every tool call with the single-admin actor context (#132 seam).
	s.Logger.Info("mcp tool call", "audit", "mcp", "actor", s.Actor, "scope", "full", "tool", name, "args", string(rawArgs))
	switch name {
	case "list_notifications":
		limit := 20
		if v, ok := args["limit"].(float64); ok && v > 0 {
			if v > 200 {
				v = 200
			}
			limit = int(v)
		}
		return s.do(ctx, http.MethodGet, fmt.Sprintf("/api/v1/notifications?limit=%d", limit), nil)
	case "get_notification_trace":
		id, _ := args["notification_id"].(string)
		if id == "" {
			return "", fmt.Errorf("notification_id is required")
		}
		return s.do(ctx, http.MethodGet, "/api/v1/notifications/"+url.PathEscape(id)+"/trace", nil)
	case "list_channels":
		return s.do(ctx, http.MethodGet, "/api/v1/channels", nil)
	case "list_rules":
		return s.do(ctx, http.MethodGet, "/api/v1/rules", nil)
	case "list_silences":
		return s.do(ctx, http.MethodGet, "/api/v1/silences", nil)
	case "get_overview":
		return s.do(ctx, http.MethodGet, "/api/v1/overview", nil)
	case "export_rules":
		return s.do(ctx, http.MethodGet, "/api/v1/rules/export", nil)
	case "preview_rule":
		if _, ok := args["match"]; !ok {
			return "", fmt.Errorf("match is required")
		}
		body, _ := json.Marshal(args)
		return s.do(ctx, http.MethodPost, "/api/v1/rules/preview", body)
	case "test_channel":
		nm, _ := args["name"].(string)
		if nm == "" {
			return "", fmt.Errorf("name is required")
		}
		return s.do(ctx, http.MethodPost, "/api/v1/channels/"+url.PathEscape(nm)+"/test", []byte("{}"))
	case "create_silence":
		body, _ := json.Marshal(args)
		return s.do(ctx, http.MethodPost, "/api/v1/silences", body)
	default:
		return "", fmt.Errorf("unknown tool %q", name)
	}
}

func (s *Server) do(ctx context.Context, method, path string, body []byte) (string, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.BaseURL+path, rd)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Carry the auditable actor/scope context (single-admin for now, #132).
	req.Header.Set("X-Bell-Actor", s.Actor)
	req.Header.Set("X-Bell-Scope", "full")
	resp, err := s.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("bell API %d: %s", resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
