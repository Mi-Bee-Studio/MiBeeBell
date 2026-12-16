//go:build !linux && !windows && !darwin_tray

package desktop

import "errors"

// ErrTrayUnsupported: the default darwin build stays CGO_ENABLED=0 (hard
// release constraint in .goreleaser.yml) and fyne-io/systray's macOS
// backend requires cgo — so this build ships without a tray. The
// tray-capable darwin variant is `-tags darwin_tray` (needs a native mac
// build; see the CI darwin jobs). The server runs exactly as before in
// both cases (issue #62).
var ErrTrayUnsupported = errors.New("desktop: tray not supported in this build (CGO-free darwin; use a -tags darwin_tray build)")

// trayImplemented: no systray implementation in this build.
const trayImplemented = false

// RunTray is the no-op stub for platforms without a tray implementation.
func RunTray(TrayConfig) (func(), error) {
	return nil, ErrTrayUnsupported
}

// SetupTray is the no-op stub matching the systray package's API surface.
func SetupTray(TrayConfig) (func(), func(), error) {
	return nil, nil, ErrTrayUnsupported
}
