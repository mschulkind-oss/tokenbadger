package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestNativeGroupingCannotAuthorizeUnscopedRows(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	hint := filepath.Join(root, "nested")
	roots := []collector.Root{{Workspace: root, Path: filepath.Join(root, collector.RelativeRoot), Kind: collector.WorkspaceRegistration}}
	event := bridge.Event{Agent: "pi", SourcePath: filepath.Join(t.TempDir(), "native.jsonl"), Project: &hint, MappedCwd: &hint}
	facts, _ := prepare([]bridge.Event{event}, nil, roots)
	if len(facts) != 0 {
		t.Fatal("native display hint authorized an unscoped legacy row")
	}
	outside := root + "-sibling"
	event.Project = &outside
	event.MappedCwd = &outside
	if _, ok := nativeGroup(event, roots); ok {
		t.Fatal("sibling-prefix grouping accepted")
	}
}

func TestAuthorizedNativeReportUsesNestedWorkspaceGroup(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "nested")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(t.TempDir(), "projects")
	row := claude("native-group", "request", 4)
	row["cwd"] = filepath.Join(child, "src")
	writeRows(t, filepath.Join(native, "a.jsonl"), row)
	roots := []collector.Root{
		{Workspace: parent, Path: filepath.Join(parent, collector.RelativeRoot), Name: "Parent", Kind: collector.WorkspaceRegistration},
		{Workspace: child, Path: filepath.Join(child, collector.RelativeRoot), Name: "Nested", Kind: collector.WorkspaceRegistration},
	}
	inventory := collector.DiscoverySnapshot{Version: 1, Complete: true, Roots: roots, NativeRoots: map[string][]string{"claude": {native}}}
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite"), Inventory: func() collector.DiscoverySnapshot { return inventory.Clone() }, Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	if _, err := Refresh(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	s, _, err := ReadReport(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	groups := s.Windows.AllTime.ByWorkspace
	if len(groups) != 1 || groups[0].Key != child || groups[0].Name != "Nested" || groups[0].Observed.Events != 1 {
		t.Fatalf("authorized native grouping lost nested trusted workspace: %+v", groups)
	}
	inventory.NativeRoots = map[string][]string{}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if s.Windows.AllTime.Observed.Events != 0 {
		t.Fatal("display grouping granted physical workspace-only authority")
	}
	inventory.NativeRoots = map[string][]string{"claude": {native}}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.AllTime.Observed.Events != 1 {
		t.Fatalf("retained native history lost: %v", err)
	}
}
