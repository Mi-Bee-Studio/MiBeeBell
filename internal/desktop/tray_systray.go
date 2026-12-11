//go:build linux || windows

package desktop

import (
	"errors"
	"log/slog"

	"fyne.io/systray"
)

// RunTray shows the tray icon and builds the menu (non-blocking: the
// systray event loop runs on its own goroutine). The returned func removes
// the icon and must be called on shutdown (both paths: tray-initiated quit
// via OnQuit → serve cascade → trayStop, and external Ctrl+C → trayStop).
func RunTray(cfg TrayConfig) (func(), error) {
	if cfg.OnQuit == nil {
		return nil, errors.New("desktop: tray OnQuit hook is required")
	}
	if len(cfg.Icon) == 0 {
		return nil, errors.New("desktop: tray icon is empty")
	}
	// systray.Run blocks until Quit — run the loop on its own goroutine so
	// RunTray returns immediately and the serve path keeps its lifecycle.
	go systray.Run(func() {
		systray.SetIcon(cfg.Icon)
		systray.SetTooltip(cfg.Tooltip)

		mOpen := systray.AddMenuItem("Open web UI", cfg.UIURL)
		mData := systray.AddMenuItem("Open data folder", cfg.DataDir)
		mVer := systray.AddMenuItem("MiBeeBell "+cfg.Version, cfg.Tooltip)
		mVer.Disable()
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit", "Graceful shutdown")

		go func() {
			for range mOpen.ClickedCh {
				if err := OpenURL(cfg.UIURL); err != nil {
					slog.Warn("tray: open UI failed", "url", cfg.UIURL, "err", err)
				}
			}
		}()
		go func() {
			for range mData.ClickedCh {
				if err := OpenFolder(cfg.DataDir); err != nil {
					slog.Warn("tray: open folder failed", "dir", cfg.DataDir, "err", err)
				}
			}
		}()
		go func() {
			for range mQuit.ClickedCh {
				// graceful: cancels the serve context; the cascade calls
				// the returned stop func, which Quits the systray loop
				cfg.OnQuit()
			}
		}()
	}, nil)
	return func() { systray.Quit() }, nil
}
