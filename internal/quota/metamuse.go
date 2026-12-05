package quota

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrNoMetaAuth indicates no Meta credentials or telemetry files could be located.
	ErrNoMetaAuth = errors.New("no active Metamuse quota source configured; see 'tokenbadger quota help metamuse'")
)

// MetaAuth represents resolved credentials or telemetry file locations for Meta Muse.
type MetaAuth struct {
	Token     string `json:"token,omitempty"`
	Source    string `json:"source"`
	QuotaFile string `json:"quota_file,omitempty"`
}

// MetaAuthResolver coordinates finding Meta credentials across Pi auth, config files, and env vars.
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

// CandidateEnvFiles returns candidate dotenv files that might contain Meta credentials.
func (r *MetaAuthResolver) CandidateEnvFiles() []string {
	var paths []string
	if home, err := r.HomeDir(); err == nil && home != "" {
		paths = append(paths,
			filepath.Join(home, ".config", "tokenbadger", "env"),
		)
	}
	return paths
}

// CandidateQuotaFiles returns prioritized paths for Metamuse quota JSON files.
func (r *MetaAuthResolver) CandidateQuotaFiles() []string {
	var paths []string

	if envFile := r.EnvLookup("METAMUSE_QUOTA_FILE"); envFile != "" {
		paths = append(paths, envFile)
	}

	durable := r.DurableDir
	if durable == "" {
		durable = DefaultDurableDir()
	}
	paths = append(paths, filepath.Join(durable, "metamuse_quota.json"))

	if home, err := r.HomeDir(); err == nil && home != "" {
		paths = append(paths,
			filepath.Join(home, ".config", "metamuse", "quota.json"),
			filepath.Join(home, ".pi", "agent", "auth", "metamuse_quota.json"),
		)
	}

	// Also check workspace root durable if different
	workspaceDurable := "/workspace/.yolo/durable/metamuse_quota.json"
	if durable != "/workspace/.yolo/durable" {
		paths = append(paths, workspaceDurable)
	}

	return paths
}

// CandidateAuthFiles returns prioritized paths for Pi agent auth.json files.
func (r *MetaAuthResolver) CandidateAuthFiles() []string {
	var paths []string

	if piDir := r.EnvLookup("PI_AGENT_DIR"); piDir != "" {
		paths = append(paths, filepath.Join(piDir, "auth.json"))
	}

	if home, err := r.HomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, ".pi", "agent", "auth.json"))
	}

	// Host mount in jail
	if r.ContextDir != "" {
		paths = append(paths, filepath.Join(r.ContextDir, ".pi", "agent", "auth.json"))
	}

	return paths
}

// Resolve searches for Meta credentials in environment variables, quota files, and Pi auth.json.
func (r *MetaAuthResolver) Resolve() (*MetaAuth, error) {
	// 1. Environment variables
	if apiKey := r.EnvLookup("METAMUSE_API_KEY"); apiKey != "" {
		return &MetaAuth{
			Token:  apiKey,
			Source: "env:METAMUSE_API_KEY",
		}, nil
	}
	if token := r.EnvLookup("METAMUSE_TOKEN"); token != "" {
		return &MetaAuth{
			Token:  token,
			Source: "env:METAMUSE_TOKEN",
		}, nil
	}

	// 1b. Candidate dotenv files (e.g. ~/.config/yolo-jail/local.env, ~/.config/tokenbadger/env)
	for _, envFile := range r.CandidateEnvFiles() {
		if data, err := os.ReadFile(envFile); err == nil {
			lines := strings.Split(string(data), "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "export ") {
					line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
				}
				if strings.HasPrefix(line, "METAMUSE_API_KEY=") || strings.HasPrefix(line, "METAMUSE_TOKEN=") {
					parts := strings.SplitN(line, "=", 2)
					if len(parts) == 2 {
						v := strings.Trim(strings.TrimSpace(parts[1]), "\"'")
						if v != "" {
							return &MetaAuth{
								Token:  v,
								Source: fmt.Sprintf("file:%s", filepath.Base(envFile)),
							}, nil
						}
					}
				}
			}
		}
	}

	// 2. Check dedicated quota files for credentials
	var firstUsableQuotaFile string
	for _, p := range r.CandidateQuotaFiles() {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}

		if firstUsableQuotaFile == "" {
			firstUsableQuotaFile = p
		}

		// Inspect if file carries API key or token
		var fileObj struct {
			APIKey      string `json:"api_key"`
			Token       string `json:"token"`
			AccessToken string `json:"access_token"`
			Key         string `json:"key"`
		}
		if err := json.Unmarshal(data, &fileObj); err == nil {
			tok := fileObj.APIKey
			if tok == "" {
				tok = fileObj.Token
			}
			if tok == "" {
				tok = fileObj.AccessToken
			}
			if tok == "" {
				tok = fileObj.Key
			}
			if tok != "" {
				return &MetaAuth{
					Token:     tok,
					Source:    fmt.Sprintf("quota-file (%s)", filepath.Base(p)),
					QuotaFile: p,
				}, nil
			}
		}
	}

	// 3. Check Pi agent auth.json
	for _, authPath := range r.CandidateAuthFiles() {
		data, err := os.ReadFile(authPath)
		if err != nil {
			continue
		}

		var authMap map[string]json.RawMessage
		if err := json.Unmarshal(data, &authMap); err != nil {
			continue
		}

		// Look for metamuse or alias keys
		aliasKeys := []string{"metamuse", "metamuse-coder", "meta", "meta-muse", "mimo"}
		for _, key := range aliasKeys {
			raw, ok := authMap[key]
			if !ok {
				continue
			}

			// Try string format
			var strVal string
			if err := json.Unmarshal(raw, &strVal); err == nil && strVal != "" {
				return &MetaAuth{
					Token:  strVal,
					Source: fmt.Sprintf("pi-auth (%s)", filepath.Base(authPath)),
				}, nil
			}

			// Try object format
			var obj struct {
				APIKey      string `json:"apiKey"`
				Token       string `json:"token"`
				Access      string `json:"access"`
				AccessToken string `json:"accessToken"`
				Key         string `json:"key"`
			}
			if err := json.Unmarshal(raw, &obj); err == nil {
				tok := obj.APIKey
				if tok == "" {
					tok = obj.Token
				}
				if tok == "" {
					tok = obj.Access
				}
				if tok == "" {
					tok = obj.AccessToken
				}
				if tok == "" {
					tok = obj.Key
				}
				if tok != "" {
					return &MetaAuth{
						Token:  tok,
						Source: fmt.Sprintf("pi-auth (%s)", filepath.Base(authPath)),
					}, nil
				}
			}
		}
	}

	// 4. If no token found, but a quota file was present, return file reference
	if firstUsableQuotaFile != "" {
		return &MetaAuth{
			Source:    fmt.Sprintf("quota-file (%s)", filepath.Base(firstUsableQuotaFile)),
			QuotaFile: firstUsableQuotaFile,
		}, nil
	}

	return nil, ErrNoMetaAuth
}
