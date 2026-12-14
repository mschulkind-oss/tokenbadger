package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuotaServiceInstallCodexGrantChoice(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"preserve", nil, true},
		{"remove", []string{"--openai-codex-grant=false"}, false},
		{"enable", []string{"--openai-codex-grant"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("TOKENBADGER_DB_DIR", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			dir := filepath.Join(home, ".config/systemd/user")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "tokenbadger.service")
			if err := os.WriteFile(path, []byte("[Service]\nExecStart=yolo host --with-credentials all,openai-codex -- tokenbadger quota watch\n"), 0644); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"install", "--restart=false", "--exec-path=/usr/local/bin/tokenbadger"}, tc.args...)
			var out, diag bytes.Buffer
			if code := runQuotaService(args, &out, &diag); code != 0 {
				t.Fatalf("exit %d: %s", code, diag.String())
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), `${TOKENBADGER_YOLO_GRANTS:-all,openai-codex}`); got != tc.want {
				t.Fatalf("grant = %v, want %v", got, tc.want)
			}
		})
	}
}
