package desktop

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slashNorm normalizes a path so assertions are host-separator independent
// (filepath.Join uses the host separator regardless of the goos parameter).
func slashNorm(p string) string { return strings.ReplaceAll(p, "\\", "/") }

// cmdBase resolves what binary an exec.Cmd will run, ignoring the host's
// absolute LookPath resolution and the Windows ".exe" suffix.
func cmdBase(c *exec.Cmd) string {
	return strings.TrimSuffix(filepath.Base(c.Path), ".exe")
}

func TestShouldRunTray(t *testing.T) {
	yes := func(kv map[string]string) func(string) string {
		return func(k string) string { return kv[k] }
	}
	tests := []struct {
		name string
		opts TrayOptions
		env  map[string]string
		want bool
	}{
		{"windows interactive", TrayOptions{OS: "windows"}, nil, true},
		{"windows -no-tray wins", TrayOptions{OS: "windows", NoTray: true}, nil, false},
		{"windows service mode never owns the tray", TrayOptions{OS: "windows", ServiceMode: true}, nil, false},
		{"linux desktop X11", TrayOptions{OS: "linux"}, map[string]string{"DISPLAY": ":0"}, true},
		{"linux desktop wayland", TrayOptions{OS: "linux"}, map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true},
		{"linux desktop dbus only", TrayOptions{OS: "linux"}, map[string]string{"DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1000/bus"}, true},
		{"linux headless (ssh/systemd)", TrayOptions{OS: "linux"}, nil, false},
		{"linux headless -no-tray", TrayOptions{OS: "linux", NoTray: true}, map[string]string{"DISPLAY": ":0"}, false},
		{"darwin CGO-free build ships no tray", TrayOptions{OS: "darwin"}, map[string]string{"DISPLAY": ":0"}, false},
		{"darwin tray-capable build (-tags darwin_tray)", TrayOptions{OS: "darwin", TrayCapable: true}, nil, true},
		{"darwin tray-capable but -no-tray wins", TrayOptions{OS: "darwin", TrayCapable: true, NoTray: true}, nil, false},
		{"unknown os conservative", TrayOptions{OS: "plan9"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ShouldRunTray(yes(tt.env), tt.opts))
		})
	}
}

func TestUIBaseURL(t *testing.T) {
	tests := []struct {
		name            string
		listen, baseURL string
		want            string
	}{
		{"base_url wins over listen", ":9080", "https://bell.example.com/", "https://bell.example.com"},
		{"base_url trimmed", ":9080", " http://x.example.com ", "http://x.example.com"},
		{"wildcard port only", ":9080", "", "http://127.0.0.1:9080"},
		{"wildcard host", "0.0.0.0:9080", "", "http://127.0.0.1:9080"},
		{"ipv6 wildcard", "[::]:9080", "", "http://127.0.0.1:9080"},
		{"specific ipv4 kept", "192.0.2.10:9080", "", "http://192.0.2.10:9080"},
		{"localhost kept", "localhost:9080", "", "http://localhost:9080"},
		{"empty listen", "", "", "http://127.0.0.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, UIBaseURL(tt.listen, tt.baseURL))
		})
	}
}

func TestDefaultDataDirIn(t *testing.T) {
	getenv := func(kv map[string]string) func(string) string {
		return func(k string) string { return kv[k] }
	}
	tests := []struct {
		name         string
		goos         string
		env          map[string]string
		home         string
		wantContains []string
	}{
		{"windows ProgramData", "windows", map[string]string{"ProgramData": `D:\AppData`}, "", []string{`D:\AppData`, "mibee-bell"}},
		{"windows fallback", "windows", nil, "", []string{"ProgramData", "mibee-bell"}},
		{"darwin support dir", "darwin", nil, `/Users/bell`, []string{"/Users/bell", "Library", "Application Support", "mibee-bell"}},
		{"linux xdg", "linux", map[string]string{"XDG_DATA_HOME": "/var/lib/bell"}, "/home/bell", []string{"/var/lib/bell", "mibee-bell"}},
		{"linux home fallback", "linux", nil, "/home/bell", []string{"/home/bell", ".local", "share", "mibee-bell"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := slashNorm(DefaultDataDirIn(tt.goos, getenv(tt.env), tt.home))
			for _, part := range tt.wantContains {
				assert.Contains(t, got, slashNorm(part))
			}
		})
	}
}

func TestBuildOpenCmd(t *testing.T) {
	// url open
	if c := buildOpenCmd("windows", "http://127.0.0.1:9080", ""); c == nil || c.Path == "" {
		t.Fatal("windows OpenURL command missing")
	} else {
		assert.Contains(t, c.Args, "http://127.0.0.1:9080")
		assert.Equal(t, "rundll32", cmdBase(c))
	}
	if c := buildOpenCmd("linux", "http://127.0.0.1:9080", ""); c == nil || cmdBase(c) != "xdg-open" {
		t.Fatal("linux OpenURL should use xdg-open")
	}
	if c := buildOpenCmd("darwin", "http://127.0.0.1:9080", ""); c == nil || cmdBase(c) != "open" {
		t.Fatal("darwin OpenURL should use open")
	}
	// folder open
	if c := buildOpenCmd("windows", "", `C:\ProgramData\mibee-bell`); c == nil || cmdBase(c) != "explorer" {
		t.Fatal("windows OpenFolder should use explorer")
	} else {
		assert.Contains(t, c.Args, `C:\ProgramData\mibee-bell`)
	}
	if c := buildOpenCmd("linux", "", "/var/lib/mibee-bell"); c == nil || cmdBase(c) != "xdg-open" {
		t.Fatal("linux OpenFolder should use xdg-open")
	}
}

func TestTrayIconPlatformFormats(t *testing.T) {
	// assets are embedded and non-empty in every build
	assert.NotEmpty(t, iconICO)
	assert.NotEmpty(t, iconPNG)
	// ICO magic (little-endian: reserved=0, type=1, count>=1)
	require.GreaterOrEqual(t, len(iconICO), 6)
	assert.Equal(t, []byte{0x00, 0x00, 0x01, 0x00}, iconICO[0:4])
	// PNG magic
	assert.Equal(t, []byte{0x89, 'P', 'N', 'G'}, iconPNG[0:4])
}

func TestServiceStopHook(t *testing.T) {
	// nil-safe invoke before registration
	InvokeServiceStop()

	called := 0
	RegisterServiceStop(func() { called++ })
	InvokeServiceStop()
	InvokeServiceStop()
	assert.Equal(t, 2, called, "hook fires once per invoke")
}
