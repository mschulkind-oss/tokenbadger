package collect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
)

const skipChunk = 1 << 20

// tracked is the collector's in-memory view of one cursor.
type tracked struct {
	cur   ledger.Cursor
	work  bool  // something to read
	reset bool  // the next Apply carries Reset
	dirty bool  // cursor differs from the stored row
	mtime int64 // last seen modification time

	attached bool   // under an active root
	native   bool   // under a native root
	base     string // canonical approved base
	project  string // first component under the root
	fallback string // pi session from the path
	source   event.Source
	idPrefix string // pi fork: the parent session its copied rows are keyed by
}

// auxiliary reports a usage log beside the history: read after transcripts, never naming the file's session.
func (t *tracked) auxiliary() bool {
	return t.source != event.SourceHistory
}

func (c *Collector) add(t *tracked) {
	c.files[t.cur.ID] = t
	c.byKey[devIno{t.cur.Dev, t.cur.Ino}] = t.cur.ID
	c.byPath[t.cur.Path] = t.cur.ID
}

func (c *Collector) lookup(id devIno) *tracked {
	if n, ok := c.byKey[id]; ok {
		return c.files[n]
	}
	return nil
}

func (c *Collector) attach(t *tracked) {
	ar, rel := relUnder(c.roots, t.cur.Path)
	if ar == nil || len(rel) == 0 {
		t.attached = false
		return
	}
	t.attached, t.native, t.base, t.project = true, ar.Workspace == "", ar.base, rel[0]
	t.source, t.idPrefix = sourceOf(ar, rel)
	if t.cur.Harness == event.Pi {
		t.fallback = piFallbackSession(rel)
	} else {
		t.fallback = ""
	}
}

// flush stores a changed cursor unless the caller is about to Apply it.
func (t *tracked) flush(ctx context.Context, c *Collector, skip bool) error {
	if !t.dirty || skip {
		return nil
	}
	if err := c.commit(ctx); err != nil {
		return err
	}
	stored, _, err := c.store.PutCursor(ctx, t.cur)
	if err != nil {
		return err
	}
	if stored.Workspace != "" {
		t.cur.Workspace = stored.Workspace
	}
	t.dirty = false
	return nil
}

func (c *Collector) isRecent(t *tracked) bool {
	return t.mtime >= c.now().Add(-RecentWindow).UnixNano()
}

// readable opens a tracked file after re-checking containment and identity.
func (c *Collector) readable(ctx context.Context, t *tracked) (*os.File, os.FileInfo, bool, error) {
	if !t.attached {
		t.work = false
		return nil, nil, false, nil
	}
	if canon, err := canonical(t.cur.Path); err != nil || !within(canon, t.base) {
		code := codeOutsideRoot
		if err != nil {
			code = codeUnreadable
		}
		return nil, nil, false, c.markError(ctx, t, code)
	}
	f, err := c.open(t.cur.Path)
	if err != nil {
		return nil, nil, false, c.markError(ctx, t, codeUnreadable)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, false, c.markError(ctx, t, codeUnreadable)
	}
	if id, ok := statIDs(fi); !ok || id.dev != t.cur.Dev || id.ino != t.cur.Ino || !fi.Mode().IsRegular() {
		f.Close()
		t.work = false
		c.requeue(t.cur.Path)
		return nil, nil, false, nil
	}
	return f, fi, true, nil
}

// step reads one bounded step of a transcript and queues it to commit; it reports the file's end.
func (c *Collector) step(ctx context.Context, t *tracked) (bool, error) {
	if t.cur.Kind == ledger.SidecarKind {
		return true, c.sidecar(ctx, t)
	}
	f, fi, ok, err := c.readable(ctx, t)
	if !ok {
		return true, err
	}
	defer f.Close()
	size := fi.Size()
	cur := t.cur
	if size < cur.Consumed {
		t.work = false
		c.requeue(cur.Path)
		return true, nil
	}
	chunk, next, oversize, done, err := c.readLines(f, cur.Consumed, size)
	if err != nil {
		return true, c.markError(ctx, t, codeUnreadable)
	}
	if cur.Consumed == 0 && cur.HeadLen == 0 && len(chunk) > 0 {
		n := min(int64(len(chunk)), headMax, size)
		sum := sha256.Sum256(chunk[:n])
		cur.HeadHash, cur.HeadLen = sum[:], n
	}
	if cur.Consumed == 0 {
		cur.Carried = event.Carried{} // a read from byte 0 starts with nothing carried, however the cursor got there
	}
	var lines []event.Line
	if oversize {
		lines = []event.Line{{Skip: event.SkipOversize}}
	} else {
		lines = c.extract(&cur, t, chunk)
	}
	if t.native && cur.Workspace == "" && t.source != event.SourceCloudUsage {
		if t.auxiliary() {
			cur.Workspace = c.sessionLabel(cur.Harness, firstSession(lines), t.project)
		} else {
			cur.Workspace = c.label(f, t, lines, next, size)
		}
	}
	for _, l := range lines {
		switch l.Skip {
		case event.SkipSynthetic:
			cur.Skips.Synthetic++
		case event.SkipAPIError:
			cur.Skips.APIError++
		case event.SkipMalformed:
			cur.Skips.Malformed++
		case event.SkipOversize:
			cur.Skips.Oversize++
		case event.SkipIncomplete:
			cur.Skips.Incomplete++
		case event.SkipOther:
			cur.Skips.Other++
		}
	}
	cur.Consumed, cur.Size, cur.MtimeNS = next, size, fi.ModTime().UnixNano()
	cur.State, cur.ErrorCode = ledger.Behind, ""
	if done {
		cur.State = ledger.Current
	}
	c.enqueue(t, ledger.Batch{Cursor: cur, Reset: t.reset, Lines: keep(lines)}, next-t.cur.Consumed)
	t.cur, t.reset, t.dirty, t.work = cur, false, false, !done
	t.mtime = cur.MtimeNS
	return done, nil
}

