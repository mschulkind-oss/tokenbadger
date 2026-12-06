// Package buildinfo reports the identity of the running tokenbadger binary so
// startup output, telemetry rows, state files, and doctor can name the exact
// build that produced a reading.
package buildinfo

import (
	"runtime/debug"
	"strings"
	"sync"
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

// Info identifies a build from Go's embedded VCS metadata.
type Info struct {
	Revision string `json:"revision"`
	Time     string `json:"time"`
	Modified bool   `json:"modified"`
	Go       string `json:"go"`
}

var (
	readOnce    sync.Once
	currentInfo Info
)

// Read returns the running binary's structured build info.
func Read() Info {
	readOnce.Do(func() {
		bi, _ := debug.ReadBuildInfo()
		currentInfo = infoFrom(bi)
	})
	return currentInfo
}

func infoFrom(bi *debug.BuildInfo) Info {
	var i Info
	if bi == nil {
		return i
	}
	i.Go = bi.GoVersion
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			i.Revision = s.Value
		case "vcs.time":
			i.Time = s.Value
		case "vcs.modified":
			i.Modified = s.Value == "true"
		}
	}
	return i
}

// Short returns the first twelve characters of the revision, or "unknown".
func (i Info) Short() string {
	switch {
	case i.Revision == "":
		return unknown
	case len(i.Revision) > 12:
		return i.Revision[:12]
	}
	return i.Revision
}

// String formats a one-line build summary for logs and CLI output.
func (i Info) String() string {
	if i.Revision == "" {
		s := "unknown revision (built without version-control data)"
		if i.Go != "" {
			s += ", " + i.Go
		}
		return s
	}
	s := i.Short()
	if i.Time != "" {
		s += " committed " + i.Time
	}
	if i.Modified {
		s += ", built from a modified checkout"
	}
	if i.Go != "" {
		s += ", " + i.Go
	}
	return s
}
