package plugin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

func TestRegisterChannelManifestValidation(t *testing.T) {
	good := Manifest{Name: "sms_x", Kind: "channel", Version: "1.0.0", APIVersion: bellapi.APIVersion}

	require.NoError(t, RegisterChannelManifest(good))

	// contract version mismatch is refused (the whole point of the field)
	err := RegisterChannelManifest(Manifest{Name: "sms_bad", Kind: "channel", APIVersion: bellapi.APIVersion + 7})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "api_version")

	err = RegisterChannelManifest(Manifest{Name: "sms_bad", Kind: "channel"})
	require.Error(t, err, "api_version 0 is always a mismatch")

	// unknown kind refused
	err = RegisterChannelManifest(Manifest{Name: "weird", Kind: "widget", APIVersion: bellapi.APIVersion})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "kind")

	// unnamed refused
	require.Error(t, RegisterChannelManifest(Manifest{Kind: "channel", APIVersion: bellapi.APIVersion}))
}

func TestChannelManifestsListing(t *testing.T) {
	require.NoError(t, RegisterChannelManifest(Manifest{
		Name: "b_second", Kind: "channel", Version: "1.0.0", APIVersion: bellapi.APIVersion}))
	require.NoError(t, RegisterChannelManifest(Manifest{
		Name: "a_first", Kind: "channel", Version: "1.0.0", APIVersion: bellapi.APIVersion}))
	list := ChannelManifests()
	require.GreaterOrEqual(t, len(list), 2)
	// sorted by name
	for i := 1; i < len(list); i++ {
		assert.Less(t, list[i-1].Name, list[i].Name)
	}
}
