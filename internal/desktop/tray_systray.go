//go:build linux || windows || darwin_tray

package desktop

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"fyne.io/systray"
)

// healthPollInterval: the tray's light status poll (#62 — tooltip shows the
// live state). Deliberately slow: this is a desktop convenience, not
// monitoring (the channel health checks are the real watcher).
const healthPollInterval = 30 * time.Second

// trayImplemented: this build carries the systray implementation
// (mirrored by the stub for CGO-free darwin builds).
const trayImplemented = true

// TrayTooltip renders the tooltip for the running / unreachable states.
func TrayTooltip(base string, healthy bool) string {
	if healthy {
		return base + " · running"
	}
	return base + " · unreachable"
}

// probeHealth does one GET /healthz against the local UI.
func probeHealth(client *http.Client, uiURL string) bool {
	req, err := http.NewRequestWithContext(
		context.Background(), http.MethodGet, strings.TrimRight(uiURL, "/")+"/healthz", nil) // #nosec G107 -- the operator's own listen/base_url
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	return resp.StatusCode == http.StatusOK
}

// pollHealth updates the tooltip on a light ticker until done is closed.
func pollHealth(done <-chan struct{}, client *http.Client, uiURL, tooltipBase string) {
	ticker := time.NewTicker(healthPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			systray.SetTooltip(TrayTooltip(tooltipBase, probeHealth(client, uiURL)))
		}
	}
}

// validateTrayConfig checks the shared SetupTray / RunTray inputs.
func validateTrayConfig(cfg TrayConfig) error {
	if cfg.OnQuit == nil {
		return errors.New("desktop: tray OnQuit hook is required")
	}
	if len(cfg.Icon) == 0 {
		return errors.New("desktop: tray icon is empty")
	}
	return nil
}

// trayOnReady builds the menu once the icon is up (shared by both run
// modes). done is closed by the run mode's stop func to end the poll.
func trayOnReady(cfg TrayConfig, done chan struct{}) func() {
	return func() {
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
		// light status poll: tooltip flips to "· unreachable" if the local
		// server stops answering (and back on recovery)
		client := &http.Client{Timeout: 5 * time.Second}
		go pollHealth(done, client, cfg.UIURL, cfg.Tooltip)
	}
}

// SetupTray validates the config and returns the two halves of a tray
// lifecycle WITHOUT running the loop: stop (the trayStop contract — close
// the poll channel and Quit the loop; safe from any goroutine, systray
// proxies to the loop thread) and run (which BLOCKS in the systray loop
// until stop/Quit — the caller picks the goroutine: any one on
// Windows/Linux, main.main only on darwin, where NSApplication demands
// the process's main thread (#62)).
func SetupTray(cfg TrayConfig) (stop func(), run func(), err error) {
	if err := validateTrayConfig(cfg); err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	stop = func() {
		close(done)
		systray.Quit()
	}
	run = func() {
		systray.Run(trayOnReady(cfg, done), nil)
	}
	return stop, run, nil
}

// RunTray shows the tray icon and builds the menu (non-blocking: the
// systray event loop runs on its own goroutine — fine on Windows/Linux,
// which have no main-thread constraint). The returned func removes the
// icon and must be called on shutdown (both paths: tray-initiated quit
// via OnQuit → serve cascade → trayStop, and external Ctrl+C → trayStop).
// darwin callers must use SetupTray and run() on main.main instead.
func RunTray(cfg TrayConfig) (func(), error) {
	stop, run, err := SetupTray(cfg)
	if err != nil {
		return nil, err
	}
	go run()
	return stop, nil
}
