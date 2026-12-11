//go:build windows

package desktop

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"
)

// ServiceName is the Windows service registration name.
const ServiceName = "mibee-bell"

// IsServiceMode reports whether this process was started by the Service
// Control Manager (`mibee-bell service run` under the SCM).
func IsServiceMode() bool {
	is, err := svc.IsWindowsService()
	return err == nil && is
}

// RunUnderSCM serves under the Service Control Manager: the SCM start
// request invokes start (the server's serve path), the stop request fires
// the registered shutdown hook (RegisterServiceStop), and the process only
// exits once the server has fully drained.
func RunUnderSCM(start func(args []string) int) int {
	err := svc.Run(ServiceName, &scmService{start: start})
	if err != nil {
		_ = logEvent(eventlog.Error, "service run failed: "+err.Error())
		return 1
	}
	return 0
}

type scmService struct {
	start func(args []string) int
}

func (s *scmService) Execute(args []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const accepts = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending, WaitHint: 15000}

	// args are the CreateService arguments: [exePath, service, run, --config, …]
	if len(args) > 3 {
		args = args[3:]
	} else {
		args = nil
	}
	done := make(chan int, 1)
	go func() { done <- s.start(args) }()
	changes <- svc.Status{State: svc.Running, Accepts: accepts}

	for {
		select {
		case code := <-done:
			// serve exited on its own (config error, port conflict, …)
			reportExit(code)
			changes <- svc.Status{State: svc.Stopped}
			return false, uint32(code)
		case c := <-r:
			switch c.Cmd {
			case svc.Interrogate:
				changes <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				changes <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				// the serve path registered its stop() via RegisterServiceStop
				InvokeServiceStop()
				select {
				case code := <-done:
					reportExit(code)
					changes <- svc.Status{State: svc.Stopped}
					return false, uint32(code)
				case <-time.After(30 * time.Second):
					// graceful drain exceeded its budget — SCM will kill us
					reportExit(1)
					changes <- svc.Status{State: svc.Stopped}
					return false, 1
				}
			default:
			}
		}
	}
}

// reportExit writes the service lifecycle outcome to the Application event
// log (best-effort: a missing source just means no entry).
func reportExit(code int) {
	if code == 0 {
		_ = logEvent(eventlog.Info, "MiBeeBell stopped cleanly")
		return
	}
	_ = logEvent(eventlog.Error, fmt.Sprintf("MiBeeBell server exited with code %d", code))
}

func logEvent(kind uint16, msg string) error {
	elog, err := eventlog.Open(ServiceName)
	if err != nil {
		return err
	}
	defer elog.Close()
	switch kind {
	case eventlog.Error:
		return elog.Error(2, msg)
	case eventlog.Warning:
		return elog.Warning(2, msg)
	default:
		return elog.Info(1, msg)
	}
}

// ServiceCommand implements `mibee-bell service install|uninstall|start|stop`
// (the SCM-only `run` action is routed by cmd/mibee-bell). Uninstall never
// touches the data directory — same guarantee as the deb/rpm scriptlets.
func ServiceCommand(action string, rest []string) int {
	fs := flag.NewFlagSet("service "+action, flag.ExitOnError)
	configPath := fs.String("config", "", "config file to register (install only; default "+DefaultDataDir()+"/config.yaml)")
	_ = fs.Parse(rest)

	m, err := mgr.Connect()
	if err != nil {
		fmt.Fprintf(os.Stderr, "service %s: cannot connect to SCM (admin rights required): %v\n", action, err)
		return 1
	}
	defer m.Disconnect()

	switch action {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "service install: %v\n", err)
			return 1
		}
		cfgPath := *configPath
		if cfgPath == "" {
			cfgPath = filepath.Join(DefaultDataDir(), "config.yaml")
		}
		if dir := filepath.Dir(cfgPath); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "service install: create data dir: %v\n", err)
				return 1
			}
		}
		// event source for the lifecycle entries reportExit writes; tolerate
		// the "already exists" error from a previous install
		_ = eventlog.InstallAsEventCreate(ServiceName, eventlog.Error|eventlog.Warning|eventlog.Info)
		s, err := m.OpenService(ServiceName)
		if err == nil {
			defer s.Close()
			fmt.Fprintf(os.Stderr, "service install: %q is already installed (uninstall first to re-register)\n", ServiceName)
			return 1
		}
		s, err = m.CreateService(ServiceName, exe, mgr.Config{
			StartType:   mgr.StartAutomatic,
			DisplayName: "MiBeeBell",
			Description: "MiBeeBell alert hub (self-hosted notification center). Config: " + cfgPath,
		}, "service", "run", "--config", cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "service install: %v\n", err)
			return 1
		}
		defer s.Close()
		// crash policy: restart after a minute, three tries per day
		_ = s.SetRecoveryActions([]mgr.RecoveryAction{
			{Type: mgr.ServiceRestart, Delay: time.Minute},
			{Type: mgr.ServiceRestart, Delay: time.Minute},
			{Type: mgr.ServiceRestart, Delay: time.Minute},
		}, 86400)
		fmt.Printf("installed service %q (autostart)\n  binary: %s\n  config: %s\nstart it with: mibee-bell service start (or reboot)\n",
			ServiceName, exe, cfgPath)
		return 0

	case "uninstall":
		s, err := m.OpenService(ServiceName)
		if err != nil {
			fmt.Printf("service %q is not installed\n", ServiceName)
			return 0
		}
		defer s.Close()
		stopAndWait(s, 10*time.Second) // best-effort
		if err := s.Delete(); err != nil {
			fmt.Fprintf(os.Stderr, "service uninstall: %v\n", err)
			return 1
		}
		fmt.Printf("service %q removed — data under %s is untouched\n", ServiceName, DefaultDataDir())
		return 0

	case "start":
		s, err := m.OpenService(ServiceName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "service start: %q is not installed (run: mibee-bell service install)\n", ServiceName)
			return 1
		}
		defer s.Close()
		if err := s.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "service start: %v\n", err)
			return 1
		}
		fmt.Printf("service %q started\n", ServiceName)
		return 0

	case "stop":
		s, err := m.OpenService(ServiceName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "service stop: %q is not installed\n", ServiceName)
			return 1
		}
		defer s.Close()
		if !stopAndWait(s, 15*time.Second) {
			fmt.Fprintf(os.Stderr, "service stop: did not reach STOPPED state in time\n")
			return 1
		}
		fmt.Printf("service %q stopped\n", ServiceName)
		return 0

	default:
		fmt.Fprintf(os.Stderr, "unknown service action %q (want install|uninstall|start|stop)\n", action)
		return 2
	}
}

// stopAndWait sends a stop request and polls until Stopped (or the deadline).
func stopAndWait(s *mgr.Service, wait time.Duration) bool {
	status, err := s.Query()
	if err != nil {
		return false
	}
	if status.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil {
			return false
		}
	}
	deadline := time.Now().Add(wait)
	for {
		status, err = s.Query()
		if err != nil || status.State == svc.Stopped {
			return err == nil
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(300 * time.Millisecond)
	}
}
