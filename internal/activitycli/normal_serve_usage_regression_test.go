package activitycli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
)

func TestNormalServePublishesLedgerUsage(t *testing.T) {
	f := newLedgerServeFixture(t)
	first := startNormalServe(t, f.profile)
	ready := func(s usage.Snapshot) bool {
		return s.Status == "ready" && s.Cache != nil && s.Cache.Complete && s.Windows != nil && s.Windows.AllTime.Observed.Events > 0
	}
	initial := awaitUsage(t, first.addr, ready)
	if initial.Mode != "live" || initial.Timezone != "UTC" || initial.CoverageComplete || initial.Windows.AllTime.Observed.Tokens.Input == nil {
		t.Fatalf("ledger usage = %+v", initial)
	}
	assertUsageRouteGuard(t, first.addr)
	events, input := initial.Windows.AllTime.Observed.Events, *initial.Windows.AllTime.Observed.Tokens.Input
	if !hasAgentEvents(initial.Windows.AllTime.ByAgent, "claude", events) {
		t.Fatalf("Claude history was not grouped: %+v", initial.Windows.AllTime.ByAgent)
	}

	// An append reaches the public projection without a restart.
	ledgertest.Append(t, f.tree.Main, ledgertest.ClaudeLines(f.tree.Session, "", "/placeholder/project", ledgertest.Resp{
		ID: "msg_usage_appended", Model: "claude-fable-5-2", Wire: "global.anthropic.claude-fable-5-2", Tier: "standard",
		At: time.Now(), Blocks: 1, Input: 10, Output: 5, Terminal: true,
	})...)
	appended := awaitUsage(t, first.addr, func(s usage.Snapshot) bool {
		return ready(s) && s.Windows.AllTime.Observed.Events == events+1
	})
	if got := appended.Windows.AllTime.Observed.Tokens.Input; got == nil || *got != input+10 {
		t.Fatalf("input after append = %v, want %d", got, input+10)
	}

	// A report while serve owns the ledger reads the same rows and writes nothing.
	from, to := time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339), time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	var reportOut strings.Builder
	if err := applicationCommand(context.Background(), []string{"report", "--profile", f.profile, "--format", "json", "--from", from, "--to", to}, &reportOut); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Usage usage.Snapshot `json:"usage"`
	}
	if err := json.Unmarshal([]byte(reportOut.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.Usage.Range == nil || report.Usage.Range.Observed.Events != events+1 {
		t.Fatalf("report range = %+v, want %d events", report.Usage.Range, events+1)
	}

	first.stop(t)
	second := startNormalServe(t, f.profile)
	retained := awaitUsage(t, second.addr, func(s usage.Snapshot) bool { return ready(s) && s.Windows.AllTime.Observed.Events == events+1 })
	if got := retained.Windows.AllTime.Observed.Tokens.Input; got == nil || *got != input+10 {
		t.Fatalf("reopened input = %v", got)
	}
	second.stop(t)
	if _, err := os.Lstat(filepath.Join(f.state, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatalf("serve created usage.sqlite: %v", err)
	}
}

type serveInstance struct {
	addr    string
	cancel  context.CancelFunc
	done    chan error
	stopped bool
}

func startNormalServe(t *testing.T, profile string) *serveInstance {
	t.Helper()
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	server := &serveInstance{addr: addr, cancel: cancel, done: make(chan error, 1)}
	go func() {
		server.done <- run(ctx, []string{"serve", "--profile", profile, "--listen", addr, "--quota-disabled", "--rescan-interval", "11s"})
	}()
	t.Cleanup(func() { server.stop(t) })
	awaitHTTP(t, addr, "/api/health", func(resp *http.Response) bool { return resp.StatusCode == http.StatusOK })
	return server
}

func (s *serveInstance) stop(t *testing.T) {
	t.Helper()
	if s.stopped {
		return
	}
	s.cancel()
	select {
	case err := <-s.done:
		if err != nil {
			t.Errorf("normal serve stopped with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("normal serve did not stop after cancellation")
	}
	s.stopped = true
}

func awaitUsage(t *testing.T, addr string, ready func(usage.Snapshot) bool) usage.Snapshot {
	t.Helper()
	var last usage.Snapshot
	awaitHTTP(t, addr, "/api/usage", func(resp *http.Response) bool {
		if resp.StatusCode != http.StatusOK {
			return false
		}
		if err := json.NewDecoder(resp.Body).Decode(&last); err != nil {
			return false
		}
		return ready(last)
	})
	return last
}

func awaitHTTP(t *testing.T, addr, path string, done func(*http.Response) bool) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(100 * time.Second)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		request, err := http.NewRequest(http.MethodGet, "http://"+addr+path, nil)
		if err == nil {
			resp, getErr := client.Do(request)
			if getErr == nil {
				if done(resp) {
					resp.Body.Close()
					return
				}
				resp.Body.Close()
			}
		}
		if time.Now().After(deadline) {
			status, body := responseStatus(client, addr, path)
			t.Fatalf("timed out waiting for %s (last status=%d body=%s)", path, status, body)
		}
		<-tick.C
	}
}

func responseStatus(client *http.Client, addr, path string) (int, string) {
	resp, err := client.Get("http://" + addr + path)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	return resp.StatusCode, string(body)
}

func assertUsageRouteGuard(t *testing.T, addr string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/usage", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "attacker.invalid"
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("production API host guard status=%d, want 403", resp.StatusCode)
	}
}

func hasAgentEvents(groups []usage.Group, key string, count int64) bool {
	for _, group := range groups {
		if group.Key == key && group.Observed.Events == count {
			return true
		}
	}
	return false
}
