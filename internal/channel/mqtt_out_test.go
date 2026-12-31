package channel

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mqttOutCapture struct {
	broker   string
	username string
	password string
	clientID string
	topic    string
	qos      byte
	retain   bool
	payload  map[string]any
}

// mqttOutSwap replaces the transport seam and restores it after the test.
func mqttOutSwap(t *testing.T, err error) *mqttOutCapture {
	t.Helper()
	old := mqttPublish
	cap := &mqttOutCapture{}
	mqttPublish = func(broker, username, password, clientID, topic string, qos byte, retain bool, payload []byte) error {
		cap.broker, cap.username, cap.password = broker, username, password
		cap.clientID, cap.topic, cap.qos, cap.retain = clientID, topic, qos, retain
		_ = json.Unmarshal(payload, &cap.payload)
		return err
	}
	t.Cleanup(func() { mqttPublish = old })
	return cap
}

func TestMQTTOutPublish(t *testing.T) {
	cap := mqttOutSwap(t, nil)
	ch, err := Build("mqtt_out", map[string]string{
		"broker": "tcp://192.168.1.10:1883", "username": "u", "password": "p",
		"topic": "mibee/bell/notify/alerts"})
	require.NoError(t, err)
	m := msg()
	require.NoError(t, ch.Send(context.Background(), m))
	assert.Equal(t, "tcp://192.168.1.10:1883", cap.broker)
	assert.Equal(t, "u", cap.username)
	assert.Equal(t, "p", cap.password)
	assert.Equal(t, "mibee/bell/notify/alerts", cap.topic)
	assert.Equal(t, byte(1), cap.qos, "error severity publishes QoS 1")
	assert.False(t, cap.retain)
	assert.Contains(t, cap.clientID, "mibee-bell-", "client id keeps its prefix")
	assert.Equal(t, m.Title, cap.payload["title"])
	assert.Equal(t, m.Body, cap.payload["body"])
	assert.Equal(t, "error", cap.payload["severity"])
	assert.Equal(t, false, cap.payload["resolved"])
}

func TestMQTTOutQoSMapping(t *testing.T) {
	cap := mqttOutSwap(t, nil)
	ch, err := Build("mqtt_out", map[string]string{"broker": "tcp://b:1883", "topic": "t"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "T", Body: "B", Severity: bellapi.SeverityInfo}))
	assert.Equal(t, byte(0), cap.qos, "info = at-most-once")
	require.NoError(t, ch.Send(context.Background(), bellapi.RenderedMessage{
		Title: "T", Body: "B", Severity: bellapi.SeverityCritical, Resolved: true}))
	assert.Equal(t, byte(1), cap.qos, "resolved still publishes at the severity's QoS")
	assert.Equal(t, true, cap.payload["resolved"])
}

func TestMQTTOutRetainAndClientID(t *testing.T) {
	cap := mqttOutSwap(t, nil)
	ch, err := Build("mqtt_out", map[string]string{
		"broker": "tcp://b:1883", "topic": "t", "retain": "true", "client_id": "bell-lab"})
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
	assert.True(t, cap.retain)
	assert.Contains(t, cap.clientID, "bell-lab-")
}

func TestMQTTOutEmptyTopic(t *testing.T) {
	mqttOutSwap(t, nil)
	ch, err := Build("mqtt_out", map[string]string{"broker": "tcp://b:1883"})
	require.NoError(t, err, "topic is recipient-optional at build")
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "recipient")
}

func TestMQTTOutPublishErrorIsNetworkClass(t *testing.T) {
	mqttOutSwap(t, assert.AnError)
	ch, err := Build("mqtt_out", map[string]string{"broker": "tcp://b:1883", "topic": "t"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err, "transport failures are plain network-class errors (dispatcher retries)")
}

func TestMQTTOutBuildError(t *testing.T) {
	_, err := Build("mqtt_out", map[string]string{})
	assert.ErrorContains(t, err, `"broker"`)
}

func TestMQTTOutRealTransportUnreachable(t *testing.T) {
	// no seam swap: exercise the real one-shot transport against a closed port
	ch, err := Build("mqtt_out", map[string]string{"broker": "tcp://127.0.0.1:1", "topic": "t"})
	require.NoError(t, err)
	err = ch.Send(context.Background(), msg())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mqtt_out")
}
