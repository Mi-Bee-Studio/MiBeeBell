package channel

// matrix.go: Matrix client-server API push. txnId idempotency: the send
// transaction id derives from the event id, so a retried delivery maps to
// the same txn and the server de-duplicates; room ids carry characters that
// are illegal in a URL path (! and :) and are PathEscape'd per segment.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "matrix",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"token"},
		Docs:         "docs/channels.md",
		Summary:      "Matrix 房间消息（txnId 幂等，room_id 逐人订阅）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("matrix", buildMatrix)
	RegisterRecipientKeys("matrix", "room_id") // per-person room via subscriptions
}

type matrixChannel struct {
	server string
	token  string
	roomID string
	client *http.Client
}

func buildMatrix(cfg map[string]string) (bellapi.Channel, error) {
	server, err := mustCfg(cfg, "server", "matrix")
	if err != nil {
		return nil, err
	}
	token, err := mustCfg(cfg, "token", "matrix")
	if err != nil {
		return nil, err
	}
	client, err := newHTTPClient(cfg["proxy"])
	if err != nil {
		return nil, fmt.Errorf("channel matrix: proxy: %w", err)
	}
	return &matrixChannel{
		server: strings.TrimRight(server, "/"),
		token:  token,
		roomID: cfg["room_id"], // recipient-optional (mustRecipient at Send)
		client: client,
	}, nil
}

func (m *matrixChannel) Name() string { return "matrix" }

func (m *matrixChannel) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (m *matrixChannel) Send(ctx context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(m.roomID, "room_id", "matrix"); err != nil {
		return err
	}
	txn := msg.EventID
	if txn == "" {
		txn = "bell-" + uuid.NewString()
	}
	payload := struct {
		MsgType string `json:"msgtype"`
		Body    string `json:"body"`
	}{MsgType: "m.text", Body: msg.Title + "\n" + msg.Body}
	endpoint := m.server + "/_matrix/client/v3/rooms/" + url.PathEscape(m.roomID) +
		"/send/m.room.message/" + url.PathEscape(txn)
	return doPutJSON(ctx, m.client, endpoint, payload, map[string]string{"Authorization": "Bearer " + m.token})
}

// doPutJSON is the PUT sibling of doPostJSON (Matrix sends events with
// PUT); the HTTP status travels in the error text ("http NNN") for the
// dispatcher's retryable() classifier.
func doPutJSON(ctx context.Context, c *http.Client, endpoint string, payload any, hdr map[string]string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("put: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("http %d: %.200s", resp.StatusCode, raw)
	}
	return nil
}
