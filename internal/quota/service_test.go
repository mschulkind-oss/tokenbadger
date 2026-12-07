package quota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateUnit(t *testing.T) {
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
	if !strings.Contains(unit, "yolo host --credentials-only --with-credentials all -- %h/.local/bin/tokenbadger quota watch --interval 30") {
		t.Errorf("expected yolo host credentials-only ExecStart line in unit:\n%s", unit)
	}
	if !strings.Contains(unit, "else exec %h/.local/bin/tokenbadger quota watch --interval 30; fi") {
		t.Errorf("expected direct fallback ExecStart in unit:\n%s", unit)
	}
}

func TestGenerateUnitWithOptions_UseYoloHost(t *testing.T) {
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
	if !strings.Contains(unit, "yolo host --credentials-only --with-credentials all --") {
		t.Errorf("expected yolo host wrapper in ExecStart:\n%s", unit)
	}
	if !strings.Contains(unit, "%h/.local/bin/yolo host --credentials-only --with-credentials all --") {
		t.Errorf("expected fallback yolo host wrapper in ExecStart:\n%s", unit)
	}
	if !strings.Contains(unit, "--interval 15") {
		t.Errorf("expected interval 15 in ExecStart:\n%s", unit)
	}
}

func TestInstallWithOptions(t *testing.T) {
	tmpDir := t.TempDir()
	origHome := os.Getenv("HOME")
	t.Setenv("HOME", tmpDir)
	defer os.Setenv("HOME", origHome)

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
	if !strings.Contains(content, "yolo host --credentials-only --with-credentials all --") {
		t.Errorf("expected yolo host in unit content:\n%s", content)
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
