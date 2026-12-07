package config

import (
	"os"
	"strings"
)

// RootsOrigin classifies where the effective session-scan roots came from, so
// callers can distinguish a root the user chose from a built-in default that is
// expected to be absent on the other deployment layout.
type RootsOrigin int

const (
	// RootsOriginDefault means DefaultSessionRoots is in effect. That list
	// deliberately spans the host ($HOME) and jail (/ctx, /workspace) layouts,
	// so an absent default is a warning, not a misconfiguration.
	RootsOriginDefault RootsOrigin = iota
	// RootsOriginConfig means the user configured a root list that differs from
	// the built-in default; an absent or empty such root is a misconfiguration.
	RootsOriginConfig
	// RootsOriginEnv means TOKENBADGER_SESSION_ROOTS supplied the root list.
	RootsOriginEnv
)

// Label is the short, stable token used in doctor output.
func (o RootsOrigin) Label() string {
	switch o {
	case RootsOriginConfig:
		return "configured"
	case RootsOriginEnv:
		return "env"
	default:
		return "default"
	}
}

// SessionRootsOrigin reports whether the effective session-scan roots are the
// built-in defaults or an explicit user configuration. TOKENBADGER_SESSION_ROOTS
// is always explicit. Otherwise the configured list is compared against
// DefaultSessionRoots rather than checking whether the JSON key is present:
// EnsureUserConfig auto-generates a default config file that itself contains the
// session_roots key, so a raw key-presence test would misread a fresh install's
// defaults as a deliberate user choice.
func SessionRootsOrigin(cfg *UserConfig) RootsOrigin {
	if strings.TrimSpace(os.Getenv(SessionRootsEnv)) != "" || strings.TrimSpace(os.Getenv(CollectorRootsEnv)) != "" {
		return RootsOriginEnv
	}
	if cfg == nil {
		return RootsOriginDefault
	}
	defaults := DefaultSessionRoots()
	if cfg.Quota.SessionRoots != nil && !equalRootLists(cfg.Quota.SessionRoots, defaults) {
		return RootsOriginConfig
	}
	if cfg.Collector.SessionRoots != nil && !equalRootLists(cfg.Collector.SessionRoots, defaults) {
		return RootsOriginConfig
	}
	return RootsOriginDefault
}

func equalRootLists(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
