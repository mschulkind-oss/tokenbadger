// Architecture and invariants: docs/reference/yolo-host-capability-probe.md

package quota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

const (
	ServiceName            = "tokenbadger"
	ServiceFile            = "tokenbadger.service"
	yoloHostLaunchPathFast = "credentials-only fast path"
	yoloHostLaunchPathFull = "full host preparation"
)

var yoloProbeTimeout = 2 * time.Second

func isYoloFlagBeforeChar(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', ',', '[', '(', '|', '/', '\'', '"':
		return true
	default:
		return false
	}
}

func isYoloFlagAfterChar(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', ',', ']', ')', '|', '/', '\'', '"', '=', ':', '.', ';':
		return true
	default:
		return false
	}
}

func helpAdvertisesCredentialsOnly(output string) bool {
	const flag = "--credentials-only"
	for offset := 0; offset < len(output); {
		rel := strings.Index(output[offset:], flag)
		if rel < 0 {
			return false
		}
		idx := offset + rel
		after := idx + len(flag)
		beforeOK := idx == 0 || isYoloFlagBeforeChar(output[idx-1])
		afterOK := after == len(output) || isYoloFlagAfterChar(output[after])
		if beforeOK && afterOK {
			return true
		}
		offset = after
	}
	return false
}

func probeYoloHostCredentialsOnly(yoloPath string) (bool, string) {
	if yoloPath == "" {
		return false, yoloHostLaunchPathFull
	}
	ctx, cancel := context.WithTimeout(context.Background(), yoloProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, yoloPath, "host", "--help").CombinedOutput()
	if err != nil {
		return false, yoloHostLaunchPathFull
	}
	if helpAdvertisesCredentialsOnly(string(out)) {
		return true, yoloHostLaunchPathFast
	}
	return false, yoloHostLaunchPathFull
}

// UnitOptions controls the generation of the systemd unit file.
type UnitOptions struct {
	ExecPath    string
	WorkingDir  string
	DbDir       string
	IntervalSec int
	UseYoloHost bool
	// OpenAICodexGrant adds the explicit Yolo openai-codex capability, which
	// lets the service borrow the shared OpenAI subscription sign-in through
	// `yolo openai-auth token`. Opt-in: `all` alone does not grant it.
	OpenAICodexGrant bool
}

// GenerateUnit produces the systemd --user service unit definition.
func GenerateUnit(execPath string, intervalSec int) string {
	return GenerateUnitWithOptions(UnitOptions{
		ExecPath:    execPath,
		IntervalSec: intervalSec,
		UseYoloHost: true,
	})
}

// GenerateUnitWithOptions produces the systemd --user service unit definition with custom options.
func GenerateUnitWithOptions(opts UnitOptions) string {
	unit, _ := generateUnitWithLaunchPath(opts)
	return unit
}

