package channel

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A1: parse the devices config. <device_id>:<push_credential>[;...].
func TestScoutDevicesConfig(t *testing.T) {
	ch, err := Build("scout", map[string]string{
		"name":    "scout-main",
		"devices": "dev-a:tok-a;dev-b:tok-b",
	})
	require.NoError(t, err)
	s, ok := ch.(*scoutChannel)
	require.True(t, ok)
	require.Len(t, s.devices, 2)
	assert.Equal(t, "dev-a", s.devices[0].ID)
	assert.Equal(t, "tok-a", s.devices[0].Credential)
	assert.Equal(t, "dev-b", s.devices[1].ID)
	assert.Equal(t, "tok-b", s.devices[1].Credential)
}

func TestScoutDevicesConfigRejectsMalformed(t *testing.T) {
	for _, bad := range []string{
		"dev-without-colon",
		"dev-a:tok-a;",    // trailing separator
		":tok",            // empty id
		"dev:",            // empty credential
		"dev-a:tok-a;bad", // second entry malformed
	} {
		_, err := Build("scout", map[string]string{"devices": bad})
		assert.Error(t, err, "devices=%q must be rejected", bad)
	}

	// Absent config is legal (v0.1 placeholder behavior preserved).
	ch, err := Build("scout", nil)
	require.NoError(t, err)
	assert.Empty(t, ch.(*scoutChannel).devices)
}

// A1: fan-out contract. A single bad device must not fail the whole channel;
// all devices failing together does. The transport itself is injected so this
// test is socket-free (M1/M2 plug in later).
func TestScoutFanoutPartialFailure(t *testing.T) {
	s := &scoutChannel{
		name: "scout-main",
		devices: []scoutDevice{
			{ID: "a", Credential: "tok-a"},
			{ID: "b", Credential: "tok-bad"},
			{ID: "c", Credential: "tok-c"},
		},
	}
	sent := []string{}
	s.deliver = func(dev scoutDevice, _ bellapi.RenderedMessage) error {
		sent = append(sent, dev.ID)
		if dev.Credential == "tok-bad" {
			return assert.AnError
		}
		return nil
	}

	err := s.Send(context.Background(), msg())
	require.NoError(t, err, "one bad token must not fail the channel")
	assert.Equal(t, []string{"a", "b", "c"}, sent, "every device attempted")

	// All failing -> channel fails (dispatch retry/audit kicks in).
	s.deliver = func(scoutDevice, bellapi.RenderedMessage) error { return assert.AnError }
	require.Error(t, s.Send(context.Background(), msg()))
}

// A2: deep_link is additive and passes through the scout payload.
func TestScoutDeepLinkPassthrough(t *testing.T) {
	s := &scoutChannel{name: "scout", devices: []scoutDevice{{ID: "a", Credential: "tok"}}}
	var got map[string]any
	s.deliver = func(_ scoutDevice, m bellapi.RenderedMessage) error {
		b, err := json.Marshal(scoutPayload(m))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &got))
		return nil
	}

	m := msg()
	m.DeepLink = "mibee://nvr/live?camera=cam-1&t=1700000000"
	require.NoError(t, s.Send(context.Background(), m))
	assert.Equal(t, m.DeepLink, got["deep_link"])

	m.DeepLink = ""
	got = nil // fresh map — the deliver closure overwrites, but assert on this round only
	require.NoError(t, s.Send(context.Background(), m))
	assert.NotContains(t, got, "deep_link", "absent deep_link stays absent (byte-identical)")
}

// No devices configured: v0.1 placeholder behavior (success, no transport).
func TestScoutSendWithoutDevices(t *testing.T) {
	ch, err := Build("scout", nil)
	require.NoError(t, err)
	require.NoError(t, ch.Send(context.Background(), msg()))
}

func TestScoutRateLimitUnchanged(t *testing.T) {
	ch, err := Build("scout", nil)
	require.NoError(t, err)
	burst, window := ch.RateLimit()
	assert.Equal(t, 1000, burst)
	assert.Equal(t, time.Minute, window)
}
