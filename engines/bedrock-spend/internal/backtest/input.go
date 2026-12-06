package backtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

type safeError string

func (e safeError) Error() string { return string(e) }
func fail(code string) error      { return safeError(code) }

var labelPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func label(s string) bool { return labelPattern.MatchString(s) }
func safeReference(s string) string {
	if label(s) {
		return s
	}
	return digest([]byte(s))
}
func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func validProvenance(p provenance) bool {
	_, e := timeParse(p.DeclaredAt)
	return e == nil && p.Reference != "" && p.Verification == assertion
}
func projectProvenance(p provenance) provenance { p.Reference = safeReference(p.Reference); return p }
func validDimensions(d dimensions) bool {
	return label(d.Model) && label(d.Route) && label(d.Tier) && label(d.BillingRegion) && (d.Operation == "" || label(d.Operation)) && (d.Allocation == "" || label(d.Allocation)) && (d.CallerRegion == "" || label(d.CallerRegion)) && (d.DestinationRegion == "" || label(d.DestinationRegion))
}
func loadScope(r *inputs, name string) (scope, string, error) {
	var s scope
	h, e := r.json(name, maxRecord, &s)
	if e != nil {
		return s, h, e
	}
	if s.Version != 1 || s.Kind != "offline-billing-scope" || !validProvenance(s.Provenance) {
		return s, h, fail("invalid-schema")
	}
	if _, _, e = s.Interval.times(); e != nil {
		return s, h, e
	}
	roots := len(s.LocalScope.WorkspaceRoots)
	for _, v := range s.LocalScope.NativeRoots {
		roots += len(v)
	}
	if roots == 0 || len(s.Bindings)+len(s.Meters) > maxKeys {
		return s, h, fail("invalid-schema")
	}
	for _, b := range s.Bindings {
		if !label(b.Label) || b.Label == b.UsageAccount || b.UsageAccount == "" || !validProvenance(b.Provenance) {
			return s, h, fail("invalid-schema")
		}
	}
	for _, m := range s.Meters {
		if !validProvenance(m.Provenance) || !validProvenance(m.UnitProvenance) {
			return s, h, fail("invalid-schema")
		}
		if m.TokenMultiplier != "" {
			v, e := decimal(m.TokenMultiplier)
			if e != nil {
				return s, h, e
			}
			if v.Sign() <= 0 {
				return s, h, fail("invalid-schema")
			}
		}
	}
	return s, h, nil
}
func uniqueJSON(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var value func(int) error
	value = func(depth int) error {
		if depth > 64 {
			return fail("bound-exceeded")
		}
		t, e := d.Token()
		if e != nil {
			return fail("invalid-schema")
		}
		if v, ok := t.(json.Delim); ok {
			switch v {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					t, e := d.Token()
					k, ok := t.(string)
					if e != nil || !ok || seen[k] {
						return fail("invalid-schema")
					}
					seen[k] = true
					if e = value(depth + 1); e != nil {
						return e
					}
				}
			case '[':
				for d.More() {
					if e = value(depth + 1); e != nil {
						return e
					}
				}
			default:
				return fail("invalid-schema")
			}
			_, e = d.Token()
			if e != nil {
				return fail("invalid-schema")
			}
		}
		return nil
	}
	if e := value(0); e != nil {
		return e
	}
	if _, e := d.Token(); e != io.EOF {
		return fail("invalid-schema")
	}
	return nil
}

type fileIdentity struct {
	info     os.FileInfo
	hash     string
	database bool
}
type inputs struct {
	ctx            context.Context
	root           *os.Root
	identities     map[string]fileIdentity
	bytes, decoded int64
	rows           int
	keys           int
}

