package activity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const maxCredentials = 64 << 10

type credentialSource struct{ path, key, label string }
type credential struct {
	AccessToken string          `json:"accessToken"`
	ExpiresAt   json.RawMessage `json:"expiresAt"`
}

func resolveClaudeConfigDir(options Options) string {
	if options.ClaudeConfigDir != "" {
		return options.ClaudeConfigDir
	}
	return os.Getenv("CLAUDE_CONFIG_DIR")
}

func credentialRoots(options Options) []string {
	roots := append([]string(nil), options.WorkspaceRoots...)
	if config := resolveClaudeConfigDir(options); config != "" {
		roots = append(roots, config)
	}
	return roots
}

func discover(options Options) ([]credentialSource, []Diagnostic) {
	home := options.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	config := resolveClaudeConfigDir(options)
	if config == "" && home != "" {
		config = filepath.Join(home, ".claude")
	}
	var dirs []string
	if config != "" {
		dirs = append(dirs, config)
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".local/share/yolo-jail/home/.claude-shared-credentials"), filepath.Join(home, ".claude"))
	}
	for _, root := range options.WorkspaceRoots {
		if root != "" {
			dirs = append(dirs, filepath.Join(root, ".claude"))
		}
	}
	var candidates []credentialSource
	seen := map[string]bool{}
	var diagnostics []Diagnostic
	for _, dir := range dirs {
		path, err := filepath.Abs(filepath.Join(dir, ".credentials.json"))
		if err != nil {
			continue
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err == nil {
			path = canonical
		} else if parent, parentErr := filepath.EvalSymlinks(filepath.Dir(path)); parentErr == nil {
			path = filepath.Join(parent, filepath.Base(path))
		}
		if seen[path] {
			continue
		}
		seen[path] = true
		if len(candidates) >= 16 {
			diagnostics = append(diagnostics, Diagnostic{Code: "credential-candidate-limit", Count: 1})
			break
		}
		sum := sha256.Sum256([]byte(path))
		idx := len(candidates) + 1
		candidates = append(candidates, credentialSource{path: path, key: "claude-" + hex.EncodeToString(sum[:12]), label: "Claude credential source " + itoa(idx)})
	}
	return candidates, diagnostics
}

// ReadClaudeCredentials discovers local Claude OAuth credentials in read-only
// mode without ever refreshing tokens. It returns the first valid access token
// found, or an empty string and a status reason ("credentials_missing",
// "credentials_expired", or "credentials_invalid").
func ReadClaudeCredentials(options Options, now time.Time) (string, string) {
	if now.IsZero() {
		now = time.Now()
	}
	home := options.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	sources, _ := discover(options)
	roots := credentialRoots(options)
	lastStatus := "credentials_missing"
	for _, src := range sources {
		tok, status := readCredential(src, home, roots, now)
		if status == "ok" && tok != "" {
			return tok, "ok"
		}
		if status != "credentials_missing" {
			lastStatus = status
		}
	}
	return "", lastStatus
}

func readCredential(src credentialSource, home string, roots []string, now time.Time) (string, string) {
	resolved, err := filepath.EvalSymlinks(src.path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "credentials_missing"
		}
		return "", "credentials_invalid"
	}
	allowed := append([]string{}, roots...)
	if home != "" {
		allowed = append(allowed, home)
	}
	if !withinAny(resolved, allowed) {
		return "", "credentials_invalid"
	}
	f, err := openReadNoFollow(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "credentials_missing"
		}
		return "", "credentials_invalid"
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() {
		return "", "credentials_invalid"
	}
	st, ok := before.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Getuid()) || before.Mode().Perm()&0022 != 0 || st.Nlink != 1 {
		return "", "credentials_invalid"
	}
	pathInfo, err := os.Stat(resolved)
	if err != nil {
		return "", "credentials_invalid"
	}
	pathStat, ok := pathInfo.Sys().(*syscall.Stat_t)
	if !ok || pathStat.Dev != st.Dev || pathStat.Ino != st.Ino {
		return "", "credentials_invalid"
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCredentials+1))
	if err != nil || len(data) > maxCredentials {
		return "", "credentials_invalid"
	}
	var envelope struct {
		OAuth *credential `json:"claudeAiOauth"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.OAuth == nil {
		return "", "credentials_invalid"
	}
	parsed := *envelope.OAuth
	if parsed.AccessToken == "" || len(parsed.AccessToken) > 4096 {
		return "", "credentials_invalid"
	}
	for _, c := range parsed.AccessToken {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("._~-", c)) {
			return "", "credentials_invalid"
		}
	}
	if len(parsed.ExpiresAt) != 0 && string(parsed.ExpiresAt) != "null" {
		var expiry float64
		if json.Unmarshal(parsed.ExpiresAt, &expiry) != nil {
			return "", "credentials_invalid"
		}
		if expiry > 1e12 {
			expiry /= 1000
		}
		if expiry <= float64(now.Unix()) {
			return "", "credentials_expired"
		}
	}
	return parsed.AccessToken, "ok"
}

func withinAny(path string, roots []string) bool {
	p, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	for _, root := range roots {
		r, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		r, err = filepath.Abs(r)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(r, p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := [20]byte{}
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
