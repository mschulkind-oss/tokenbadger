// Package buildinfo reports the identity of the running tokenbadger binary so
// startup output, telemetry rows, state files, and doctor can name the exact
// build that produced a reading.
package buildinfo

import (
	"runtime/debug"
	"strings"
)

// unknown is the fallback identity for a binary that carries no build metadata
// (for example one built from an exported tarball or with -buildvcs=false).
const unknown = "unknown"

// Version returns the running binary's build identity. Precedence:
//
//  1. the VCS revision the Go toolchain embeds in debug.ReadBuildInfo,
//     suffixed with "-dirty" when the working tree was modified at build time;
//  2. the main module version when the binary was installed from a module;
//  3. "unknown" when neither is available.
//
// The result is never empty so callers can record it unconditionally.
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return unknown
	}

	var revision string
	dirty := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if revision != "" {
		if dirty {
			return revision + "-dirty"
		}
		return revision
	}

	if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" {
		return v
	}
	return unknown
}
