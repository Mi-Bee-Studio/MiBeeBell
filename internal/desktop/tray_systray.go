//go:build linux || windows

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
	done := make(chan struct{})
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
		// light status poll: tooltip flips to "· unreachable" if the local
		// server stops answering (and back on recovery)
		client := &http.Client{Timeout: 5 * time.Second}
		go pollHealth(done, client, cfg.UIURL, cfg.Tooltip)
	}, nil)
	stop := func() {
		close(done)
		systray.Quit()
	}
	return stop, nil
}
