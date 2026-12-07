package quota

import (
	"errors"
	"os"
)

var (
	// ErrNoMetaAuth indicates no Meta credentials could be located in the environment.
	ErrNoMetaAuth = errors.New("no active Metamuse quota source configured; see 'tokenbadger quota help metamuse'")
)

// MetaAuth represents resolved credentials for Meta Muse.
type MetaAuth struct {
	Token     string `json:"token,omitempty"`
	Source    string `json:"source"`
	QuotaFile string `json:"quota_file,omitempty"`
}

// MetaAuthResolver resolves Meta credentials from process environment variables.
type MetaAuthResolver struct {
	EnvLookup  func(string) string
	HomeDir    func() (string, error)
	DurableDir string
	ContextDir string
}

// NewDefaultMetaAuthResolver creates a resolver using system environment and default directories.
func NewDefaultMetaAuthResolver() *MetaAuthResolver {
	ctxDir := os.Getenv("YOLO_CONTEXT_DIR")
	if ctxDir == "" {
		ctxDir = "/ctx"
	}
	return &MetaAuthResolver{
		EnvLookup:  os.Getenv,
		HomeDir:    os.UserHomeDir,
		DurableDir: DefaultDurableDir(),
		ContextDir: ctxDir,
	}
}

// Resolve searches for Meta credentials in process environment variables only.
func (r *MetaAuthResolver) Resolve() (*MetaAuth, error) {
	lookup := r.EnvLookup
	if lookup == nil {
		lookup = os.Getenv
	}
	if apiKey := lookup("METAMUSE_API_KEY"); apiKey != "" {
		return &MetaAuth{
			Token:  apiKey,
			Source: "env:METAMUSE_API_KEY",
		}, nil
	}
	if token := lookup("METAMUSE_TOKEN"); token != "" {
		return &MetaAuth{
			Token:  token,
			Source: "env:METAMUSE_TOKEN",
		}, nil
	}

	return nil, ErrNoMetaAuth
}
