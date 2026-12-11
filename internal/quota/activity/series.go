package activity

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Series is the retained quota readings as arrays for charting: per account one list of reading times, and
// per window the reported percentage at each of them, where the reported reset time changed, and the
// recorded edges. It holds only what a provider reported; it derives no usage.
type Series struct {
	SchemaVersion int           `json:"schemaVersion"`
	GeneratedAt   time.Time     `json:"generatedAt"`
	Range         SeriesRange   `json:"range"`
	RetentionDays int           `json:"retentionDays"`
	Truncated     bool          `json:"truncated"` // the journal held more than could be read
	Accounts      []SeriesEntry `json:"accounts"`
}

// SeriesRange is the requested half-open range; a null end is open.
type SeriesRange struct {
	From *time.Time `json:"from"`
	To   *time.Time `json:"to"`
}

// SeriesEntry is one account's successful readings, oldest first.
type SeriesEntry struct {
	Provider     string         `json:"provider"`
	AccountKey   string         `json:"accountKey"`
	AccountLabel string         `json:"accountLabel"`
	At           []time.Time    `json:"at"`
	Windows      []SeriesWindow `json:"windows"`
}

// SeriesWindow is one window's values, aligned by index with the account's At.
type SeriesWindow struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Percent is the reported utilization at each reading; null where the reading did not report this window.
	Percent []*float64 `json:"percent"`
	// Resets lists, in order, the reading index from which each reported reset time holds. A new entry is a
	// reset edge: the window rolled over or the provider moved its reset time.
	Resets []SeriesReset `json:"resets"`
	// Edges are the changes recorded against the previous successful reading, by reading index.
	Edges []SeriesEdge `json:"edges"`
}

// SeriesReset is a reset time and the first reading index that reported it.
type SeriesReset struct {
	Index    int        `json:"index"`
	ResetsAt *time.Time `json:"resetsAt"`
}

// SeriesEdge is one recorded edge at a reading.
type SeriesEdge struct {
	Index            int      `json:"index"`
	Kind             string   `json:"kind"`
	UtilizationDelta *float64 `json:"utilizationDelta"`
}

func canonicalDarwinSystemRoot(path string) string {
	if runtime.GOOS != "darwin" {
		return path
	}
	for _, root := range []string{"/var", "/tmp", "/etc"} {
		if path == root {
			return "/private" + root
		}
		if strings.HasPrefix(path, root+"/") {
			return "/private" + path
		}
	}
	return path
}

// safeJournal opens the retained journal at dir when every path component is a real directory.
func safeJournal(dir string) (*journal, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, false
	}
	abs = canonicalDarwinSystemRoot(abs)
	cur := string(filepath.Separator)
	for _, p := range strings.Split(abs, string(filepath.Separator)) {
		if p == "" {
			continue
		}
		cur = filepath.Join(cur, p)
		info, e := os.Lstat(cur)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, false
		}
	}
	return &journal{dir: abs}, true
}

// ReadSeries reads the retained readings in [from, to) without locks, credentials, directory creation or
// network requests, like ReadRetained. window limits the answer to one window id; empty keeps them all.
// labels are the owner-set window labels.
func ReadSeries(dir string, now time.Time, from, to *time.Time, window string, labels map[string]string) Series {
	out := Series{SchemaVersion: SchemaVersion, GeneratedAt: now.UTC(), Range: SeriesRange{From: from, To: to},
		RetentionDays: RetentionDays, Accounts: []SeriesEntry{}}
	j, ok := safeJournal(dir)
	if !ok {
		return out
	}
	obs, err := j.replay(now)
	if err != nil {
		return out
	}
	out.Truncated = j.truncated
	index := map[string]int{}
	windows := map[string]map[string]int{}
	for _, o := range obs {
		if o.Status != "ok" || (from != nil && o.ObservedAt.Before(*from)) || (to != nil && !o.ObservedAt.Before(*to)) {
			continue
		}
		ai, seen := index[o.AccountKey]
		if !seen {
			ai = len(out.Accounts)
			index[o.AccountKey] = ai
			windows[o.AccountKey] = map[string]int{}
			out.Accounts = append(out.Accounts, SeriesEntry{Provider: o.Provider, AccountKey: o.AccountKey, At: []time.Time{}, Windows: []SeriesWindow{}})
		}
		acct := &out.Accounts[ai]
		acct.AccountLabel = o.AccountLabel
		i := len(acct.At)
		acct.At = append(acct.At, o.ObservedAt.UTC())
		for _, w := range relabeled(o.Windows, labels) {
			if w.UtilizationPercent == nil || (window != "" && w.ID != window) {
				continue
			}
			wi, seen := windows[o.AccountKey][w.ID]
			if !seen {
				wi = len(acct.Windows)
				windows[o.AccountKey][w.ID] = wi
				acct.Windows = append(acct.Windows, SeriesWindow{ID: w.ID, Percent: []*float64{}, Resets: []SeriesReset{}, Edges: []SeriesEdge{}})
			}
			sw := &acct.Windows[wi]
			sw.Label = w.Label
			for len(sw.Percent) < i {
				sw.Percent = append(sw.Percent, nil)
			}
			sw.Percent = append(sw.Percent, w.UtilizationPercent)
			if n := len(sw.Resets); n == 0 || !sameReset(sw.Resets[n-1].ResetsAt, w.ResetsAt) {
				sw.Resets = append(sw.Resets, SeriesReset{Index: i, ResetsAt: w.ResetsAt})
			}
		}
		for _, e := range o.Edges {
			if e.WindowID == nil {
				continue
			}
			if wi, ok := windows[o.AccountKey][*e.WindowID]; ok {
				sw := &acct.Windows[wi]
				sw.Edges = append(sw.Edges, SeriesEdge{Index: i, Kind: e.Kind, UtilizationDelta: e.UtilizationDelta})
			}
		}
	}
	for a := range out.Accounts {
		acct := &out.Accounts[a]
		for w := range acct.Windows {
			for len(acct.Windows[w].Percent) < len(acct.At) {
				acct.Windows[w].Percent = append(acct.Windows[w].Percent, nil)
			}
		}
	}
	return out
}

// sameReset reports whether two reported reset times are the same to the second, as compareWindows judges.
func sameReset(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(a.Sub(*b).Seconds()) <= 1
}
