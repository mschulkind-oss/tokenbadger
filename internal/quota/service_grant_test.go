package quota

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostHelperResolvesGrantOnDestination(t *testing.T) {
	home := t.TempDir()
	durable := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_DB_DIR", durable)
	t.Setenv("PATH", t.TempDir())
	bin := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	// The host installer must delegate to the host binary, which can read
	// the actual host unit, rather than overwrite it with the staged unit.
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/args\"\n"
	if err := os.WriteFile(filepath.Join(bin, "tokenbadger"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []struct {
		set, grant bool
		flag       string
	}{
		{flag: ""}, {grant: true, flag: "--openai-codex-grant=true\n"}, {set: true, flag: "--openai-codex-grant=false\n"},
	} {
		res, err := InstallWithOptions(InstallOptions{ExecPath: "%h/.local/bin/tokenbadger", WorkingDir: "/path/with ' quotes", UseYoloHost: true, OpenAICodexGrant: choice.grant, OpenAICodexGrantSet: choice.set})
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/bash", res.HostScript)
		cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("helper: %v: %s", err, out)
		}
		data, err := os.ReadFile(filepath.Join(home, "args"))
		if err != nil {
			t.Fatal(err)
		}
		args := string(data)
		if !strings.HasPrefix(args, "quota\nservice\ninstall\n") || !strings.Contains(args, "/path/with ' quotes\n") {
			t.Fatalf("unexpected arguments: %s", args)
		}
		if choice.flag == "" && strings.Contains(args, "--openai-codex-grant") || choice.flag != "" && !strings.Contains(args, choice.flag) {
			t.Fatalf("grant choice not forwarded: %s", args)
		}
	}
}

func TestInstallPreservesCodexGrant(t *testing.T) {
	for _, tc := range []struct {
		name               string
		existing           string
		want               bool
		grant, set, direct bool
	}{
		{name: "new host"},
		{name: "explicit opt-in", grant: true, want: true},
		{name: "explicit opt-out", existing: "[Service]\nExecStart=yolo host --with-credentials all,openai-codex -- tokenbadger quota watch\n", set: true},
		{name: "direct install", existing: "[Service]\nExecStart=yolo host --with-credentials all,openai-codex -- tokenbadger quota watch\n", direct: true},
		{name: "unopted host", existing: "[Service]\nExecStart=yolo host --with-credentials all -- tokenbadger quota watch\n"},
		{name: "opted host", existing: "[Service]\nExecStart=yolo host --with-credentials all,openai-codex -- tokenbadger quota watch\n", want: true},
		{name: "equals form", existing: "[Service]\nExecStart=yolo host --with-credentials='all,openai-codex' -- tokenbadger quota watch\n", want: true},
		{name: "comment is not consent", existing: "# --with-credentials all,openai-codex\n[Service]\nExecStart=tokenbadger quota watch\n"},
		{name: "similar grant is not consent", existing: "[Service]\nExecStart=yolo host --with-credentials all,openai-codex-extra -- tokenbadger quota watch\n"},
		{name: "cleared command is not consent", existing: "[Service]\nExecStart=yolo host --with-credentials all,openai-codex -- tokenbadger quota watch\nExecStart=\nExecStart=tokenbadger quota watch\n"},
		{name: "environment is not consent", existing: "[Service]\nEnvironment=\"FLAGS=--with-credentials all,openai-codex\"\nExecStart=tokenbadger quota watch\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			t.Setenv("YOLO_OPENAI_ACCESS_SOCKET", "/not-consent")
			dir := filepath.Join(home, ".config/systemd/user")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if tc.existing != "" {
				if err := os.WriteFile(filepath.Join(dir, ServiceFile), []byte(tc.existing), 0644); err != nil {
					t.Fatal(err)
				}
			}
			// Repeat to cover both initial install and idempotent reinstall/deploy.
			for i := 0; i < 2; i++ {
				res, err := InstallWithOptions(InstallOptions{ExecPath: "/usr/local/bin/tokenbadger", UseYoloHost: !tc.direct, OpenAICodexGrant: tc.grant, OpenAICodexGrantSet: tc.set})
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(res.UnitPath)
				if err != nil {
					t.Fatal(err)
				}
				if got := unitHasCodexGrant(string(data)); got != tc.want {
					t.Fatalf("install %d: grant = %v, want %v", i, got, tc.want)
				}
			}
		})
	}
}
