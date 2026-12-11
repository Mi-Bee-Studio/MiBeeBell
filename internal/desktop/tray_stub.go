//go:build !linux && !windows

package desktop

import "errors"

// ErrTrayUnsupported: darwin (and any other GOOS) ships CGO_ENABLED=0
// binaries and fyne-io/systray's macOS backend requires cgo — so there is
// no tray implementation for this build. The server runs exactly as before
// (issue #62 defers the macOS tray until a purego path or a cgo darwin
// variant is decided).
var ErrTrayUnsupported = errors.New("desktop: tray not supported in this build (CGO-free darwin)")

// RunTray is the no-op stub for platforms without a tray implementation.
func RunTray(TrayConfig) (func(), error) {
	return nil, ErrTrayUnsupported
}
