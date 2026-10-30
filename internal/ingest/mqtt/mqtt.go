// Package mqtt subscribes to MiBeeNvr status topics and normalizes payloads
// into events (ADR-005). It is the only place that knows NVR's on-the-wire
// contract: {prefix}/health/{camera_id} carries a HealthEvent JSON
// (event_type/status/message, status ∈ healthy|warning|error) and
// {prefix}/event/{topic} carries whitelisted event-bus payloads (ADR-025).
// Connection is resilient: paho auto-reconnect plus re-subscribe on every
// (re)connect; broker loss never panics the process.
package mqtt

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	gomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// ResolvePassword decrypts an enc:-prefixed MQTT password with the channel
// cipher (data-model.md §3 ingest.mqtt.password); plaintext passes through.
// A missing cipher or wrong key is an error — ciphertext must never be sent
// to a broker as if it were the password.
func ResolvePassword(c *secret.Cipher, pw string) (string, error) {
	if !secret.IsEnc(pw) {
		return pw, nil
	}
	if c == nil {
		return "", fmt.Errorf("mqtt password is enc:-encrypted but crypto.key is not configured")
	}
	out, err := c.Decrypt(pw)
	if err != nil {
		return "", fmt.Errorf("mqtt password decrypt: %w", err)
	}
	return out, nil
}

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

// eventTopicWhitelist mirrors ADR-025: high-frequency AI detection topics are
// deliberately absent — they reach Bell via NVR-side webhook with snapshots.
var eventTopicWhitelist = map[string]string{
	"camera.added":           bellapi.SeverityInfo,
	"camera.quality":         bellapi.SeverityWarning,
	"storage.health.changed": bellapi.SeverityWarning,
}

// positive event types resolve a previous alert (NVR isPositiveEvent).
var positiveHealthEvents = map[string]bool{
	"connection_restored": true,
	"freeze_recovered":    true,
}

// healthStatusSeverity maps NVR HealthEvent.Status to Bell severity.
func healthStatusSeverity(status string) string {
	switch status {
	case "healthy":
		return bellapi.SeverityInfo
	case "warning":
		return bellapi.SeverityWarning
	case "error":
		return bellapi.SeverityError
	}
	return bellapi.SeverityWarning
}

// nvrHealthEvent is the NVR model.HealthEvent payload (subset we consume).
type nvrHealthEvent struct {
	CameraID  string `json:"camera_id"`
	EventType string `json:"event_type"`
	Status    string `json:"status"`
	Message   string `json:"message"`
	Metadata  string `json:"metadata"`
	CreatedAt time.Time
}

// Subscriber owns one broker connection.
type Subscriber struct {
	cfg     config.MQTTBroker
	bus     Publisher
	node    string
	logger  *slog.Logger
	client  gomqtt.Client
	ignored atomic.Int64
}

// New builds a Subscriber for one broker entry.
func New(cfg config.MQTTBroker, bus Publisher, node string, logger *slog.Logger) *Subscriber {
	if logger == nil {
		logger = slog.Default()
	}
	return &Subscriber{cfg: cfg, bus: bus, node: node, logger: logger}
}

// Ignored reports how many non-whitelisted event topics were dropped.
func (s *Subscriber) Ignored() int64 { return s.ignored.Load() }

// Start connects asynchronously and subscribes on every (re)connect.
// A broker that is down does not fail startup — paho retries in the
// background (roadmap M2 acceptance: reconnect, never panic).
func (s *Subscriber) Start() {
	prefix := strings.TrimSuffix(s.cfg.TopicPrefix, "/")
	opts := gomqtt.NewClientOptions().
		AddBroker(s.cfg.Broker).
		SetClientID("mibee-bell-" + uuid.NewString()[:8]).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetOrderMatters(false).
		SetOnConnectHandler(func(c gomqtt.Client) {
			// paho invokes OnConnect from its comms goroutine; waiting on a
			// Subscribe token there self-deadlocks, so subscribe async.
			go s.subscribe(c, prefix)
			s.logger.Info("mqtt connected", "broker", s.cfg.Broker, "prefix", prefix)
		}).
		SetConnectionLostHandler(func(_ gomqtt.Client, err error) {
			s.logger.Warn("mqtt connection lost, auto-reconnecting", "broker", s.cfg.Broker, "error", err)
		})
	if s.cfg.Username != "" {
		opts.SetUsername(s.cfg.Username)
		opts.SetPassword(s.cfg.Password)
	}

	s.client = gomqtt.NewClient(opts)
	go func() {
		if tok := s.client.Connect(); tok.Wait() && tok.Error() != nil {
			s.logger.Warn("mqtt connect retrying in background", "broker", s.cfg.Broker, "error", tok.Error())
		}
	}()
}

