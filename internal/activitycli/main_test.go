package activitycli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestFlagsDefaultsRepeatedRootsAndSecurity(t *testing.T) {
	o, err := parseOptions(nil, &bytes.Buffer{})
	if err != nil || o.listen != "127.0.0.1:8310" || o.stale != 15*time.Second || o.demo || o.allowNonLoopback {
		t.Fatal(o, err)
	}
	if o.discovery != 10*time.Minute || o.rescan != 2*time.Second {
		t.Fatal(o.discovery, o.rescan)
	}
	if o, err = parseOptions([]string{"--discovery-interval", "5s"}, &bytes.Buffer{}); err != nil || o.discovery != 5*time.Second {
		t.Fatal(o.discovery, err)
	}
	if o, err = parseOptions([]string{"--discovery-interval", "1h"}, &bytes.Buffer{}); err != nil || o.discovery != time.Hour {
		t.Fatal(o.discovery, err)
	}
	o, err = parseOptions([]string{"--workspace", "/one", "--workspace", "/two", "--source-root", "/exact", "--demo", "--assets", "/assets"}, &bytes.Buffer{})
	if err != nil || len(o.workspaces) != 2 || len(o.roots) != 1 || !o.demo || o.assets != "/assets" {
		t.Fatal(o, err)
	}
	for _, args := range [][]string{{"--listen", "0.0.0.0:8310"}, {"--listen", "example.test:8310"}, {"--listen", "127.0.0.1:-1"}, {"--rescan-interval", "0s"}, {"--discovery-interval", "4s"}, {"--discovery-interval", "61m"}, {"--stale-after", "-1s"}, {"--terminal-retention", "-1s"}, {"--allowed-host", "*.evil:8310"}, {"--allowed-host", "user@localhost:8310"}, {"--allowed-host", "localhost:0"}, {"--history-db", "/owned/cache.sqlite"}, {"position"}} {
		if _, err := parseOptions(args, &bytes.Buffer{}); err == nil {
			t.Fatal("unsafe flags accepted", args)
		}
	}
	if _, err := parseOptions([]string{"--listen", "0.0.0.0:0", "--allow-non-loopback", "--allowed-host", "jail.test:8310"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var help bytes.Buffer
	_, _ = parseOptions([]string{"--help"}, &help)
	for _, flag := range []string{"workspace", "source-root", "demo", "listen", "stale-after", "terminal-retention", "rescan-interval", "discovery-interval", "assets", "allow-non-loopback", "allowed-host"} {
		if !strings.Contains(help.String(), "-"+flag) {
			t.Fatal("undocumented flag", flag)
		}
	}
}
func TestDemoNeverReadsRootAndShutsDown(t *testing.T) {
	// A malformed default root would make live mode fail registration. Demo ignores it entirely.
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "relative-invalid-root")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := run(ctx, []string{"--demo", "--listen", "127.0.0.1:0", "--rescan-interval", "100ms"}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryResumeIntervalFloor(t *testing.T) {
	if got := discoveryResumeInterval(2 * time.Second); got != 10*time.Second {
		t.Fatalf("discoveryResumeInterval(2s) = %v, want 10s", got)
	}
	if got := discoveryResumeInterval(30 * time.Second); got != 30*time.Second {
		t.Fatalf("discoveryResumeInterval(30s) = %v, want 30s", got)
	}
}

func TestActivityServeEmitsDeprecationNotice(t *testing.T) {
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "relative-invalid-root")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var stderr bytes.Buffer
	if err := runWithStderr(ctx, []string{"serve", "--demo", "--listen", "127.0.0.1:0", "--rescan-interval", "100ms"}, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "deprecated") || !strings.Contains(stderr.String(), "tokenbadger web") {
		t.Fatalf("expected deprecation notice on stderr, got: %q", stderr.String())
	}
}
