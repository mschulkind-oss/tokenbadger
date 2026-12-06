package backtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
)

type limitedWriter struct {
	w io.Writer
	n int64
}

func (w *limitedWriter) Write(b []byte) (int, error) {
	if w.n+int64(len(b)) > maxBytes {
		return 0, fail("bound-exceeded")
	}
	n, e := w.w.Write(b)
	w.n += int64(n)
	return n, e
}
func publish(ctx context.Context, dir, name string, value any) error {
	switch v := value.(type) {
	case estimate:
		for _, c := range v.Cohorts {
			b, e := json.Marshal(c)
			if e != nil {
				return fail("invalid-schema")
			}
			if len(b) > maxRecord {
				return fail("bound-exceeded")
			}
		}
	case comparison:
		for _, c := range v.Cohorts {
			b, e := json.Marshal(c)
			if e != nil {
				return fail("invalid-schema")
			}
			if len(b) > maxRecord {
				return fail("bound-exceeded")
			}
		}
	}
	if !validPath(name) || name == "" {
		return fail("invalid-path")
	}
	r, e := safeDirectory(dir, true)
	if e != nil {
		return e
	}
	defer r.Close()
	// Only a single filename is accepted; no output-directory creation or traversal.
	if name != basename(name) {
		return fail("invalid-path")
	}
	if _, e = r.Lstat(name); e == nil {
		return fail("output-exists")
	}
	if !os.IsNotExist(e) {
		return fail("output-unavailable")
	}
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return fail("output-unavailable")
	}
	tmp := ".billing-" + hex.EncodeToString(nonce[:])
	f, e := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return fail("output-unavailable")
	}
	defer r.Remove(tmp)
	defer f.Close()
	if e = f.Chmod(0600); e != nil {
		return fail("output-unavailable")
	}
	enc := json.NewEncoder(&limitedWriter{w: &contextWriter{ctx: ctx, w: f}})
	enc.SetIndent("", "  ")
	if e = enc.Encode(value); e != nil {
		if safe, ok := e.(safeError); ok {
			return safe
		}
		return fail("output-unavailable")
	}
	if e = f.Sync(); e != nil {
		return fail("output-unavailable")
	}
	if ctx.Err() != nil {
		return fail("canceled")
	}
	// Hard-link creation is atomic and cannot overwrite a concurrent destination.
	if e = r.Link(tmp, name); e != nil {
		if os.IsExist(e) {
			return fail("output-exists")
		}
		return fail("output-unavailable")
	}
	return nil
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (w *contextWriter) Write(b []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, fail("canceled")
	}
	return w.w.Write(b)
}
