//go:build !windows

package desktop

import (
	"errors"
	"fmt"
	"os"
)

// IsServiceMode reports whether the process runs under the Windows SCM —
// always false off Windows (the guard that keeps `service run` portable).
func IsServiceMode() bool { return false }

// RunUnderSCM is unreachable on non-Windows (guarded by IsServiceMode).
func RunUnderSCM(_ func(args []string) int) int { return 1 }

// ErrServiceUnsupported is returned by ServiceCommand off Windows.
var ErrServiceUnsupported = errors.New("desktop: service subcommand is only supported on Windows")

// ServiceCommand prints the platform note and fails (systemd installs use
// deploy/install.sh or the deb/rpm packages instead).
func ServiceCommand(action string, _ []string) int {
	fmt.Fprintf(os.Stderr, "service %s: %v (on Linux use systemd: deploy/install.sh or the deb/rpm package)\n", action, ErrServiceUnsupported)
	return 1
}
