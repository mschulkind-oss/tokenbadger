package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestRunVersionFlags(t *testing.T) {
	want := "tokenbadger " + buildinfo.Version()
	for _, arg := range []string{"--version", "-V", "version"} {
		t.Run(arg, func(t *testing.T) {
			var out, diag bytes.Buffer
			if code := run([]string{arg}, &out, &diag, provider.Reader{}); code != 0 {
				t.Fatalf("run(%q) exit = %d, want 0 (diag: %s)", arg, code, diag.String())
			}
			if got := strings.TrimSpace(out.String()); got != want {
				t.Fatalf("run(%q) stdout = %q, want %q", arg, got, want)
			}
		})
	}
}