// Stop disconnects cleanly.
func (s *Subscriber) Stop() {
	if s.client != nil {
		s.client.Disconnect(250)
	}
}

func (s *Subscriber) subscribe(c gomqtt.Client, prefix string) {
	handler := func(_ gomqtt.Client, m gomqtt.Message) {
		s.Handle(m.Topic(), m.Payload())
	}
	// paho tokens are async; errors are surfaced via the logger.
	for _, sub := range []struct {
		topic string
		qos   byte
	}{
		{prefix + "/health/+", 1},
		{prefix + "/event/+", 1},
	} {
		if tok := c.Subscribe(sub.topic, sub.qos, handler); tok.WaitTimeout(5*time.Second) && tok.Error() != nil {
			s.logger.Error("mqtt subscribe failed", "topic", sub.topic, "error", tok.Error())
		}
	}
}

// Handle normalizes one MQTT message (exported for tests).
func (s *Subscriber) Handle(topic string, payload []byte) {
	prefix := strings.TrimSuffix(s.cfg.TopicPrefix, "/")
	rel := strings.TrimPrefix(topic, prefix+"/")

	now := time.Now()
	switch {
	case strings.HasPrefix(rel, "health/"):
		s.handleHealth(rel, payload, now)
	case strings.HasPrefix(rel, "event/"):
		s.handleEvent(rel, payload, now)
	default:
		s.ignored.Add(1)
	}
}

func (s *Subscriber) handleHealth(rel string, payload []byte, now time.Time) {
	var he nvrHealthEvent
	if err := json.Unmarshal(payload, &he); err != nil {
		s.logger.Warn("mqtt health payload not JSON", "topic", rel, "error", err)
		s.ignored.Add(1)
		return
	}
	cameraID := he.CameraID
	if cameraID == "" {
		cameraID = strings.TrimPrefix(rel, "health/")
	}
	eventType := he.EventType
	if eventType == "" {
		eventType = "unknown"
	}

	ev := &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "mibee-nvr",
		SourceRef: cameraID,
		Type:      "health." + eventType,
		Severity:  healthStatusSeverity(he.Status),
		Title:     fmt.Sprintf("%s %s", cameraID, eventType),
		Body:      he.Message,
		Tags:      map[string]string{"camera_id": cameraID},
		DedupKey:  bellapi.AutoDedupKey("mibee-nvr", "health."+eventType, cameraID),
		Node:      s.node,
		FiredAt:   now,
		CreatedAt: now,
		RawJSON:   string(payload),
	}
	if he.Metadata != "" {
		ev.Tags["metadata"] = he.Metadata
	}
	if positiveHealthEvents[eventType] {
		resolved := now
		ev.ResolvedAt = &resolved
	}
	s.bus.Publish(ev)
}

func (s *Subscriber) handleEvent(rel string, payload []byte, now time.Time) {
	topicName := strings.TrimPrefix(rel, "event/")
	severity, ok := eventTopicWhitelist[topicName]
	if !ok {
		s.ignored.Add(1)
		return
	}

	var probe map[string]any
	_ = json.Unmarshal(payload, &probe)
	sourceRef := ""
	for _, k := range []string{"camera_id", "cameraId", "id", "name"} {
		if v, ok := probe[k].(string); ok && v != "" {
			sourceRef = v
			break
		}
	}

	s.bus.Publish(&bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "mibee-nvr",
		SourceRef: sourceRef,
		Type:      topicName,
		Severity:  severity,
		Title:     topicName,
		Body:      string(payload),
		Tags:      map[string]string{"mqtt_topic": topicName},
		DedupKey:  bellapi.AutoDedupKey("mibee-nvr", topicName, sourceRef),
		Node:      s.node,
		FiredAt:   now,
		CreatedAt: now,
		RawJSON:   string(payload),
	})
}