// readLines returns complete lines from off, the offset after them, whether one line
// was skipped as oversize, and whether no complete line remains before size.
func (c *Collector) readLines(f *os.File, off, size int64) (chunk []byte, next int64, oversize, done bool, err error) {
	avail := size - off
	if avail <= 0 {
		return nil, off, false, true, nil
	}
	n := min(avail, StepBytes)
	buf := make([]byte, n)
	if err := c.readAt(f, buf, off); err != nil {
		return nil, off, false, true, err
	}
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		return buf[:i+1], off + int64(i) + 1, false, n == avail, nil
	}
	if n == avail {
		return nil, off, false, true, nil
	}
	// one line longer than a step: read on to MaxLine
	for int64(len(buf)) < avail && int64(len(buf)) <= MaxLine {
		m := min(avail-int64(len(buf)), int64(skipChunk), MaxLine+1-int64(len(buf)))
		more := make([]byte, m)
		if err := c.readAt(f, more, off+int64(len(buf))); err != nil {
			return nil, off, false, true, err
		}
		start := len(buf)
		buf = append(buf, more...)
		if i := bytes.IndexByte(more, '\n'); i >= 0 {
			end := int64(start + i + 1)
			return buf[:end], off + end, false, off+end >= size, nil
		}
	}
	if int64(len(buf)) <= MaxLine {
		return nil, off, false, true, nil
	}
	// over MaxLine: skip to the newline without keeping the bytes
	pos := off + int64(len(buf))
	buf = nil
	skip := make([]byte, skipChunk)
	for pos < size {
		m := min(size-pos, int64(skipChunk))
		if err := c.readAt(f, skip[:m], pos); err != nil {
			return nil, off, false, true, err
		}
		if i := bytes.IndexByte(skip[:m], '\n'); i >= 0 {
			return nil, pos + int64(i) + 1, true, pos+int64(i)+1 >= size, nil
		}
		pos += m
	}
	return nil, off, false, true, nil
}

