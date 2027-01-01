package quota

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedUnitHostGrantPolicy(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		for _, tc := range []struct {
			name   string
			legacy bool
			policy string
			want   string
		}{
			{name: "unopted", want: "all"},
			{name: "legacy opt-in", legacy: true, want: "all,openai-codex"},
			{name: "host opt-in", policy: "all,openai-codex", want: "all,openai-codex"},
			{name: "host opt-out wins", legacy: true, policy: "all", want: "all"},
			{name: "single argument", policy: "all,openai-codex marker", want: "all,openai-codex marker"},
		} {
			t.Run(tc.name+map[bool]string{false: "/PATH", true: "/home fallback"}[fallback], func(t *testing.T) {
				home := t.TempDir()
				bin := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("PATH", bin)
				t.Setenv("TOKENBADGER_YOLO_GRANTS", tc.policy)
				yolo := `if [ "$2" = "--help" ]; then echo --credentials-only; exit 0; fi
printf '%s\n' "$@" > "$HOME/launch-args"
`
				writeFakeYolo(t, bin, yolo)
				unit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", UseYoloHost: true, OpenAICodexGrant: tc.legacy})
				if fallback {
					if err := os.MkdirAll(filepath.Join(home, ".local/bin"), 0755); err != nil {
						t.Fatal(err)
					}
					data, err := os.ReadFile(filepath.Join(bin, "yolo"))
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(home, ".local/bin/yolo"), data, 0755); err != nil {
						t.Fatal(err)
					}
					t.Setenv("PATH", t.TempDir())
				}
				var shell, execArg string
				for _, line := range strings.Split(unit, "\n") {
					if strings.HasPrefix(line, "ExecStart=/bin/sh -c '") {
						rest := strings.TrimPrefix(line, "ExecStart=/bin/sh -c '")
						if idx := strings.LastIndex(rest, "' _ "); idx >= 0 {
							shell = rest[:idx]
							execArg = strings.Trim(rest[idx+len("' _ "):], `"`)
						} else {
							shell = strings.TrimSuffix(rest, "'")
						}
					}
				}
				if shell == "" {
					t.Fatal("missing launcher")
				}
				// systemd turns $$ into a literal $ before invoking the shell.
				shell = strings.ReplaceAll(shell, "$$", "$")
				shell = strings.ReplaceAll(shell, "%h", home)
				execArg = strings.ReplaceAll(execArg, "%h", home)
				cmdArgs := []string{"-c", shell}
				if execArg != "" {
					cmdArgs = append(cmdArgs, "_", execArg)
				}
				if out, err := exec.Command("/bin/sh", cmdArgs...).CombinedOutput(); err != nil {
					t.Fatalf("launcher: %v: %s", err, out)
				}
				data, err := os.ReadFile(filepath.Join(home, "launch-args"))
				if err != nil {
					t.Fatal(err)
				}
				args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
				if len(args) != 10 || args[2] != "--with-credentials" || args[3] != tc.want || args[4] != "--" {
					t.Fatalf("launcher arguments = %#v, want grant %q as one argument", args, tc.want)
				}
			})
		}
	}
}

func TestInstallNeverRewritesHostGrantDropIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(home, ".config/systemd/user/tokenbadger.service.d")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "50-host-grants.conf")
	policy := "[Service]\nEnvironment=TOKENBADGER_YOLO_GRANTS=all,openai-codex\n"
	if err := os.WriteFile(path, []byte(policy), 0600); err != nil {
		t.Fatal(err)
	}
	for _, opts := range []InstallOptions{{UseYoloHost: true}, {UseYoloHost: true, OpenAICodexGrantSet: true}} {
		if _, err := InstallWithOptions(opts); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != policy {
			t.Fatal("host policy rewritten")
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatal("host policy permissions changed")
		}
	}
}
