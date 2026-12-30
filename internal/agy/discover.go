package agy

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

type fileDedup struct {
	infos []os.FileInfo
}

func (d *fileDedup) add(path string, info os.FileInfo) bool {
	if info == nil || info.IsDir() {
		return false
	}
	for _, seen := range d.infos {
		if os.SameFile(seen, info) {
			return false
		}
	}
	d.infos = append(d.infos, info)
	return true
}

func (d *fileDedup) addFile(path string, paths *[]string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if d.add(path, info) {
		*paths = append(*paths, path)
	}
}

// addRotatedFile discovers path alongside any rotated siblings (<base>.<N>)
// in oldest-first order (.2, .1, then active .jsonl).
func (d *fileDedup) addRotatedFile(path string, paths *[]string) {
	dir := filepath.Dir(path)
	targetBase := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type rotEntry struct {
		path   string
		rotNum int
	}
	var found []rotEntry
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		base, rotNum, ok := isStatuslineLogFile(entry.Name())
		if !ok || base != targetBase {
			continue
		}
		found = append(found, rotEntry{
			path:   filepath.Join(dir, entry.Name()),
			rotNum: rotNum,
		})
	}
	sort.Slice(found, func(i, j int) bool {
		return found[i].rotNum > found[j].rotNum
	})
	for _, entry := range found {
		d.addFile(entry.path, paths)
	}
}

func isStatuslineLogFile(name string) (base string, rotNum int, ok bool) {
	if strings.HasSuffix(name, ".jsonl") {
		return name, 0, true
	}
	idx := strings.LastIndex(name, ".jsonl.")
	if idx <= 0 {
		return "", 0, false
	}
	suffix := name[idx+len(".jsonl."):]
	n, err := strconv.Atoi(suffix)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return name[:idx+len(".jsonl")], n, true
}

func (d *fileDedup) addJSONLDir(dir string, paths *[]string) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	type jsonlEntry struct {
		path   string
		dir    string
		base   string
		rotNum int
	}
	var found []jsonlEntry
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		base, rotNum, ok := isStatuslineLogFile(entry.Name())
		if !ok {
			return nil
		}
		found = append(found, jsonlEntry{
			path:   path,
			dir:    filepath.Dir(path),
			base:   base,
			rotNum: rotNum,
		})
		return nil
	})
	sort.Slice(found, func(i, j int) bool {
		if found[i].dir != found[j].dir {
			return found[i].dir < found[j].dir
		}
		if found[i].base != found[j].base {
			return found[i].base < found[j].base
		}
		// Higher rotation suffix (.2, .1) is older than active (.jsonl = 0).
		return found[i].rotNum > found[j].rotNum
	})
	for _, entry := range found {
		d.addFile(entry.path, paths)
	}
}

// ResolveInputs expands explicit file or directory --input paths into a
// deduplicated list of capture files. Directories are walked for *.jsonl files;
// missing or unreadable explicit inputs return an error.
func ResolveInputs(inputs []string) ([]string, error) {
	var dedup fileDedup
	var paths []string
	for _, raw := range inputs {
		p := config.ExpandHome(strings.TrimSpace(raw))
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if dedup.add(p, info) {
				paths = append(paths, p)
			}
			continue
		}
		dedup.addJSONLDir(p, &paths)
	}
	return paths, nil
}

// DiscoverStatuslineLogs locates AGY statusline capture logs across configured
// session roots, data directories, and yolo-jail home roots, deduplicating
// identical underlying files.
func DiscoverStatuslineLogs() []string {
	cfg := config.DefaultUserConfig()
	if path, err := config.DefaultConfigPath(); err == nil {
		if loaded, err := config.LoadUserConfig(path); err == nil {
			cfg = loaded
		}
	}
	roots := config.ExistingSessionRoots(config.ResolveSessionRoots(cfg))
	var dataDirs []string
	if durableDir, _ := config.ResolveDurableDir("", cfg); durableDir != "" {
		dataDirs = append(dataDirs, durableDir)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		dataDirs = append(dataDirs, filepath.Join(config.ExpandHome(xdg), "tokenbadger"))
	}
	var stateDirs []string
	if xdgState := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdgState != "" {
		stateDirs = append(stateDirs, config.ExpandHome(xdgState))
	}
	return discoverStatuslineLogs(roots, dataDirs, stateDirs...)
}

func discoverStatuslineLogs(roots []string, dataDirs []string, stateDirs ...string) []string {
	var dedup fileDedup
	var paths []string

	scanHome := func(home string) {
		if home == "" {
			return
		}
		dedup.addJSONLDir(filepath.Join(home, ".local", "state", "agy-capture"), &paths)
		dedup.addJSONLDir(filepath.Join(home, "agy-capture"), &paths)
		for _, share := range []string{".local", "local"} {
			base := filepath.Join(home, share, "share", "tokenbadger")
			dedup.addRotatedFile(filepath.Join(base, "agy-statusline.jsonl"), &paths)
			dedup.addJSONLDir(filepath.Join(base, "agy-capture"), &paths)
		}
	}

	for _, stateDir := range stateDirs {
		if stateDir != "" {
			dedup.addJSONLDir(filepath.Join(stateDir, "agy-capture"), &paths)
		}
	}

	for _, dataDir := range dataDirs {
		if dataDir != "" {
			dedup.addRotatedFile(filepath.Join(dataDir, "agy-statusline.jsonl"), &paths)
			dedup.addJSONLDir(filepath.Join(dataDir, "agy-capture"), &paths)
		}
	}

	collectorCfg := config.LoadCollectorConfig()
	for _, root := range roots {
		if filepath.Base(root) == "agy-capture" {
			dedup.addJSONLDir(root, &paths)
		}
		scanHome(root)

		yoloJailDir := filepath.Join(root, ".local", "share", "yolo-jail")
		scanHome(filepath.Join(yoloJailDir, "home"))
		for _, pattern := range []string{
			filepath.Join(escapeGlob(yoloJailDir), "agents", "*", "home"),
			filepath.Join(escapeGlob(yoloJailDir), "agents", "*", "home", "*"),
		} {
			matches, _ := filepath.Glob(pattern)
			sort.Strings(matches)
			for _, m := range matches {
				scanHome(m)
			}
		}

		for _, h := range config.HomesFromRootsWithConfig([]string{root}, collectorCfg) {
			if h.Issue == "" && h.Path != "" {
				scanHome(h.Path)
			}
		}
	}
	return paths
}
