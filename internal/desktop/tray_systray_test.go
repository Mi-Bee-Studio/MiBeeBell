//go:build linux || windows

package desktop

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RunTray's argument validation (systray platforms only — the stub returns
// ErrTrayUnsupported before validating). The systray event loop itself is
// never started in tests: it would grab a real tray icon / need DBus.
func TestRunTrayValidation(t *testing.T) {
	_, err := RunTray(TrayConfig{Icon: iconPNG})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OnQuit")

	_, err = RunTray(TrayConfig{OnQuit: func() {}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "icon")
}
