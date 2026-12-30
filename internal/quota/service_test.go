package quota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGenerateUnit(t *testing.T) {
	binDir := t.TempDir()
	writeFakeYolo(t, binDir, `echo "  --credentials-only  fast path"`)
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())

	unit := GenerateUnit("%h/.local/bin/tokenbadger", 30)

	if !strings.Contains(unit, "WorkingDirectory=") {
		t.Errorf("expected WorkingDirectory line in unit:\n%s", unit)
	}
	if !strings.Contains(unit, "Environment=\"TOKENBADGER_DB_DIR=%h/.local/share/tokenbadger\"") {
		t.Errorf("expected standard TOKENBADGER_DB_DIR line in unit:\n%s", unit)
	}
	if strings.Contains(unit, "YOLO_DURABLE_DIR") {
		t.Errorf("unit should not contain YOLO_DURABLE_DIR:\n%s", unit)
	}
	if !strings.Contains(unit, "Environment=\"PATH=%h/.local/bin:%h/.cargo/bin:/usr/local/bin:/usr/bin:/bin\"") {
		t.Errorf("expected PATH environment line in unit:\n%s", unit)
	}
	if strings.Contains(unit, "local.env") {
		t.Errorf("unit should not contain local.env:\n%s", unit)
	}
	if !strings.Contains(unit, "EnvironmentFile=-%h/.config/tokenbadger/env") {
		t.Errorf("expected tokenbadger EnvironmentFile directive in unit:\n%s", unit)
	}
	if !strings.Contains(unit, `yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}" -- "$1" quota watch --interval 30`) {
		t.Errorf("expected yolo host credentials-only ExecStart line in unit:\n%s", unit)
	}
	if !strings.Contains(unit, `else exec "$1" quota watch --interval 30; fi' _ "%h/.local/bin/tokenbadger"`) {
		t.Errorf("expected direct fallback ExecStart in unit:\n%s", unit)
	}
}

func TestGenerateUnitWithOptions_UseYoloHost(t *testing.T) {
	binDir := t.TempDir()
	writeFakeYolo(t, binDir, `echo "  --credentials-only  fast path"`)
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())

	unit := GenerateUnitWithOptions(UnitOptions{
		ExecPath:    "%h/.local/bin/tokenbadger",
		IntervalSec: 15,
		UseYoloHost: true,
	})

	if strings.Contains(unit, "local.env") {
		t.Errorf("unit should not contain local.env directive:\n%s", unit)
	}
	if !strings.Contains(unit, "EnvironmentFile=-%h/.config/tokenbadger/env") {
		t.Errorf("expected tokenbadger EnvironmentFile directive in unit:\n%s", unit)
	}
	if !strings.Contains(unit, `yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}" --`) {
		t.Errorf("expected yolo host wrapper in ExecStart:\n%s", unit)
	}
	if !strings.Contains(unit, `%h/.local/bin/yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}" --`) {
		t.Errorf("expected fallback yolo host wrapper in ExecStart:\n%s", unit)
	}
	if !strings.Contains(unit, "--interval 15") {
		t.Errorf("expected interval 15 in ExecStart:\n%s", unit)
	}
}

func TestInstallWithOptions(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
	binDir := t.TempDir()
	writeFakeYolo(t, binDir, `echo "  --credentials-only  fast path"`)
	t.Setenv("PATH", binDir)

	res, err := InstallWithOptions(InstallOptions{
		ExecPath:    filepath.Join(tmpDir, "tokenbadger"),
		IntervalSec: 20,
		Restart:     false,
		UseYoloHost: true,
	})
	if err != nil {
		t.Fatalf("InstallWithOptions failed: %v", err)
	}

	if res.UnitPath == "" {
		t.Fatalf("expected UnitPath to be set")
	}

	data, err := os.ReadFile(res.UnitPath)
	if err != nil {
		t.Fatalf("failed reading unit at %s: %v", res.UnitPath, err)
	}

	content := string(data)
	if !strings.Contains(content, `yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all}" --`) {
		t.Errorf("expected yolo host in unit content:\n%s", content)
	}
	if !strings.Contains(content, "# yolo host launch path: credentials-only fast path") {
		t.Errorf("expected launch path comment in unit content:\n%s", content)
	}
	if !strings.Contains(res.Message, "yolo host launch path: credentials-only fast path") {
		t.Errorf("expected launch path in install message:\n%s", res.Message)
	}
	if strings.Contains(content, "local.env") {
		t.Errorf("unit should not contain local.env:\n%s", content)
	}
	if !strings.Contains(content, "EnvironmentFile=-%h/.config/tokenbadger/env") {
		t.Errorf("expected tokenbadger env in unit content:\n%s", content)
	}
	if !strings.Contains(content, "WorkingDirectory=") {
		t.Errorf("expected WorkingDirectory in unit content:\n%s", content)
	}
	if !strings.Contains(content, "Environment=\"TOKENBADGER_DB_DIR=") {
		t.Errorf("expected TOKENBADGER_DB_DIR in unit content:\n%s", content)
	}
	if strings.Contains(content, "YOLO_DURABLE_DIR") {
		t.Errorf("unit should not contain YOLO_DURABLE_DIR:\n%s", content)
	}
}

