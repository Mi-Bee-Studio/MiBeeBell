package channel

// mqtt_out.go: MQTT outbound publisher -- closes the LAN loop (Bell until
// now only subscribed). The adapter contract forbids long-lived
// connections, so each Send is a one-shot connect -> publish ->
// disconnect: a LAN broker handshake costs ~10-20ms per alert, and
// statelessness means a restart changes nothing. severity maps to QoS
// (info = 0 at-most-once, everything else = 1 at-least-once); `retain` is
// opt-in for last-alert caching. MQTT has no HTTP proxy: a configured
// proxy key is deliberately ignored.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	gomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/plugin"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func init() {
	manifest := plugin.Manifest{
		Name:         "mqtt_out",
		Kind:         "channel",
		Version:      "1.0.0",
		APIVersion:   bellapi.APIVersion,
		SecretFields: []string{"password"},
		Docs:         "docs/channels.md",
		Summary:      "MQTT 出站发布（内网零依赖，severity 映射 QoS，topic 逐人订阅）",
	}
	if err := plugin.RegisterChannelManifest(manifest); err != nil {
		panic(err)
	}
	Register("mqtt_out", buildMQTTOut)
	RegisterRecipientKeys("mqtt_out", "topic") // per-person topic via subscriptions
}

// mqttPublish is the transport seam (tests swap it). One-shot: connect,
// publish, disconnect; every wait is bounded so a stalled broker cannot
// pin a dispatcher worker.
var mqttPublish = func(broker, username, password, clientID, topic string, qos byte, retain bool, payload []byte) error {
	opts := gomqtt.NewClientOptions().
		AddBroker(broker).
		SetUsername(username).
		SetPassword(password).
		SetClientID(clientID).
		SetConnectTimeout(5 * time.Second).
		SetWriteTimeout(5 * time.Second).
		SetAutoReconnect(false).
		SetConnectRetry(false)
	client := gomqtt.NewClient(opts)
	tok := client.Connect()
	if !tok.WaitTimeout(5 * time.Second) {
		client.Disconnect(50) // ms quiesce
		return fmt.Errorf("mqtt_out: connect timeout")
	}
	if err := tok.Error(); err != nil {
		client.Disconnect(50) // ms quiesce
		return fmt.Errorf("mqtt_out: connect: %w", err)
	}
	ptok := client.Publish(topic, qos, retain, payload)
	if !ptok.WaitTimeout(5 * time.Second) {
		client.Disconnect(50) // ms quiesce
		return fmt.Errorf("mqtt_out: publish timeout")
	}
	perr := ptok.Error()
	client.Disconnect(250) // ms quiesce
	if perr != nil {
		return fmt.Errorf("mqtt_out: publish: %w", perr)
	}
	return nil
}

type mqttOutChannel struct {
	broker   string
	username string
	password string
	topic    string
	clientID string
	retain   bool
}

func buildMQTTOut(cfg map[string]string) (bellapi.Channel, error) {
	broker, err := mustCfg(cfg, "broker", "mqtt_out")
	if err != nil {
		return nil, err
	}
	clientID := strings.TrimSpace(cfg["client_id"])
	if clientID == "" {
		clientID = "mibee-bell"
	}
	return &mqttOutChannel{
		broker:   broker,
		username: cfg["username"],
		password: cfg["password"],
		topic:    cfg["topic"], // recipient-optional (mustRecipient at Send)
		clientID: clientID,
		retain:   cfg["retain"] == "true" || cfg["retain"] == "1",
	}, nil
}

func (m *mqttOutChannel) Name() string { return "mqtt_out" }

func (m *mqttOutChannel) RateLimit() (int, time.Duration) { return 30, time.Minute }

func (m *mqttOutChannel) Send(_ context.Context, msg bellapi.RenderedMessage) error {
	if err := mustRecipient(m.topic, "topic", "mqtt_out"); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"title":        msg.Title,
		"body":         msg.Body,
		"severity":     msg.Severity,
		"resolved":     msg.Resolved,
		"dedup_key":    msg.DedupKey,
		"event_id":     msg.EventID,
		"snapshot_url": msg.SnapshotURL,
		"lang":         msg.Lang,
	})
	if err != nil {
		return fmt.Errorf("mqtt_out: payload: %w", err)
	}
	qos := byte(0) // info = at-most-once; everything else at-least-once
	if msg.Severity != bellapi.SeverityInfo {
		qos = 1
	}
	clientID := m.clientID + "-" + uuid.NewString()[:8]
	return mqttPublish(m.broker, m.username, m.password, clientID, m.topic, qos, m.retain, payload)
}