func generateUnitWithLaunchPath(opts UnitOptions) (string, string) {
	execPath := opts.ExecPath
	if execPath == "" {
		execPath = "%h/.local/bin/tokenbadger"
	}
	intervalSec := opts.IntervalSec
	if intervalSec <= 0 {
		intervalSec = 120
	}

	home, homeErr := os.UserHomeDir()
	if homeErr != nil {
		home = ""
	}

	workingDir := opts.WorkingDir
	if workingDir == "" {
		workingDir = "%h"
	}
	if home != "" && strings.HasPrefix(workingDir, home+"/") {
		workingDir = "%h/" + strings.TrimPrefix(workingDir, home+"/")
	}
	if strings.HasPrefix(workingDir, "~/") {
		workingDir = "%h/" + strings.TrimPrefix(workingDir, "~/")
	}

	dbDir := opts.DbDir
	if dbDir == "" {
		dbDir = "%h/.local/share/tokenbadger"
	}
	if home != "" && strings.HasPrefix(dbDir, home+"/") {
		dbDir = "%h/" + strings.TrimPrefix(dbDir, home+"/")
	}
	if strings.HasPrefix(dbDir, "~/") {
		dbDir = "%h/" + strings.TrimPrefix(dbDir, "~/")
	}

	execPath = strings.Map(func(r rune) rune {
		if r == '\x00' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, execPath)
	quotedExec := quoteSystemdExecArg(execPath)
	execStart := fmt.Sprintf("%s quota watch --interval %d", quotedExec, intervalSec)
	var launchPath string
	var launchComment string
	if opts.UseYoloHost {
		supportsCredsOnly, mode := probeYoloHostCredentialsOnly(resolveYolo(home))
		launchPath = mode
		launchComment = fmt.Sprintf("# yolo host launch path: %s\n", mode)
		creds := "all"
		if opts.OpenAICodexGrant {
			creds = "all,openai-codex"
		}
		// systemd consumes $$ as a literal $, leaving shell expansion until
		// launch time so host-owned drop-ins can override generated defaults.
		credentialArg := `"$${TOKENBADGER_YOLO_GRANTS:-` + creds + `}"`
		yoloHostArgs := "--with-credentials " + credentialArg + " --"
		if supportsCredsOnly {
			yoloHostArgs = "--credentials-only " + yoloHostArgs
		}
		execStart = fmt.Sprintf(`/bin/sh -c 'if command -v yolo >/dev/null 2>&1; then exec yolo host %s "$1" quota watch --interval %d; elif [ -x %%h/.local/bin/yolo ]; then exec %%h/.local/bin/yolo host %s "$1" quota watch --interval %d; else exec "$1" quota watch --interval %d; fi' _ %s`, yoloHostArgs, intervalSec, yoloHostArgs, intervalSec, intervalSec, quotedExec)
	}

	return fmt.Sprintf(`# %s.service
%s[Unit]
Description=Tokenbadger LLM Quota and Edge Tracker Daemon
After=network.target

[Service]
Type=simple
Nice=15
CPUWeight=idle
Slice=batch.slice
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
`, ServiceName, launchComment, workingDir, dbDir, execStart), launchPath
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
	// OpenAICodexGrant: see UnitOptions.OpenAICodexGrant. Reinstalls preserve
	// an existing unit's explicit grant unless OpenAICodexGrantSet is true.
	OpenAICodexGrant    bool
	OpenAICodexGrantSet bool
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
		intervalSec = 120
	}

	// Inspect the installed unit before overwriting it. Never infer consent
	// from the current process environment or a staged unit from another host.
	sysDir, err := UserSystemdDir()
	codexGrant := opts.OpenAICodexGrant
	if opts.UseYoloHost && !codexGrant && !opts.OpenAICodexGrantSet && err == nil {
		existing, readErr := os.ReadFile(filepath.Join(sysDir, ServiceFile))
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return nil, fmt.Errorf("read installed quota service before preserving grants: %w", readErr)
		}
		codexGrant = unitHasCodexGrant(string(existing))
	}

	unitContent, launchPath := generateUnitWithLaunchPath(UnitOptions{
		ExecPath:         execPath,
		WorkingDir:       opts.WorkingDir,
		DbDir:            opts.DbDir,
		IntervalSec:      intervalSec,
		UseYoloHost:      opts.UseYoloHost,
		OpenAICodexGrant: codexGrant,
	})

	res := &ServiceInstallResult{}

	// 1. Try local user systemd directory
	if err == nil {
		_ = os.MkdirAll(sysDir, 0755)
		target := filepath.Join(sysDir, ServiceFile)
		if writeErr := os.WriteFile(target, []byte(unitContent), 0644); writeErr == nil {
			res.UnitPath = target
		}
	}

	// 2. Also write unit file to durable directory for host access
	durableDir := resolveDurableDir()
	if mkErr := os.MkdirAll(durableDir, 0755); mkErr != nil {
		return nil, fmt.Errorf("create durable dir %q: %w", durableDir, mkErr)
	}
	durableUnit := filepath.Join(durableDir, ServiceFile)
	if writeErr := os.WriteFile(durableUnit, []byte(unitContent), 0644); writeErr != nil {
		return nil, fmt.Errorf("write durable unit %q: %w", durableUnit, writeErr)
	}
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
	_ = os.Remove(filepath.Join(resolveDurableDir(), "llm-quota-watcher.service"))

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
			if launchPath != "" {
				res.Message += "\nyolo host launch path: " + launchPath
			}
			return res, nil
		}
	}

	// 4. In jail: create host helper script
	hostScriptPath := filepath.Join(resolveDurableDir(), "install-quota-service-host.sh")
	// Resolve consent on the destination host too; copying a jail-generated
	// unit directly would erase an opt-in that is only visible on that host.
	installArgs := fmt.Sprintf("--exec-path %s --working-dir %s --db-dir %s --interval %d --yolo-host=%t",
		quoteServiceArg(execPath), quoteServiceArg(opts.WorkingDir), quoteServiceArg(opts.DbDir), intervalSec, opts.UseYoloHost)
	if opts.OpenAICodexGrant || opts.OpenAICodexGrantSet {
		installArgs += fmt.Sprintf(" --openai-codex-grant=%t", opts.OpenAICodexGrant)
	}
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

