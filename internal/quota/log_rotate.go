package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultTelemetryLogMaxBytes caps the active quota_telemetry.jsonl file
	// before rotation.
	DefaultTelemetryLogMaxBytes int64 = 64 << 20
	// DefaultTelemetryLogMaxArchives bounds rotated quota_telemetry.jsonl.N
	// archive files retained on disk.
	DefaultTelemetryLogMaxArchives = 2

	// DefaultProbeDebugLogMaxBytes caps the active quota_probe_debug.jsonl
	// file before rotation.
	DefaultProbeDebugLogMaxBytes int64 = 64 << 20
	// DefaultProbeDebugLogMaxArchives bounds rotated quota_probe_debug.jsonl.N
	// archive files retained on disk.
	DefaultProbeDebugLogMaxArchives = 2

	// DefaultLegacySessionCacheMaxAge bounds how long an obsolete
	// quota_session_cache.json file survives before automatic pruning.
	DefaultLegacySessionCacheMaxAge = 24 * time.Hour

	legacySessionCacheFilename = "quota_session_cache.json"
)

// PruneStaleLegacySessionCache removes an obsolete quota_session_cache.json
// file in dir when its modification time is at least maxAge old.
func PruneStaleLegacySessionCache(dir string, maxAge time.Duration) bool {
	if dir == "" {
		return false
	}
	path := filepath.Join(dir, legacySessionCacheFilename)
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if maxAge > 0 && time.Since(fi.ModTime()) < maxAge {
		return false
	}
	return os.Remove(path) == nil
}

// rotateJSONLFile rotates path when its size meets or exceeds maxBytes,
// shifting existing .1..N archives and pruning any archives beyond maxArchives.
func rotateJSONLFile(path string, maxBytes int64, maxArchives int) error {
	if path == "" || maxBytes <= 0 {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	budget := int64(maxArchives) * maxBytes * 2
	if fi.Size() < maxBytes {
		pruneRotatedArchivesOverBudget(path, maxArchives, budget, false)
		return nil
	}

	if maxArchives <= 0 {
		pruneRotatedArchives(path, 0)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}

	// Remove archives that would exceed maxArchives after shifting.
	pruneRotatedArchives(path, maxArchives-1)

	for i := maxArchives - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", path, i)
		dst := fmt.Sprintf("%s.%d", path, i+1)
		if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Rename(path, fmt.Sprintf("%s.1", path)); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Allow 2x headroom over maxArchives*maxBytes so normal archives that exceed
	// maxBytes by one appended record are retained while pre-existing multi-GiB
	// files are reclaimed as soon as a fresh archive rotates in.
	pruneRotatedArchivesOverBudget(path, maxArchives, budget, true)
	return nil
}

// pruneRotatedArchives removes numeric <path>.<N> archive files with N > maxArchives.
func pruneRotatedArchives(path string, maxArchives int) {
	pruneRotatedArchivesOverBudget(path, maxArchives, 0, true)
}

func pruneRotatedArchivesOverBudget(path string, maxArchives int, maxTotalBytes int64, keepNewest bool) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	prefix := base + "."
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type archiveFile struct {
		num  int
		path string
		size int64
	}
	var kept []archiveFile
	for _, ent := range ents {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(name, prefix))
		if err != nil || n <= 0 {
			continue
		}
		fullPath := filepath.Join(dir, name)
		if n > maxArchives {
			_ = os.Remove(fullPath)
			continue
		}
		var size int64
		if info, err := ent.Info(); err == nil {
			size = info.Size()
		}
		kept = append(kept, archiveFile{num: n, path: fullPath, size: size})
	}
	if maxTotalBytes <= 0 || len(kept) == 0 {
		return
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].num < kept[j].num })
	start := 0
	var totalBytes int64
	if keepNewest {
		if len(kept) <= 1 {
			return
		}
		totalBytes = kept[0].size
		start = 1
	}
	for i := start; i < len(kept); i++ {
		if totalBytes+kept[i].size > maxTotalBytes {
			for j := i; j < len(kept); j++ {
				_ = os.Remove(kept[j].path)
			}
			break
		}
		totalBytes += kept[i].size
	}
}
