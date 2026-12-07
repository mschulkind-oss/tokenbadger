package activitycli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	usage "github.com/mschulkind-oss/tokenbadger/internal/ledger/usagev1"
)

func humanCacheTime(instant *time.Time, zone *time.Location) string {
	if instant == nil {
		return "never"
	}
	return instant.In(zone).Format("2006-01-02 15:04:05 MST")
}

func discoveryHuman(b *strings.Builder, inventory collector.DiscoverySnapshot) {
	coverage := "partial"
	if inventory.Complete {
		coverage = "complete"
	}
	fmt.Fprintf(b, "Discovery: %s (retained inventory; not a live scan)\n", coverage)
	if len(inventory.Diagnostics) > 0 {
		fmt.Fprintln(b, "Discovery diagnostics:")
		for _, d := range inventory.Diagnostics {
			fmt.Fprintf(b, "  %s: %d\n", d.Code, d.Count)
		}
	}
}

func writeInventoryHuman(out io.Writer, p config.Profile, zone *time.Location, inventory collector.DiscoverySnapshot) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Inventory\nTimezone: %s\nState directory: %q\n", zone.String(), p.StateDir)
	discoveryHuman(&b, inventory)
	fmt.Fprintf(&b, "Collections (%d):\n", len(inventory.Collections))
	for _, path := range inventory.Collections {
		fmt.Fprintf(&b, "  %q\n", path)
	}
	kinds := make([]string, 0, len(inventory.NativeRoots))
	for kind := range inventory.NativeRoots {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	fmt.Fprintln(&b, "Native history roots (retained):")
	count := 0
	for _, kind := range kinds {
		for _, path := range inventory.NativeRoots[kind] {
			fmt.Fprintf(&b, "  %s: %q\n", kind, path)
			count++
		}
	}
	if count == 0 {
		fmt.Fprintln(&b, "  none retained")
	}
	for _, kind := range []collector.RegistrationKind{collector.WorkspaceRegistration, collector.ActivityRegistration} {
		label := "Workspaces"
		if kind == collector.ActivityRegistration {
			label = "Activity-only roots"
		}
		count := 0
		for _, root := range inventory.Roots {
			if root.Kind == kind {
				count++
			}
		}
		fmt.Fprintf(&b, "%s (%d):\n", label, count)
		for _, root := range inventory.Roots {
			if root.Kind != kind {
				continue
			}
			path := root.Workspace
			if kind == collector.ActivityRegistration {
				path = root.Path
			}
			fmt.Fprintf(&b, "  %q\n", path)
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeCacheHuman(out io.Writer, p config.Profile, zone *time.Location, cache *usage.Cache, inventory collector.DiscoverySnapshot) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Cache: %s (complete=%t, stale=%t)\nTimezone: %s\nState directory: %q\n", cache.Phase, cache.Complete, cache.Stale, zone.String(), p.StateDir)
	fmt.Fprintf(&b, "Files: %d completed, %d pending\nCommitted bytes: %d\n", cache.FilesCompleted, cache.FilesPending, cache.BytesCommitted)
	fmt.Fprintf(&b, "Last successful update: %s\nLast update: %s\n", humanCacheTime(cache.LastSuccessAt, zone), humanCacheTime(cache.UpdatedAt, zone))
	if len(cache.Diagnostics) > 0 {
		fmt.Fprintln(&b, "Cache diagnostics:")
		for _, d := range cache.Diagnostics {
			fmt.Fprintf(&b, "  %s: %d\n", d.Code, d.Count)
		}
	}
	discoveryHuman(&b, inventory)
	if cache.Phase == "failed" {
		fmt.Fprintln(&b, "Failed may include incomplete discovery or unreadable sources; diagnostics do not establish cache corruption.")
	}
	_, err := io.WriteString(out, b.String())
	return err
}