func (c *Collector) readAt(f *os.File, buf []byte, off int64) error {
	n, err := f.ReadAt(buf, off)
	c.res.BytesRead += int64(n)
	if err != nil && !(errors.Is(err, io.EOF) && n == len(buf)) {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return nil
}

// fileContext is what the extractor needs before a line is decoded.
func fileContext(cur *ledger.Cursor, t *tracked) event.FileContext {
	fc := event.FileContext{Harness: cur.Harness, Session: cur.Session, Agent: cur.Agent, Subagent: cur.Subagent,
		Source: t.source, IDPrefix: t.idPrefix}
	if cur.Harness == event.Pi {
		fc.Agent = ""
		if fc.Session == "" {
			fc.Session = t.fallback
		}
		if t.source == event.SourceHistory {
			fc.Carry = &cur.Carried
		}
	} else if cur.Harness == event.Antigravity && t.source == event.SourceHistory {
		fc.Carry = &cur.Carried
	}
	return fc
}

func extractor(h event.Harness, src event.Source) func(event.FileContext, []byte) event.Line {
	switch src {
	case event.SourceCloudUsage:
		return extract.CloudUsageLine
	case event.SourceAutoMode:
		return extract.PiAutoModeLine
	case event.SourceRecap:
		return extract.PiRecapLine
	case event.SourceWorkControl:
		return extract.PiWorkControlLine
	}
	switch h {
	case event.Pi:
		return extract.PiLine
	case event.Antigravity:
		return extract.AntigravityLine
	default:
		return extract.ClaudeLine
	}
}

// extract decodes every complete line of chunk; a pi header found here names the session.
func (c *Collector) extract(cur *ledger.Cursor, t *tracked, chunk []byte) []event.Line {
	fn := extractor(cur.Harness, t.source)
	run := func(fc event.FileContext) []event.Line {
		var out []event.Line
		for rest := chunk; len(rest) > 0; {
			i := bytes.IndexByte(rest, '\n')
			if i < 0 {
				break
			}
			line := bytes.TrimSuffix(rest[:i], []byte{'\r'})
			rest = rest[i+1:]
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			out = append(out, fn(fc, line))
		}
		return out
	}
	fc := fileContext(cur, t)
	carried := cur.Carried // the second run below must start from the same carried model
	lines := run(fc)
	if cur.Harness != event.Pi || cur.Session != "" || (t.auxiliary() && t.source != event.SourceAutoMode) {
		return lines
	}
	for _, l := range lines {
		if l.Header != nil && l.Header.Session != "" {
			cur.Session, cur.Subagent = l.Header.Session, l.Header.ParentSession != ""
			if nfc := fileContext(cur, t); nfc != fc {
				cur.Carried = carried
				lines = run(nfc)
			}
			return lines
		}
	}
	if len(lines) > 0 {
		cur.Session = fc.Session
	}
	return lines
}

func keep(lines []event.Line) []event.Line {
	out := lines[:0:0]
	for _, l := range lines {
		if len(l.Responses)+len(l.Launches)+len(l.Results)+len(l.Records) > 0 || l.Header != nil || l.Skip != event.SkipNone {
			out = append(out, l)
		}
	}
	return out
}

// label is a native file's workspace: the registered workspace holding its first working directory, else its project directory.
func (c *Collector) label(f *os.File, t *tracked, lines []event.Line, next, size int64) string {
	cwd := firstCwd(lines)
	if cwd == "" && next < size {
		cwd = c.probeCwd(f, t, next, size)
	}
	if cwd != "" {
		if w := containing(c.workspaces(), cwd); w != "" {
			return w
		}
	}
	return t.project
}

// sessionLabel is the label already given to a transcript of the session, else fallback.
func (c *Collector) sessionLabel(h event.Harness, session, fallback string) string {
	best := ""
	for _, o := range c.files {
		if o.cur.Kind == ledger.Transcript && o.cur.Harness == h && o.cur.Session == session && o.cur.Workspace != "" {
			if best == "" || (o.cur.Agent == "" && o.cur.Workspace < best) {
				best = o.cur.Workspace
			}
		}
	}
	if best == "" {
		return fallback
	}
	return best
}

func firstSession(lines []event.Line) string {
	for _, l := range lines {
		for _, r := range l.Records {
			return r.Session
		}
		for _, r := range l.Responses {
			return r.Run.Session
		}
	}
	return ""
}

func firstCwd(lines []event.Line) string {
	for _, l := range lines {
		if l.Cwd != "" {
			return l.Cwd
		}
		if l.Header != nil && l.Header.Cwd != "" {
			return l.Header.Cwd
		}
	}
	return ""
}

// probeCwd reads past the step for the first working directory, keeping nothing else.
func (c *Collector) probeCwd(f *os.File, t *tracked, off, size int64) string {
	cur := t.cur
	for off < size {
		chunk, next, _, _, err := c.readLines(f, off, size)
		if err != nil || next == off {
			return ""
		}
		if cwd := firstCwd(c.extract(&cur, t, chunk)); cwd != "" {
			return cwd
		}
		off = next
	}
	return ""
}

func containing(workspaces []string, cwd string) string {
	cwd = filepath.Clean(cwd)
	best := ""
	for _, w := range workspaces {
		if w == "" {
			continue
		}
		cw := filepath.Clean(w)
		if within(cwd, cw) && len(cw) > len(best) {
			best = w
		}
	}
	return best
}

// sidecar reads one sidecar whole and queues it to commit.
func (c *Collector) sidecar(ctx context.Context, t *tracked) error {
	f, fi, ok, err := c.readable(ctx, t)
	if !ok {
		return err
	}
	defer f.Close()
	t.work = false
	if fi.Size() > SidecarMax {
		return c.markError(ctx, t, codeSidecarLarge)
	}
	body, err := io.ReadAll(io.LimitReader(f, SidecarMax+1))
	c.res.BytesRead += int64(len(body))
	if err != nil {
		return c.markError(ctx, t, codeUnreadable)
	}
	if int64(len(body)) > SidecarMax {
		return c.markError(ctx, t, codeSidecarLarge)
	}
	sc, err := extract.ClaudeSidecar(fileContext(&t.cur, t), body)
	if err != nil {
		code := extract.ErrSidecar.Error()
		if !errors.Is(err, extract.ErrSidecar) {
			code = strings.SplitN(err.Error(), ":", 2)[0]
		}
		return c.markError(ctx, t, code)
	}
	cur := t.cur
	if t.native && cur.Workspace == "" && t.source != event.SourceCloudUsage {
		cur.Workspace = c.sessionLabel(cur.Harness, cur.Session, t.project)
	}
	cur.Consumed, cur.Size, cur.MtimeNS = int64(len(body)), fi.Size(), fi.ModTime().UnixNano()
	cur.State, cur.ErrorCode = ledger.Current, ""
	c.enqueue(t, ledger.Batch{Cursor: cur, Reset: t.reset, Sidecar: &sc}, int64(len(body)))
	t.cur, t.reset, t.dirty = cur, false, false
	t.mtime = cur.MtimeNS
	return nil
}