func owned(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
func safeDirectory(path string, private bool) (*os.Root, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return nil, fail("invalid-path")
	}
	current := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(abs, string(filepath.Separator)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		st, e := os.Lstat(current)
		if e != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return nil, fail("invalid-path")
		}
	}
	st, e := os.Lstat(abs)
	if e != nil || !owned(st) || private && st.Mode().Perm() != 0700 {
		return nil, fail("private-permissions")
	}
	r, e := os.OpenRoot(abs)
	if e != nil {
		return nil, fail("input-unavailable")
	}
	return r, nil
}
func openInputs(ctx context.Context, path string) (*inputs, error) {
	root, e := safeDirectory(path, false)
	if e != nil {
		return nil, e
	}
	return &inputs{ctx: ctx, root: root, identities: map[string]fileIdentity{}}, nil
}
func validPath(name string) bool {
	return name != "." && filepath.IsLocal(name) && filepath.Clean(name) == name
}
func (r *inputs) open(name string) (*os.File, error) {
	if e := r.ctx.Err(); e != nil {
		return nil, fail("canceled")
	}
	if !validPath(name) {
		return nil, fail("invalid-path")
	}
	parts := strings.Split(name, string(filepath.Separator))
	for i := range parts {
		st, e := r.root.Lstat(filepath.Join(parts[:i+1]...))
		if e != nil {
			return nil, fail("input-unavailable")
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, fail("invalid-path")
		}
	}
	f, e := r.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, fail("input-unavailable")
	}
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || !owned(st) {
		f.Close()
		return nil, fail("invalid-path")
	}
	if prior, ok := r.identities[name]; ok {
		if !sameInfo(prior.info, st) {
			f.Close()
			return nil, fail("input-changed")
		}
	} else {
		r.bytes += st.Size()
		if r.bytes > maxBytes {
			f.Close()
			return nil, fail("bound-exceeded")
		}
		r.identities[name] = fileIdentity{info: st}
	}
	return f, nil
}
func sameInfo(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime() == b.ModTime()
}
func (r *inputs) read(name string, limit int64) ([]byte, string, error) {
	f, e := r.open(name)
	if e != nil {
		return nil, "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil {
		return nil, "", fail("input-unavailable")
	}
	if int64(len(b)) > limit {
		return nil, "", fail("bound-exceeded")
	}
	r.decoded += int64(len(b))
	if r.decoded > maxBytes {
		return nil, "", fail("bound-exceeded")
	}
	h := digest(b)
	id := r.identities[name]
	id.hash = h
	r.identities[name] = id
	return b, h, nil
}
func (r *inputs) json(name string, limit int64, out any) (string, error) {
	b, h, e := r.read(name, limit)
	if e != nil {
		return h, e
	}
	if e = uniqueJSON(b); e != nil {
		return h, e
	}
	if limit > maxRecord {
		var raw map[string]json.RawMessage
		if json.Unmarshal(b, &raw) != nil {
			return h, fail("invalid-schema")
		}
		if cohorts := raw["cohorts"]; len(cohorts) > 0 {
			var records []json.RawMessage
			if json.Unmarshal(cohorts, &records) != nil {
				return h, fail("invalid-schema")
			}
			if len(records) > maxKeys {
				return h, fail("bound-exceeded")
			}
			for _, record := range records {
				if len(record) > maxRecord {
					return h, fail("bound-exceeded")
				}
			}
		}
	}
	if e = json.Unmarshal(b, out); e != nil {
		return h, fail("invalid-schema")
	}
	return h, nil
}
func (r *inputs) verify() error {
	for name, id := range r.identities {
		if id.database {
			if err := noSidecars(r, name); err != nil {
				return err
			}
		}
		f, e := r.open(name)
		if e != nil {
			return e
		}
		h := sha256.New()
		_, e = io.Copy(h, &contextReader{ctx: r.ctx, r: f})
		st, se := f.Stat()
		f.Close()
		if e != nil || se != nil || !sameInfo(id.info, st) || id.hash != "" && id.hash != fmt.Sprintf("%x", h.Sum(nil)) {
			return fail("input-changed")
		}
		pathInfo, e := r.root.Lstat(name)
		if e != nil || !sameInfo(id.info, pathInfo) {
			return fail("input-changed")
		}
	}
	// Recheck after every tracked file read, immediately before publication.
	for name, id := range r.identities {
		if id.database {
			if err := noSidecars(r, name); err != nil {
				return err
			}
		}
	}
	return nil
}
func (r *inputs) key() error {
	r.keys++
	if r.keys > maxKeys {
		return fail("bound-exceeded")
	}
	return nil
}
func (r *inputs) row() error {
	r.rows++
	if r.rows > maxRows {
		return fail("bound-exceeded")
	}
	if r.ctx.Err() != nil {
		return fail("canceled")
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *contextReader) Read(b []byte) (int, error) {
	if c.ctx.Err() != nil {
		return 0, fail("canceled")
	}
	return c.r.Read(b)
}
