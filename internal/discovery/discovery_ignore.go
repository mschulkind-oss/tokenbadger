package discovery

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	DefaultDiscoveryDepth = 6
	maxDiscoveryDepth     = 32
	maxIgnoreEntries      = 256
	maxIgnoreNameBytes    = 255
)

// ValidateIgnore checks the optional discovery ignore set and depth limit.
func (p Profile) ValidateIgnore() error {
	if len(p.IgnorePaths) > maxIgnoreEntries {
		return fmt.Errorf("ignorePaths has more than %d entries", maxIgnoreEntries)
	}
	for _, v := range p.IgnorePaths {
		if !validDiscoveryPath(v) || filepath.Clean(v) != v {
			return fmt.Errorf("ignorePaths entry %q must be a clean absolute path", v)
		}
	}
	if len(p.IgnoreNames) > maxIgnoreEntries {
		return fmt.Errorf("ignoreNames has more than %d entries", maxIgnoreEntries)
	}
	for _, v := range p.IgnoreNames {
		if v == "" || v == "." || v == ".." || strings.ContainsRune(v, '/') || len(v) > maxIgnoreNameBytes || !utf8.ValidString(v) || strings.ContainsFunc(v, func(r rune) bool { return r < 32 || r == 127 }) {
			return fmt.Errorf("ignoreNames entry %q must be a plain directory name", v)
		}
	}
	if p.DiscoveryMaxDepth < 0 || p.DiscoveryMaxDepth > maxDiscoveryDepth {
		return errors.New("discoveryMaxDepth must be between 1 and 32")
	}
	return nil
}

func (p Profile) maxDepth() int {
	if p.DiscoveryMaxDepth == 0 {
		return DefaultDiscoveryDepth
	}
	return p.DiscoveryMaxDepth
}

// ignoreSet is the profile ignore rules applied to one collection.
type ignoreSet struct {
	names map[string]bool
	paths []string
}

// ignoreFor builds the rules for a collection. A collection that is at or below an
// ignored path is not itself ignored: configured collections win.
func (p Profile) ignoreFor(collection string) ignoreSet {
	set := ignoreSet{names: map[string]bool{}}
	for _, n := range p.IgnoreNames {
		set.names[n] = true
	}
	for _, ip := range p.IgnorePaths {
		if !pathContains(ip, collection) {
			set.paths = append(set.paths, ip)
		}
	}
	return set
}

func (s ignoreSet) ignoredName(name string) bool { return s.names[name] }

func (s ignoreSet) ignoredPath(path string) bool {
	for _, ip := range s.paths {
		if pathContains(ip, path) {
			return true
		}
	}
	return false
}

// ignored applies both rules to a path below the collection.
func (s ignoreSet) ignored(collection, path string) bool {
	if s.ignoredPath(path) {
		return true
	}
	rel, err := filepath.Rel(collection, path)
	if err != nil || rel == "." {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if s.names[part] {
			return true
		}
	}
	return false
}
