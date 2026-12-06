package spend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMetadataChangeTimeDetectsPermissionChangeWithoutWorkTimestampChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	old := metadataOf(before)
	time.Sleep(2 * time.Millisecond)
	if err := os.Chmod(path, 0400); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	next := metadataOf(after)
	if old.Ctime <= 0 || next.Ctime <= old.Ctime || next.Mtime != old.Mtime || next.Size != old.Size || next.Inode != old.Inode || next.Dev != old.Dev {
		t.Fatalf("change-time regression: %+v / %+v", old, next)
	}
}
