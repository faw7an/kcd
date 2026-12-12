// Package doctor performs runtime dependency and configuration checks.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/bethropolis/kcd/internal/bluetooth"
	"github.com/bethropolis/kcd/internal/config"
	"github.com/bethropolis/kcd/internal/protocol"
)

// Check is the result of a single diagnostic check.
type Check struct {
	Name     string
	Detail   string // shown on failure
	Pass     bool
	Optional bool
}

// Run performs all checks against configPath and returns their results in order.
func Run(configPath string) []Check {
	checks := []Check{}

	// daemon running
	daemonCheck := checkDaemon()
	checks = append(checks, daemonCheck)

	checks = append(checks, desktopDependencyChecks(runtime.GOOS, os.Getenv("WAYLAND_DISPLAY") != "", configuredSFTPBackend(configPath), exec.LookPath)...)

	// port 1716/udp open (discovery port is always 1716)
	checks = append(checks, checkUDPPort(daemonCheck.Pass, protocol.DefaultDiscoveryPort))

	// port <tcp_port>/tcp open
	tcpPort := configuredTCPPort(configPath)
	checks = append(checks, checkTCPPort(daemonCheck.Pass, tcpPort))

	// config file readable
	checks = append(checks, checkConfigFile(configPath))

	// cert file exists
	checks = append(checks, checkCertFile(configPath))

	// optional Bluetooth transport
	checks = append(checks, checkBluetooth(configPath))

	return checks
}

func desktopDependencyChecks(goos string, wayland bool, sftpBackend string, lookPath func(string) (string, error)) []Check {
	check := func(name, bin, hint string, optional bool) Check {
		_, err := lookPath(bin)
		return Check{Name: name, Detail: hint, Pass: err == nil, Optional: optional}
	}
	checkAny := func(name, hint string, optional bool, bins ...string) Check {
		for _, bin := range bins {
			if _, err := lookPath(bin); err == nil {
				return Check{Name: name, Pass: true, Optional: optional}
			}
		}
		return Check{Name: name, Detail: hint, Optional: optional}
	}
	if goos == "darwin" {
		checks := []Check{
			check("osascript", "osascript", "macOS scripting support is unavailable", false),
			check("pbcopy", "pbcopy", "clipboard tools are unavailable", false),
			check("pbpaste", "pbpaste", "clipboard tools are unavailable", false),
			check("afplay", "afplay", "macOS audio playback is unavailable", false),
		}
		if sftpBackend == "sshfs" {
			checks = append(checks, check("sshfs (SFTP)", "sshfs", "install a macFUSE-compatible sshfs and macFUSE", true))
		}
		return checks
	}
	checks := []Check{
		check("notify-send", "notify-send", "install libnotify-bin", false),
		checkAny("wl-copy / xclip", "install wl-clipboard (Wayland) or xclip (X11)", false, "wl-copy", "xclip"),
		check("sshfs", "sshfs", "install sshfs", false),
		checkAny("ydotool / xdotool", "install ydotool (Wayland) or xdotool (X11)", false, "ydotool", "xdotool"),
	}
	if wayland {
		checks = append(checks, check("wtype", "wtype", "install wtype for Wayland keyboard input", false))
	}
	return checks
}

func configuredSFTPBackend(configPath string) string {
	cfg, err := config.Load(configPath)
	if err != nil || cfg.SFTP.Backend == "" {
		return "auto"
	}
	return cfg.SFTP.Backend
}

// configuredTCPPort returns tcp_port from the selected config, falling back
// to the protocol default when the config is missing or unset.
func configuredTCPPort(configPath string) int {
	cfg, err := config.Load(configPath)
	if err != nil || cfg.TCPPort == 0 {
		return protocol.DefaultTCPPort
	}
	return cfg.TCPPort
}

// Doctor probe budgets: the socket dial gets 1s, the whole probe 2s.
const (
	doctorDialTimeout  = 1 * time.Second
	doctorProbeTimeout = 2 * time.Second
)

func checkDaemon() Check {
	socketPath := config.DefaultSocketPath()
	dialer := net.Dialer{Timeout: doctorDialTimeout}
	ctx, cancel := context.WithTimeout(context.Background(), doctorProbeTimeout)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err == nil {
		conn.Close()
		return Check{Name: "daemon running", Pass: true}
	}
	return Check{Name: "daemon running", Detail: "daemon not reachable at " + socketPath, Pass: false}
}

func checkUDPPort(daemonRunning bool, port int) Check {
	name := fmt.Sprintf("port %d/udp open", port)
	if daemonRunning {
		return Check{Name: name, Pass: true}
	}
	var lc net.ListenConfig
	l, err := lc.ListenPacket(context.Background(), "udp", fmt.Sprintf(":%d", port))
	if err != nil {
		return Check{Name: name, Detail: "port is blocked or in use: " + err.Error(), Pass: false}
	}
	l.Close()
	return Check{Name: name, Pass: true}
}

