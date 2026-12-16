// Package desktop holds the desktop-integration surface: the system tray
// (#62) and the Windows service wrapper (#63). Everything portable lives
// here; OS-specific implementations are in build-tagged files:
//
//	tray_systray.go   (linux || windows || darwin_tray) — systray menu;
//	    CGO-free on linux/windows, darwin needs `-tags darwin_tray` + cgo
//	tray_stub.go      (!linux && !windows && !darwin_tray) — no tray
//	    (default darwin build keeps the CGO_ENABLED=0 release constraint)
//	service_windows.go (windows)           — SCM wrapper + install/uninstall
//	service_other.go   (!windows)          — "only supported on Windows" stubs
package desktop

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// indirection for tests (pure DefaultDataDirIn is the tested form)
var (
	osGetenv  = os.Getenv
	osHomeDir = os.UserHomeDir
)

// TrayConfig is everything RunTray needs to build the menu (shared by the
// systray implementation and the darwin stub).
type TrayConfig struct {
	Icon    []byte // ICO on Windows, PNG elsewhere (TrayIcon())
	Tooltip string // "MiBeeBell vX — http://…" (shown on hover)
	UIURL   string // "Open web UI" target
	DataDir string // "Open data folder" target
	Version string
	OnQuit  func() // graceful shutdown hook — cancels the serve context
}

// TrayOptions is the input to ShouldRunTray; fields mirror what the caller
// knows at startup so the decision itself stays pure and testable.
type TrayOptions struct {
	OS          string // runtime.GOOS
	ServiceMode bool   // running under the Windows SCM — the tray must not own the process lifecycle
	NoTray      bool   // explicit -no-tray override
	TrayCapable bool   // this build ships a tray implementation (TraySupported())
}

// ShouldRunTray decides whether the process should show a tray icon.
// Windows interactive sessions always do; Linux desktops are detected via
// the session env (DISPLAY / WAYLAND_DISPLAY / DBUS_SESSION_BUS_ADDRESS);
// darwin only when the build carries a tray implementation (the
// `-tags darwin_tray` cgo variant — plain CGO-free darwin builds have none).
func ShouldRunTray(getenv func(string) string, o TrayOptions) bool {
	if o.NoTray || o.ServiceMode {
		return false
	}
	switch o.OS {
	case "windows":
		return true
	case "linux":
		for _, k := range []string{"DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS"} {
			if getenv(k) != "" {
				return true
			}
		}
		return false
	case "darwin":
		return o.TrayCapable
	default:
		return false
	}
}

// TraySupported reports whether this build ships a tray implementation
// (build-tag dependent: false in CGO-free darwin builds, true everywhere
// the systray file compiles).
func TraySupported() bool { return trayImplemented }

// UIBaseURL resolves the URL the tray's "Open web UI" item should open:
// an explicit server.base_url wins, otherwise the listen address is turned
// into a browsable http URL (wildcard hosts map to 127.0.0.1).
func UIBaseURL(listen, baseURL string) string {
	if b := strings.TrimRight(strings.TrimSpace(baseURL), "/"); b != "" {
		return b
	}
	l := strings.TrimSpace(listen)
	if l == "" {
		return "http://127.0.0.1"
	}
	host, port, err := net.SplitHostPort(l)
	if err != nil {
		// no port (or already a URL-ish string) — hand it back untouched
		return l
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]" // bare IPv6 needs brackets in a URL
	}
	return "http://" + host + ":" + port
}

// DefaultDataDirIn is the pure form of DefaultDataDir (goos/getenv/home are
// parameters so tests can cover every branch on any platform).
func DefaultDataDirIn(goos string, getenv func(string) string, home string) string {
	switch goos {
	case "windows":
		p := getenv("ProgramData")
		if p == "" {
			p = `C:\ProgramData`
		}
		return filepath.Join(p, "mibee-bell")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "mibee-bell")
	default:
		base := getenv("XDG_DATA_HOME")
		if base == "" {
			base = filepath.Join(home, ".local", "share")
		}
		return filepath.Join(base, "mibee-bell")
	}
}

// DefaultDataDir is the per-user/app data directory used by the Windows
// service registration (config + SQLite live here; uninstall never deletes
// it — same guarantee as the deb/rpm scriptlets).
func DefaultDataDir() string {
	home, _ := osHomeDir()
	return DefaultDataDirIn(runtime.GOOS, osGetenv, home)
}

// hooks: the SCM stop request (Windows service mode) must reach the server's
// signal-context shutdown cascade, which lives in cmd/mibee-bell. The serve
// path registers its stop() here; service_windows.go invokes it. Portable
// no-op everywhere else.
var serviceStopHook func()

// RegisterServiceStop wires a shutdown function to the service stop request.
func RegisterServiceStop(f func()) { serviceStopHook = f }

// InvokeServiceStop fires the registered hook (nil-safe).
func InvokeServiceStop() {
	if serviceStopHook != nil {
		serviceStopHook()
	}
}

// buildOpenCmd returns the OS command that opens a URL or a folder in the
// desktop's default handler (pure — tests assert the command shape).
// CommandContext with Background (noctx): the opener must NOT be cancelled
// or killed when Bell exits — a launched browser outlives the server by
// design; there is deliberately no timeout.
// G204: the variable arguments are the operator's own listen/base_url config
// and the app's data dir — the whole point of this helper; no external input
// flows in beyond what the operator already controls.
func buildOpenCmd(goos string, url, folder string) *exec.Cmd {
	ctx := context.Background() // detached on purpose — see above
	if folder != "" {
		switch goos {
		case "windows":
			return exec.CommandContext(ctx, "explorer", folder) // #nosec G204 -- deliberate: see above
		case "darwin":
			return exec.CommandContext(ctx, "open", folder) // #nosec G204 -- deliberate: see above
		default:
			return exec.CommandContext(ctx, "xdg-open", folder) // #nosec G204 -- deliberate: see above
		}
	}
	switch goos {
	case "windows":
		return exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url) // #nosec G204 -- deliberate: see above
	case "darwin":
		return exec.CommandContext(ctx, "open", url) // #nosec G204 -- deliberate: see above
	default:
		return exec.CommandContext(ctx, "xdg-open", url) // #nosec G204 -- deliberate: see above
	}
}

// OpenURL opens the web UI in the default browser. Best-effort: failures
// leave the user with the URL in the tooltip, never break the server.
func OpenURL(url string) error {
	c := buildOpenCmd(runtime.GOOS, url, "")
	if c == nil {
		return errors.New("desktop: no opener for this OS")
	}
	return c.Start()
}

// OpenFolder opens the data directory in the platform file manager.
func OpenFolder(path string) error {
	c := buildOpenCmd(runtime.GOOS, "", path)
	if c == nil {
		return errors.New("desktop: no opener for this OS")
	}
	return c.Start()
}
