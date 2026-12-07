package quota

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	ServiceName = "tokenbadger"
	ServiceFile = "tokenbadger.service"
)

// UnitOptions controls the generation of the systemd unit file.
type UnitOptions struct {
	ExecPath    string
	WorkingDir  string
	DbDir       string
	IntervalSec int
	UseYoloHost bool
}

// GenerateUnit produces the systemd --user service unit definition.
func GenerateUnit(execPath string, intervalSec int) string {
	return GenerateUnitWithOptions(UnitOptions{
		ExecPath:    execPath,
		IntervalSec: intervalSec,
		UseYoloHost: false,
	})
}

// GenerateUnitWithOptions produces the systemd --user service unit definition with custom options.
func GenerateUnitWithOptions(opts UnitOptions) string {
	execPath := opts.ExecPath
	if execPath == "" {
		execPath = "%h/.local/bin/tokenbadger"
	}
	intervalSec := opts.IntervalSec
	if intervalSec <= 0 {
		intervalSec = 30
	}

	workingDir := opts.WorkingDir
	if workingDir == "" {
		workingDir = "%h"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(workingDir, home+"/") {
		workingDir = "%h/" + strings.TrimPrefix(workingDir, home+"/")
	}
	if strings.HasPrefix(workingDir, "~/") {
		workingDir = "%h/" + strings.TrimPrefix(workingDir, "~/")
	}

	dbDir := opts.DbDir
	if dbDir == "" {
		dbDir = "%h/.local/share/tokenbadger"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(dbDir, home+"/") {
		dbDir = "%h/" + strings.TrimPrefix(dbDir, home+"/")
	}
	if strings.HasPrefix(dbDir, "~/") {
		dbDir = "%h/" + strings.TrimPrefix(dbDir, "~/")
	}

	execStart := fmt.Sprintf("%s quota watch --interval %d", execPath, intervalSec)
	if opts.UseYoloHost {
		execStart = fmt.Sprintf("/bin/sh -c 'if command -v yolo >/dev/null 2>&1; then exec yolo host --credentials-only --with-credentials all -- %s quota watch --interval %d; elif [ -x %%h/.local/bin/yolo ]; then exec %%h/.local/bin/yolo host --credentials-only --with-credentials all -- %s quota watch --interval %d; else exec %s quota watch --interval %d; fi'", execPath, intervalSec, execPath, intervalSec, execPath, intervalSec)
	}

	return fmt.Sprintf(`# %s.service
[Unit]
Description=Tokenbadger LLM Quota and Edge Tracker Daemon
After=network.target

[Service]
Type=simple
WorkingDirectory=%s
Environment="PATH=%%h/.local/bin:%%h/.cargo/bin:/usr/local/bin:/usr/bin:/bin"
Environment="TOKENBADGER_DB_DIR=%s"
EnvironmentFile=-%%h/.config/tokenbadger/env
ExecStart=%s
Restart=always
RestartSec=10
TimeoutStopSec=10
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=default.target
`, ServiceName, workingDir, dbDir, execStart)
}

// UserSystemdDir returns ~/.config/systemd/user.
func UserSystemdDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

// ServiceInstallResult reports the outcome of service installation.
type ServiceInstallResult struct {
	UnitPath    string
	HostScript  string
	SystemdLive bool
	Message     string
}

// InstallOptions controls service installation behavior.
type InstallOptions struct {
	ExecPath    string
	WorkingDir  string
	DbDir       string
	IntervalSec int
	Restart     bool
	UseYoloHost bool
}

// Install writes the unit file and attempts systemctl --user activation, restarting by default.
func Install(execPath string, intervalSec int) (*ServiceInstallResult, error) {
	return InstallWithOptions(InstallOptions{
		ExecPath:    execPath,
		IntervalSec: intervalSec,
		Restart:     true,
	})
}

// InstallWithOptions writes the unit file with explicit options.
func InstallWithOptions(opts InstallOptions) (*ServiceInstallResult, error) {
	execPath := opts.ExecPath
	if execPath == "" {
		curr, err := os.Executable()
		if err == nil && !strings.Contains(curr, "go-build") && !strings.Contains(curr, "/tmp") && !strings.HasPrefix(curr, "/workspace") {
			execPath = curr
		} else {
			execPath = "%h/.local/bin/tokenbadger"
		}
	}
	if strings.HasPrefix(execPath, "/workspace") {
		execPath = "%h/.local/bin/tokenbadger"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if strings.HasPrefix(execPath, home+"/") {
			execPath = "%h/" + strings.TrimPrefix(execPath, home+"/")
		}
	}
	if strings.HasPrefix(execPath, "~/") {
		execPath = "%h/" + strings.TrimPrefix(execPath, "~/")
	} else if !strings.HasPrefix(execPath, "%h") && execPath != "" {
		execPath, _ = filepath.Abs(execPath)
	}

	intervalSec := opts.IntervalSec
	if intervalSec <= 0 {
		intervalSec = 30
	}

	unitContent := GenerateUnitWithOptions(UnitOptions{
		ExecPath:    execPath,
		WorkingDir:  opts.WorkingDir,
		DbDir:       opts.DbDir,
		IntervalSec: intervalSec,
		UseYoloHost: opts.UseYoloHost,
	})

	res := &ServiceInstallResult{}

	// 1. Try local user systemd directory
	sysDir, err := UserSystemdDir()
	if err == nil {
		_ = os.MkdirAll(sysDir, 0755)
		target := filepath.Join(sysDir, ServiceFile)
		if writeErr := os.WriteFile(target, []byte(unitContent), 0644); writeErr == nil {
			res.UnitPath = target
		}
	}

	// 2. Also write unit file to durable directory for host access
	durableUnit := filepath.Join(DefaultDurableDir(), ServiceFile)
	_ = os.WriteFile(durableUnit, []byte(unitContent), 0644)
	if res.UnitPath == "" {
		res.UnitPath = durableUnit
	}

	// 3. Clean up legacy service if present
	if hasSystemd() {
		_ = exec.Command("systemctl", "--user", "stop", "llm-quota-watcher.service").Run()
		_ = exec.Command("systemctl", "--user", "disable", "llm-quota-watcher.service").Run()
	}
	if sysDir, err := UserSystemdDir(); err == nil {
		_ = os.Remove(filepath.Join(sysDir, "llm-quota-watcher.service"))
	}
	_ = os.Remove(filepath.Join(DefaultDurableDir(), "llm-quota-watcher.service"))

	if hasSystemd() {
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		_ = exec.Command("systemctl", "--user", "enable", ServiceFile).Run()
		action := "start"
		if opts.Restart {
			action = "restart"
		}
		cmd := exec.Command("systemctl", "--user", action, ServiceFile)
		if err := cmd.Run(); err == nil {
			res.SystemdLive = true
			res.Message = fmt.Sprintf("Service successfully installed, enabled, and %sed via systemctl --user", action)
			return res, nil
		}
	}

	// 4. In jail: create host helper script
	hostScriptPath := filepath.Join(DefaultDurableDir(), "install-quota-service-host.sh")
	scriptContent := fmt.Sprintf(`#!/usr/bin/env bash
# Run this on your host machine to install and restart the user service:
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
mkdir -p ~/.config/systemd/user ~/.local/bin
if [ -f "${SCRIPT_DIR}/tokenbadger" ]; then
    install -m 0755 "${SCRIPT_DIR}/tokenbadger" ~/.local/bin/tokenbadger
fi
rm -f ~/.local/bin/usage

# Clean up legacy llm-quota-watcher service if present
systemctl --user stop llm-quota-watcher.service 2>/dev/null || true
systemctl --user disable llm-quota-watcher.service 2>/dev/null || true
rm -f ~/.config/systemd/user/llm-quota-watcher.service

cp -f "${SCRIPT_DIR}/%s" ~/.config/systemd/user/%s
systemctl --user daemon-reload
systemctl --user enable --now %s
systemctl --user restart %s
systemctl --user status %s --no-pager
`, ServiceFile, ServiceFile, ServiceFile, ServiceFile, ServiceFile)

	_ = os.WriteFile(hostScriptPath, []byte(scriptContent), 0755)
	res.HostScript = hostScriptPath
	res.Message = fmt.Sprintf("Systemd not active in container. Unit created at %s.\nTo enable and restart on host, run:\n  bash %s", res.UnitPath, hostScriptPath)

	return res, nil
}

// Restart reloads systemd units and restarts the user service.
func Restart() (string, error) {
	if !hasSystemd() {
		return fmt.Sprintf("systemd user bus not active in container; run on host:\n  systemctl --user restart %s", ServiceName), nil
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	out, err := exec.Command("systemctl", "--user", "restart", ServiceFile).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("failed to restart service: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("Restarted %s service via systemctl --user", ServiceName), nil
}

// Start enables and starts the user service.
func Start() (string, error) {
	if !hasSystemd() {
		return fmt.Sprintf("systemd user bus not active in container; run on host:\n  systemctl --user start %s", ServiceName), nil
	}
	_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	out, err := exec.Command("systemctl", "--user", "start", ServiceFile).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("failed to start service: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("Started %s service via systemctl --user", ServiceName), nil
}

// Stop stops the user service.
func Stop() (string, error) {
	if !hasSystemd() {
		return fmt.Sprintf("systemd user bus not active in container; run on host:\n  systemctl --user stop %s", ServiceName), nil
	}
	out, err := exec.Command("systemctl", "--user", "stop", ServiceFile).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("failed to stop service: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return fmt.Sprintf("Stopped %s service via systemctl --user", ServiceName), nil
}

// Uninstall stops, disables, and removes the user service unit.
func Uninstall() (string, error) {
	var msgs []string

	if hasSystemd() {
		_ = exec.Command("systemctl", "--user", "stop", ServiceFile).Run()
		_ = exec.Command("systemctl", "--user", "disable", ServiceFile).Run()
		_ = exec.Command("systemctl", "--user", "stop", "llm-quota-watcher.service").Run()
		_ = exec.Command("systemctl", "--user", "disable", "llm-quota-watcher.service").Run()
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		msgs = append(msgs, "Service stopped and disabled via systemctl --user")
	}

	if sysDir, err := UserSystemdDir(); err == nil {
		target := filepath.Join(sysDir, ServiceFile)
		if err := os.Remove(target); err == nil {
			msgs = append(msgs, fmt.Sprintf("Removed unit file at %s", target))
		}
		legacyTarget := filepath.Join(sysDir, "llm-quota-watcher.service")
		if err := os.Remove(legacyTarget); err == nil {
			msgs = append(msgs, fmt.Sprintf("Removed legacy unit file at %s", legacyTarget))
		}
	}

	durableUnit := filepath.Join(DefaultDurableDir(), ServiceFile)
	_ = os.Remove(durableUnit)
	_ = os.Remove(filepath.Join(DefaultDurableDir(), "llm-quota-watcher.service"))

	if len(msgs) == 0 {
		return "No installed service found to uninstall", nil
	}
	return strings.Join(msgs, "\n"), nil
}

// Status inspects the current user service state.
func Status() (string, error) {
	if !hasSystemd() {
		unitPath := filepath.Join(DefaultDurableDir(), ServiceFile)
		if _, err := os.Stat(unitPath); err == nil {
			return fmt.Sprintf("Unit file exists at %s (container environment; check host status with: systemctl --user status %s)", unitPath, ServiceName), nil
		}
		return "Service unit not installed", nil
	}

	out, err := exec.Command("systemctl", "--user", "status", ServiceFile, "--no-pager").CombinedOutput()
	if err != nil && len(out) == 0 {
		return "", err
	}
	return string(out), nil
}

// HasSystemd returns true if systemd user bus is available.
func HasSystemd() bool {
	return hasSystemd()
}

func hasSystemd() bool {
	// Inside containers, systemd user manager is intentionally absent
	if os.Getenv("container") != "" || os.Getenv("CONTAINER") != "" || os.Getenv("YOLO_VERSION") != "" {
		return false
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	// Check if user bus responds. 'is-system-running' exits 1 on "degraded", so inspect output
	out, err := exec.Command("systemctl", "--user", "is-system-running").Output()
	if err == nil {
		return true
	}
	state := strings.TrimSpace(string(out))
	if state == "running" || state == "degraded" || state == "starting" || state == "maintenance" {
		return true
	}
	// Fallback probe: see if user manager responds to show-environment
	return exec.Command("systemctl", "--user", "show-environment").Run() == nil
}