~/.local/bin/tokenbadger quota service install %s
systemctl --user status %s --no-pager
`, installArgs, ServiceFile)

	if writeErr := os.WriteFile(hostScriptPath, []byte(scriptContent), 0755); writeErr != nil {
		return nil, fmt.Errorf("write host install script %q: %w", hostScriptPath, writeErr)
	}
	res.HostScript = hostScriptPath
	res.Message = fmt.Sprintf("Systemd not active in container. Unit created at %s.\nTo enable and restart on host, run:\n  bash %s", res.UnitPath, hostScriptPath)
	if launchPath != "" {
		res.Message += "\nyolo host launch path: " + launchPath
	}

	return res, nil
}

// unitHasCodexGrant recognizes an explicit credential-list entry in the
// installed service command, not a mention in a comment or environment value.
func unitHasCodexGrant(unit string) bool {
	inService := false
	granted := false
	for _, line := range strings.Split(unit, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inService = line == "[Service]"
		}
		if !inService || !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		command := strings.TrimSpace(strings.TrimPrefix(line, "ExecStart="))
		if command == "" {
			granted = false // systemd's empty assignment clears prior commands.
		}
		fields := strings.Fields(command)
		for i, field := range fields {
			var credentials string
			if field == "--with-credentials" && i+1 < len(fields) {
				credentials = fields[i+1]
			} else if strings.HasPrefix(field, "--with-credentials=") {
				credentials = strings.TrimPrefix(field, "--with-credentials=")
			}
			credentials = strings.Trim(credentials, "\"'")
			credentials = strings.TrimSuffix(strings.TrimPrefix(credentials, "$${TOKENBADGER_YOLO_GRANTS:-"), "}")
			for _, grant := range strings.Split(credentials, ",") {
				if grant == "openai-codex" {
					granted = true
				}
			}
		}
	}
	return granted
}

func quoteServiceArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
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

	durableUnit := filepath.Join(resolveDurableDir(), ServiceFile)
	_ = os.Remove(durableUnit)
	_ = os.Remove(filepath.Join(resolveDurableDir(), "llm-quota-watcher.service"))

	if len(msgs) == 0 {
		return "No installed service found to uninstall", nil
	}
	return strings.Join(msgs, "\n"), nil
}

// Status inspects the current user service state.
func Status() (string, error) {
	if !hasSystemd() {
		unitPath := filepath.Join(resolveDurableDir(), ServiceFile)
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

const ActivityUnitName = "tokenbadger-activity.service"

type ActivityDeployOptions struct {
	Profile       string
	QuotaDisabled bool
}

func systemdQuote(arg string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(arg) + `"`
}

func quoteSystemdExecArg(arg string) string {
	if arg == "%h" {
		return `"%h"`
	}
	if strings.HasPrefix(arg, "%h/") {
		return `"%h/` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(arg[3:]) + `"`
	}
	return systemdQuote(arg)
}

// User-owned group-writable directories are an explicit choice of the user
// installing the service, common with umask 002. Deployment is not private
// accounting storage: reject world write and another owner's group-write access.
func unsafeAncestorPermissions(mode os.FileMode, owner, user uint32) bool {
	return mode&os.ModeSticky == 0 && (mode.Perm()&0002 != 0 || mode.Perm()&0020 != 0 && owner != user)
}

// Reject links, unsafe writable ancestors, foreign targets and hardlinked targets.
// Deployment files are not cache files; executable permissions are deliberately public.
func safeTarget(path string) error {
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return errors.New("invalid installation path")
	}
	current := string(filepath.Separator)
	for _, part := range strings.Split(filepath.Clean(path), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("linked installation path %q rejected", current)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("installation ownership unavailable for %q", current)
		}
		if current == path {
			if !info.Mode().IsRegular() || stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 {
				return fmt.Errorf("unsafe installation target %q", current)
			}
		} else if !info.IsDir() || unsafeAncestorPermissions(info.Mode(), stat.Uid, uint32(os.Getuid())) {
			return fmt.Errorf("unsafe installation ancestor %q (mode %04o)", current, info.Mode().Perm())
		}
	}
	return nil
}

