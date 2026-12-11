package activitycli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDeployFailureIsVisibleAndMissingManagerWritesNothing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd user deploy is Linux-only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("PATH", home)
	if err := run(context.Background(), []string{"deploy"}); err == nil || !strings.Contains(err.Error(), "systemctl unavailable") {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(err) {
		t.Fatal("missing manager created deployment", err)
	}
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte("#!/bin/sh\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"deploy"}); err == nil || !strings.Contains(err.Error(), "daemon-reload failed") {
		t.Fatal("manager failure hidden", err)
	}
}

func TestDeployCommandInstallsAndRestartsUserService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd user deploy is Linux-only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	bin := filepath.Join(home, "tools")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(home, "systemctl.calls")
	fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$DEPLOY_TEST_CALLS\"\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(fake), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("DEPLOY_TEST_CALLS", calls)
	for i := 0; i < 2; i++ {
		if err := run(context.Background(), []string{"deploy"}); err != nil {
			t.Fatal(err)
		}
	}
	installed := filepath.Join(home, ".local", "bin", "tokenbadger")
	info, err := os.Stat(installed)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatal("missing executable", err)
	}
	data, err := os.ReadFile(filepath.Join(home, "config", "systemd", "user", "tokenbadger-activity.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{installed, "serve", "Restart=on-failure", "StandardError=journal", "UMask=0077", "WantedBy=default.target"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %s in %s", want, data)
		}
	}
	data, err = os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	want := "--user daemon-reload\n--user enable tokenbadger-activity.service\n--user restart tokenbadger-activity.service\n"
	if string(data) != want+want {
		t.Fatalf("unexpected systemctl calls: %s", data)
	}
}