func writeFakeYolo(t *testing.T, dir, script string) string {
	t.Helper()
	p := filepath.Join(dir, "yolo")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestYoloHostCapabilityProbeAndSharedDecision(t *testing.T) {
	t.Run("help parser rejects substring lookalikes", func(t *testing.T) {
		for _, tc := range []struct {
			out  string
			want bool
		}{
			{"  --credentials-only   fast path\n", true},
			{"usage: yolo host [--credentials-only] [--with-credentials all]\n", true},
			{"  -c, --credentials-only=bool\n", true},
			{"  --credentials-only-extra\n", false},
			{"  --no-credentials-only\n", false},
			{"  --with-credentials all\n", false},
			{"", false},
		} {
			if got := helpAdvertisesCredentialsOnly(tc.out); got != tc.want {
				t.Errorf("helpAdvertisesCredentialsOnly(%q) = %v, want %v", tc.out, got, tc.want)
			}
		}
	})

	t.Run("both units share fast path when advertised", func(t *testing.T) {
		binDir := t.TempDir()
		yoloPath := writeFakeYolo(t, binDir, `echo "  --credentials-only  forward credentials only"`)
		t.Setenv("PATH", binDir)
		t.Setenv("HOME", t.TempDir())

		qUnit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: true})
		aUnit, err := generateActivityUnit("/usr/local/bin/tokenbadger", ActivityDeployOptions{}, yoloPath)
		if err != nil {
			t.Fatal(err)
		}
		for name, unit := range map[string]string{"quota": qUnit, "activity": aUnit} {
			if !strings.Contains(unit, "--credentials-only") {
				t.Errorf("%s unit missing --credentials-only:\n%s", name, unit)
			}
			if !strings.Contains(unit, "# yolo host launch path: credentials-only fast path") {
				t.Errorf("%s unit missing fast-path comment:\n%s", name, unit)
			}
			for _, directive := range []string{"Nice=15", "CPUWeight=idle", "Slice=batch.slice"} {
				if !strings.Contains(unit, directive) {
					t.Errorf("%s unit missing %s:\n%s", name, directive, unit)
				}
			}
		}
	})

	t.Run("both units fall back to full host preparation when flag absent or probe fails", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{"flag absent", `echo "  --with-credentials all"`},
			{"non-zero exit", `echo "--credentials-only" >&2; exit 1`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir := t.TempDir()
				yoloPath := writeFakeYolo(t, binDir, tc.script)
				t.Setenv("PATH", binDir)
				t.Setenv("HOME", t.TempDir())

				qUnit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: true})
				aUnit, err := generateActivityUnit("/usr/local/bin/tokenbadger", ActivityDeployOptions{}, yoloPath)
				if err != nil {
					t.Fatal(err)
				}
				for name, unit := range map[string]string{"quota": qUnit, "activity": aUnit} {
					if strings.Contains(unit, "--credentials-only") {
						t.Errorf("%s unit unexpectedly emitted --credentials-only:\n%s", name, unit)
					}
					if !strings.Contains(unit, "--with-credentials") {
						t.Errorf("%s unit missing --with-credentials:\n%s", name, unit)
					}
					if !strings.Contains(unit, "# yolo host launch path: full host preparation") {
						t.Errorf("%s unit missing fallback comment:\n%s", name, unit)
					}
				}
			})
		}
	})

	t.Run("stderr with exit 0 enables fast path", func(t *testing.T) {
		binDir := t.TempDir()
		yoloPath := writeFakeYolo(t, binDir, `echo "  --credentials-only  fast path" >&2`)
		ok, mode := probeYoloHostCredentialsOnly(yoloPath)
		if !ok || mode != yoloHostLaunchPathFast {
			t.Fatalf("probeYoloHostCredentialsOnly() = (%v, %q), want (true, %q)", ok, mode, yoloHostLaunchPathFast)
		}
	})

	t.Run("timeout falls back to full host preparation", func(t *testing.T) {
		origTimeout := yoloProbeTimeout
		yoloProbeTimeout = 50 * time.Millisecond
		defer func() { yoloProbeTimeout = origTimeout }()

		binDir := t.TempDir()
		yoloPath := writeFakeYolo(t, binDir, `sleep 1; echo "  --credentials-only"`)
		ok, mode := probeYoloHostCredentialsOnly(yoloPath)
		if ok || mode != yoloHostLaunchPathFull {
			t.Fatalf("probeYoloHostCredentialsOnly() on timeout = (%v, %q), want (false, %q)", ok, mode, yoloHostLaunchPathFull)
		}
	})

	t.Run("absent yolo falls back to full host preparation for quota unit", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("HOME", t.TempDir())

		unit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: true})
		if strings.Contains(unit, "--credentials-only") {
			t.Errorf("expected no --credentials-only when yolo is absent:\n%s", unit)
		}
		if !strings.Contains(unit, "# yolo host launch path: full host preparation") {
			t.Errorf("expected full host preparation comment when yolo is absent:\n%s", unit)
		}
	})

	t.Run("UseYoloHost false omits yolo comment and launch path message", func(t *testing.T) {
		tmpDir := t.TempDir()
		t.Setenv("HOME", tmpDir)
		t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
		binDir := t.TempDir()
		writeFakeYolo(t, binDir, `echo "  --credentials-only"`)
		t.Setenv("PATH", binDir)

		unit := GenerateUnitWithOptions(UnitOptions{ExecPath: "/usr/local/bin/tokenbadger", IntervalSec: 30, UseYoloHost: false})
		if strings.Contains(unit, "yolo") {
			t.Errorf("expected no yolo text when UseYoloHost is false:\n%s", unit)
		}

		res, err := InstallWithOptions(InstallOptions{
			ExecPath:    filepath.Join(tmpDir, "tokenbadger"),
			IntervalSec: 20,
			Restart:     false,
			UseYoloHost: false,
		})
		if err != nil {
			t.Fatalf("InstallWithOptions failed: %v", err)
		}
		if strings.Contains(res.Message, "yolo host launch path:") {
			t.Errorf("expected no launch path line in message when UseYoloHost is false:\n%s", res.Message)
		}
	})
}

