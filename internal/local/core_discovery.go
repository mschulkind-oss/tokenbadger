package local

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type coreDirectory struct {
	path, repo string
}

// Only inspect the two variable levels in the Pi layout: launch IDs and
// work-control slugs. They share a budget across all selected homes.
func piCoreDirectories(o Options) ([]coreDirectory, bool) {
	if o.Agent != "" && o.Agent != "pi" {
		return nil, false
	}
	var dirs []coreDirectory
	remaining := 4096
	seen := map[string]bool{}
	open := func(path string) *os.File {
		f, err := coreOpenFlags(path, unix.O_DIRECTORY)
		if err != nil {
			return nil
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return nil
		}
		// A setup and a unified home can expose the same directory via bind mounts.
		id := path
		if s, ok := st.Sys().(*syscall.Stat_t); ok {
			id = fmt.Sprintf("%d:%d", s.Dev, s.Ino)
		}
		if seen[id] {
			f.Close()
			return nil
		}
		seen[id] = true
		return f
	}
	children := func(path string) []string {
		if remaining < 0 {
			return nil
		}
		f := open(path)
		if f == nil {
			return nil
		}
		entries, _ := f.ReadDir(remaining + 1)
		f.Close()
		remaining -= len(entries)
		if remaining < 0 {
			return nil
		}
		var paths []string
		for _, e := range entries {
			if e.IsDir() {
				paths = append(paths, filepath.Join(path, e.Name()))
			}
		}
		sort.Strings(paths)
		return paths
	}
	for _, h := range o.Homes {
		if remaining < 0 {
			break
		}
		if h.Issue != "" || h.Path == "" || (o.Repo != "" && o.Repo != h.Repo && o.Repo != filepath.Base(h.Repo)) {
			continue
		}
		root, err := filepath.Abs(h.Path)
		if err != nil {
			continue
		}
		bases := []string{filepath.Join(root, "pi"), filepath.Join(root, ".pi")}
		if name := filepath.Base(root); name == "pi" || name == ".pi" {
			bases = []string{root}
		}
		repo := h.Repo
		if repo == "" {
			repo = "LOCAL"
		}
		add := func(parent string) {
			path := filepath.Join(parent, "transport-attempts")
			if f := open(path); f != nil {
				f.Close()
				dirs = append(dirs, coreDirectory{path, repo})
			}
		}
		workControl := func(store string) {
			for _, slug := range children(filepath.Join(store, "agent", "work-control")) {
				add(slug)
			}
		}
		for _, base := range bases {
			if h.Explicit || piWorkspaceHome(filepath.Dir(base)) {
				add(filepath.Join(base, "agent"))
			}
			workControl(base)
			for _, session := range children(filepath.Join(base, ".yolo-sessions")) {
				workControl(session)
			}
		}
	}
	return dirs, remaining < 0
}

// A default native Pi profile is not a persistent workspace recorder.
func piWorkspaceHome(home string) bool {
	if strings.HasSuffix(home, "/.yolo/home") || strings.HasSuffix(home, "/.yolo/unified-home") {
		return true
	}
	if strings.HasSuffix(filepath.Dir(home), "/.yolo/durable/agent-homes") {
		return true
	}
	return filepath.Base(home) == "home" && strings.HasSuffix(filepath.Dir(filepath.Dir(home)), "/.yolo/setups")
}