func checkTCPPort(daemonRunning bool, port int) Check {
	name := fmt.Sprintf("port %d/tcp open", port)
	if daemonRunning {
		return Check{Name: name, Pass: true}
	}
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return Check{Name: name, Detail: "port is blocked or in use: " + err.Error(), Pass: false}
	}
	l.Close()
	return Check{Name: name, Pass: true}
}

func checkConfigFile(path string) Check {
	if _, err := os.Stat(path); err == nil {
		return Check{Name: "config file readable", Pass: true}
	}
	return Check{
		Name:   "config file readable",
		Detail: "not found at " + path + " (using defaults); run `kcd config init` to create it, or `kcd bluetooth enable` to also enable Bluetooth",
		Pass:   false,
	}
}

func checkCertFile(configPath string) Check {
	cfg, err := config.Load(configPath)
	if err != nil {
		return Check{Name: "cert file exists", Detail: "could not load config: " + err.Error(), Pass: false}
	}
	if _, err := os.Stat(cfg.CertFile); err == nil {
		return Check{Name: "cert file exists", Pass: true}
	}
	return Check{Name: "cert file exists", Detail: "not found at " + cfg.CertFile + " (will be generated on first daemon start)", Pass: false}
}

func checkBluetooth(configPath string) Check {
	return checkBluetoothPath(configPath, bluetooth.Backend(), bluetooth.ProbeStatus)
}

func checkBluetoothPath(configPath, backend string, probe func(context.Context, string) (bluetooth.Status, error)) Check {
	cfg, err := config.Load(configPath)
	if err != nil {
		return Check{Name: "Bluetooth (" + backend + ")", Detail: "could not load config: " + err.Error(), Pass: false}
	}
	return checkBluetoothConfig(cfg, backend, probe)
}

func checkBluetoothConfig(cfg *config.Config, backend string, probe func(context.Context, string) (bluetooth.Status, error)) Check {
	name := "Bluetooth (" + backend + ")"
	if !cfg.Bluetooth.Enabled {
		return Check{Name: name, Detail: "disabled in config", Pass: true}
	}
	// Opening the platform backend and listing bonded devices needs more than
	// the daemon-dial budget; bound it separately so doctor still cannot hang.
	ctx, cancel := context.WithTimeout(context.Background(), bluetoothProbeTimeout)
	defer cancel()
	status, err := probe(ctx, cfg.Bluetooth.Adapter)
	if err != nil {
		// Unsupported is an expected state (for example a platform without a
		// backend) and must never render as a passing check: a successful probe
		// is not evidence that the radio path works on this machine.
		if errors.Is(err, bluetooth.ErrUnsupported) {
			return Check{Name: name, Detail: err.Error(), Pass: false, Optional: true}
		}
		return Check{Name: name, Detail: bluetoothProbeFailureDetail(backend, err), Pass: false}
	}
	detail := bluetoothStatusDetail(backend, status)
	if !status.PowerOn {
		return Check{Name: name, Detail: detail, Pass: false}
	}
	return Check{Name: name, Detail: detail, Pass: true}
}

// bluetoothProbeTimeout bounds the standalone platform-backend probe.
const bluetoothProbeTimeout = 5 * time.Second

// bluetoothStatusDetail reports measured controller power and the OS-bonded
// device count. A doctor process cannot read the daemon's in-process status,
// so this is the only power/count evidence available to `kcd doctor`.
func bluetoothStatusDetail(backend string, status bluetooth.Status) string {
	power := "powered off"
	if status.PowerOn {
		power = "powered on"
	}
	paired := 0
	for _, device := range status.Devices {
		if device.Paired {
			paired++
		}
	}
	detail := fmt.Sprintf("controller %s; %d paired device(s)", power, paired)
	if backend == "IOBluetooth" {
		detail += "; macOS Bluetooth is outgoing-only and incoming SDP publication is not verified"
	}
	return detail
}

// bluetoothProbeFailureDetail keeps the underlying cause but names the macOS
// permission remedy when the failure mentions permission: no typed permission
// error exists in the probe path, so this is display text only, never control
// flow, and other failures keep their exact error text.
func bluetoothProbeFailureDetail(backend string, err error) string {
	detail := err.Error()
	if backend == "IOBluetooth" && strings.Contains(strings.ToLower(detail), "permission") {
		detail += "; grant Bluetooth permission to kcd in System Settings > Privacy & Security > Bluetooth, then retry"
	}
	return detail
}
