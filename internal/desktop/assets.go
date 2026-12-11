package desktop

import (
	_ "embed"
	"runtime"
)

// Tray icons rasterized from web/public/favicon.svg (Material bell, amber
// gradient + cyan top dot) — see the generator history in the docs.
var (
	//go:embed assets/bell.ico
	iconICO []byte
	//go:embed assets/bell-48.png
	iconPNG []byte
)

// TrayIcon returns the icon bytes in the format the current platform's tray
// implementation expects: ICO on Windows, PNG elsewhere (the Linux DBus
// StatusNotifierItem host renders PNG).
func TrayIcon() []byte {
	if runtime.GOOS == "windows" {
		return iconICO
	}
	return iconPNG
}