// The Yolo OpenAI subscription grant is opt-in: `all` keeps its static-key
// meaning, and naming openai-codex adds the renewable access capability.
func TestGenerateUnit_OpenAICodexGrantIsOptIn(t *testing.T) {
	binDir := t.TempDir()
	writeFakeYolo(t, binDir, `echo "  --credentials-only  fast path"`)
	t.Setenv("PATH", binDir)
	t.Setenv("HOME", t.TempDir())

	def := GenerateUnitWithOptions(UnitOptions{ExecPath: "%h/.local/bin/tokenbadger", IntervalSec: 120, UseYoloHost: true})
	if strings.Contains(def, "openai-codex") {
		t.Fatalf("default unit must not request the OpenAI grant:\n%s", def)
	}
	on := GenerateUnitWithOptions(UnitOptions{ExecPath: "%h/.local/bin/tokenbadger", IntervalSec: 120, UseYoloHost: true, OpenAICodexGrant: true})
	for _, want := range []string{
		`yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all,openai-codex}" --`,
		`%h/.local/bin/yolo host --credentials-only --with-credentials "$${TOKENBADGER_YOLO_GRANTS:-all,openai-codex}" --`,
	} {
		if !strings.Contains(on, want) {
			t.Fatalf("opt-in unit missing %q:\n%s", want, on)
		}
	}
}

func TestGenerateUnit_LowPriorityScheduling(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name string
		unit string
	}{
		{
			name: "GenerateUnit",
			unit: GenerateUnit("%h/.local/bin/tokenbadger", 120),
		},
		{
			name: "GenerateUnitWithOptions_Direct",
			unit: GenerateUnitWithOptions(UnitOptions{ExecPath: "%h/.local/bin/tokenbadger", IntervalSec: 120, UseYoloHost: false}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(tc.unit, "\nNice=15\n") {
				t.Errorf("expected Nice=15 in %s:\n%s", tc.name, tc.unit)
			}
			if !strings.Contains(tc.unit, "\nCPUWeight=idle\n") {
				t.Errorf("expected CPUWeight=idle in %s:\n%s", tc.name, tc.unit)
			}
			if !strings.Contains(tc.unit, "\nSlice=batch.slice\n") {
				t.Errorf("expected Slice=batch.slice in %s:\n%s", tc.name, tc.unit)
			}
		})
	}
}