func installDeployFile(path string, mode os.FileMode, write func(io.Writer) error) error {
	if err := safeTarget(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tokenbadger-install-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(mode); err == nil {
		err = write(f)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = safeTarget(path); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func resolveYolo(home string) string {
	if path, err := exec.LookPath("yolo"); err == nil {
		return path
	}
	if home != "" {
		candidate := filepath.Join(home, ".local", "bin", "yolo")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return candidate
		}
	}
	return ""
}

func generateActivityUnit(binary string, options ActivityDeployOptions, yoloPath string) (string, error) {
	unit, _, err := generateActivityUnitWithLaunchPath(binary, options, yoloPath)
	return unit, err
}

func generateActivityUnitWithLaunchPath(binary string, options ActivityDeployOptions, yoloPath string) (string, string, error) {
	var args []string
	var launchPath string
	var launchComment string
	if yoloPath != "" {
		if strings.ContainsAny(yoloPath, "\x00\r\n") {
			return "", "", errors.New("invalid yolo path")
		}
		supportsCredsOnly, mode := probeYoloHostCredentialsOnly(yoloPath)
		launchPath = mode
		launchComment = "# yolo host launch path: " + mode + "\n"
		if supportsCredsOnly {
			args = append(args, yoloPath, "host", "--credentials-only", "--with-credentials", "all", "--")
		} else {
			args = append(args, yoloPath, "host", "--with-credentials", "all", "--")
		}
	}
	args = append(args, binary, "activity", "serve")
	if options.Profile != "" {
		resolved, err := config.ResolveProfile(options.Profile)
		if err != nil {
			return "", "", err
		}
		profile, err := filepath.Abs(resolved.Path)
		if err != nil {
			return "", "", err
		}
		if strings.ContainsAny(profile, "\x00\r\n") {
			return "", "", errors.New("invalid profile path")
		}
		args = append(args, "--profile", profile)
	}
	if options.QuotaDisabled {
		args = append(args, "--quota-disabled")
	}
	for i := range args {
		args[i] = systemdQuote(args[i])
	}
	return launchComment + "[Unit]\nDescription=TokenBadger local usage and quota monitor\n\n[Service]\nType=exec\nNice=15\nCPUWeight=idle\nSlice=batch.slice\nExecStart=" + strings.Join(args, " ") + "\nWorkingDirectory=%h\nRestart=on-failure\nRestartSec=5\nUMask=0077\nStandardOutput=journal\nStandardError=journal\nSyslogIdentifier=tokenbadger\nUnsetEnvironment=TOKENBADGER_ACTIVITY_ROOT\n\n[Install]\nWantedBy=default.target\n", launchPath, nil
}

func RunActivityDeploy(ctx context.Context, options ActivityDeployOptions, out io.Writer) error {
	if runtime.GOOS != "linux" {
		return errors.New("deploy requires Linux with a systemd user manager")
	}
	manager, err := exec.LookPath("systemctl")
	if err != nil {
		return errors.New("systemctl unavailable; run deploy on the Linux host, not inside the jail")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	configHome, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	binary := filepath.Join(home, ".local", "bin", "tokenbadger")
	unitPath := filepath.Join(configHome, "systemd", "user", ActivityUnitName)
	if err = safeTarget(binary); err != nil {
		return err
	}
	if err = safeTarget(unitPath); err != nil {
		return err
	}
	unit, launchPath, err := generateActivityUnitWithLaunchPath(binary, options, resolveYolo(home))
	if err != nil {
		return err
	}
	source, err := os.Executable()
	if err != nil {
		return err
	}
	if filepath.Clean(source) != filepath.Clean(binary) {
		f, e := os.Open(source)
		if e != nil {
			return e
		}
		defer f.Close()
		if err = installDeployFile(binary, 0755, func(out io.Writer) error { _, e := io.Copy(out, f); return e }); err != nil {
			return err
		}
	}
	if err = installDeployFile(unitPath, 0600, func(out io.Writer) error { _, e := io.WriteString(out, unit); return e }); err != nil {
		return err
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", ActivityUnitName}, {"--user", "restart", ActivityUnitName}} {
		command := exec.CommandContext(ctx, manager, args...)
		command.Stdout = out
		command.Stderr = out
		if err = command.Run(); err != nil {
			return fmt.Errorf("systemctl %s failed; files are installed and retrying deploy is safe: %w", strings.Join(args, " "), err)
		}
	}
	if launchPath != "" {
		_, err = fmt.Fprintf(out, "Installed %s\nInstalled %s\nEnabled and restarted %s (systemd user service).\nyolo host launch path: %s\nStatus: systemctl --user status %s\nLogs: journalctl --user -u %s\n", binary, unitPath, ActivityUnitName, launchPath, ActivityUnitName, ActivityUnitName)
		return err
	}
	_, err = fmt.Fprintf(out, "Installed %s\nInstalled %s\nEnabled and restarted %s (systemd user service).\nStatus: systemctl --user status %s\nLogs: journalctl --user -u %s\n", binary, unitPath, ActivityUnitName, ActivityUnitName, ActivityUnitName)
	return err
}
