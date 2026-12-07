// Package deploy installs this application as a Linux systemd user service.
package deploy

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

	"github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

const UnitName = "tokenbadger-activity.service"

type Options struct {
	Profile       string
	QuotaDisabled bool
}

func quote(arg string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(arg) + `"`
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

func install(path string, mode os.FileMode, write func(io.Writer) error) error {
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

func generateUnit(binary string, options Options, yoloPath string) (string, error) {
	var args []string
	if yoloPath != "" {
		if strings.ContainsAny(yoloPath, "\x00\r\n") {
			return "", errors.New("invalid yolo path")
		}
		args = append(args, yoloPath, "host", "--credentials-only", "--with-credentials", "all", "--")
	}
	args = append(args, binary, "activity", "serve")
	if options.Profile != "" {
		resolved, err := discovery.ResolveProfile(options.Profile)
		if err != nil {
			return "", err
		}
		profile, err := filepath.Abs(resolved.Path)
		if err != nil {
			return "", err
		}
		if strings.ContainsAny(profile, "\x00\r\n") {
			return "", errors.New("invalid profile path")
		}
		args = append(args, "--profile", profile)
	}
	if options.QuotaDisabled {
		args = append(args, "--quota-disabled")
	}
	for i := range args {
		args[i] = quote(args[i])
	}
	return "[Unit]\nDescription=TokenBadger local usage and quota monitor\n\n[Service]\nType=exec\nExecStart=" + strings.Join(args, " ") + "\nWorkingDirectory=%h\nRestart=on-failure\nRestartSec=5\nUMask=0077\nStandardOutput=journal\nStandardError=journal\nSyslogIdentifier=tokenbadger\nUnsetEnvironment=TOKENBADGER_ACTIVITY_ROOT\n\n[Install]\nWantedBy=default.target\n", nil
}

func Run(ctx context.Context, options Options, out io.Writer) error {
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
	unitPath := filepath.Join(configHome, "systemd", "user", UnitName)
	if err = safeTarget(binary); err != nil {
		return err
	}
	if err = safeTarget(unitPath); err != nil {
		return err
	}
	unit, err := generateUnit(binary, options, resolveYolo(home))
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
		if err = install(binary, 0755, func(out io.Writer) error { _, e := io.Copy(out, f); return e }); err != nil {
			return err
		}
	}
	if err = install(unitPath, 0600, func(out io.Writer) error { _, e := io.WriteString(out, unit); return e }); err != nil {
		return err
	}
	for _, args := range [][]string{{"--user", "daemon-reload"}, {"--user", "enable", UnitName}, {"--user", "restart", UnitName}} {
		command := exec.CommandContext(ctx, manager, args...)
		command.Stdout = out
		command.Stderr = out
		if err = command.Run(); err != nil {
			return fmt.Errorf("systemctl %s failed; files are installed and retrying deploy is safe: %w", strings.Join(args, " "), err)
		}
	}
	_, err = fmt.Fprintf(out, "Installed %s\nInstalled %s\nEnabled and restarted %s (systemd user service).\nStatus: systemctl --user status %s\nLogs: journalctl --user -u %s\n", binary, unitPath, UnitName, UnitName, UnitName)
	return err
}
