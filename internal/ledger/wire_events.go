package ledger

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

const (
	// MaxWireLineBytes is the maximum length of a single wire-usage JSONL line (64 KiB).
	MaxWireLineBytes = 65536
	// WireTimingGrain is the dedicated timing grain for eBPF wire events.
	WireTimingGrain = "ebpf_wire"

	wireIngestBatchSize         = 1000
	wireReconcileWriteBatch     = 500
	wireCursorPrefix            = "wire_cursor:"
	wireReconcileMaxFactMeta    = "wire_reconcile_max_fact_id"
	wireReconcileDirtyFactsMeta = "wire_reconcile_dirty_facts"
)

var (
	ErrWireOversize  = errors.New("wire-line-oversize")
	ErrWireForbidden = errors.New("wire-forbidden-key")
	ErrWireMalformed = errors.New("wire-line-malformed")
)

var forbiddenWireKeys = map[string]struct{}{
	"authorization": {},
	"x-api-key":     {},
	"api_key":       {},
	"apikey":        {},
	"cookie":        {},
	"set-cookie":    {},
	"headers":       {},
	"prompt":        {},
	"messages":      {},
	"body":          {},
	"request_body":  {},
	"response_body": {},
	"completion":    {},
	"content":       {},
	"text":          {},
	"input_text":    {},
	"output_text":   {},
}

var knownWireProviders = map[string]struct{}{
	"anthropic":      {},
	"openai":         {},
	"bedrock":        {},
	"gemini":         {},
	"antigravity":    {},
	"openrouter":     {},
	"deepseek":       {},
	"metamuse":       {},
	"github-copilot": {},
}

// WireEvent is one content-free eBPF wire-observed LLM API call.
type WireEvent struct {
	SchemaVersion    int    `json:"schema_version"`
	EventID          string `json:"event_id"`
	AtMS             int64  `json:"at_ms"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	RequestID        string `json:"request_id"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	ReasoningTokens  int64  `json:"reasoning_tokens"`
	TTFTMS           *int64 `json:"ttft_ms,omitempty"`
	DurationMS       *int64 `json:"duration_ms,omitempty"`
	TimingGrain      string `json:"timing_grain"`
	HTTPStatus       int    `json:"http_status"`
	Host             string `json:"host"`
	Path             string `json:"path"`
	PID              int    `json:"pid"`
	PPID             int    `json:"ppid"`
	Comm             string `json:"comm"`
	Agent            string `json:"agent"`
	CWD              string `json:"cwd"`
	Truncated        bool   `json:"truncated"`
	Priced           bool   `json:"priced"`
	CostPico         int64  `json:"cost_pico"`
	RateID           string `json:"rate_id"`
	MatchedFactID    *int64 `json:"matched_fact_id,omitempty"`
	MatchMethod      string `json:"match_method,omitempty"`
	IngestedAtMS     int64  `json:"ingested_at_ms"`
}

// IngestResult summarizes one Store.IngestWireJSONL run.
type IngestResult struct {
	File             string `json:"file"`
	Missing          bool   `json:"missing"`
	Ingested         int    `json:"ingested"`
	Duplicates       int    `json:"duplicates"`
	SkippedMalformed int    `json:"skipped_malformed"`
	SkippedForbidden int    `json:"skipped_forbidden"`
	SkippedOversize  int    `json:"skipped_oversize"`
}

// ReconcileWireResult summarizes one Store.ReconcileWireEvents run.
type ReconcileWireResult struct {
	MatchedRequestID int `json:"matched_request_id"`
	MatchedHeuristic int `json:"matched_heuristic"`
	UnloggedTotal    int `json:"unlogged_total"`
}

// WireBreakdown is one grouping row in WireCoverageSummary.
type WireBreakdown struct {
	Key              string  `json:"key"`
	Total            int64   `json:"total"`
	Matched          int64   `json:"matched"`
	Unlogged         int64   `json:"unlogged"`
	UnloggedCostPico int64   `json:"unlogged_cost_pico"`
	UnloggedUSD      float64 `json:"unlogged_usd"`
}

// TranscriptWireBreakdown is one grouping row for transcript-to-wire capture coverage.
type TranscriptWireBreakdown struct {
	Key            string  `json:"key"`
	Total          int64   `json:"total"`
	Captured       int64   `json:"captured"`
	Missed         int64   `json:"missed"`
	ZeroToken      int64   `json:"zero_token,omitempty"`
	MissedCostPico int64   `json:"missed_cost_pico"`
	MissedUSD      float64 `json:"missed_usd"`
}

// WireTokenDriftSample records a matched (wire_event, fact) pair whose token counts diverge.
type WireTokenDriftSample struct {
	EventID        string  `json:"event_id"`
	AtMS           int64   `json:"at_ms"`
	Provider       string  `json:"provider"`
	Model          string  `json:"model"`
	Harness        string  `json:"harness"`
	Agent          string  `json:"agent"`
	MatchMethod    string  `json:"match_method"`
	WireInput      int64   `json:"wire_input_tokens"`
	WireOutput     int64   `json:"wire_output_tokens"`
	WireCacheRead  int64   `json:"wire_cache_read_tokens"`
	FactInput      int64   `json:"fact_input_tokens"`
	FactOutput     int64   `json:"fact_output_tokens"`
	FactCacheRead  int64   `json:"fact_cache_read_tokens"`
	InputDelta     int64   `json:"input_delta"`
	OutputDelta    int64   `json:"output_delta"`
	TotalDelta     int64   `json:"total_delta"`
	MaxRelDriftPct float64 `json:"max_rel_drift_pct"`
}

// WireCoverageSummary reports bidirectional wire-vs-local coverage, unlogged spend,
// and matched-pair token drift for a window.
type WireCoverageSummary struct {
	SinceMS                  int64                     `json:"since_ms"`
	UntilMS                  int64                     `json:"until_ms"`
	Total                    int64                     `json:"total"`
	Matched                  int64                     `json:"matched"`
	MatchedRequestID         int64                     `json:"matched_request_id"`
	MatchedHeuristic         int64                     `json:"matched_heuristic"`
	Unlogged                 int64                     `json:"unlogged"`
	CoveragePct              float64                   `json:"coverage_pct"`
	UnloggedCostPico         int64                     `json:"unlogged_cost_pico"`
	UnloggedUSD              float64                   `json:"unlogged_usd"`
	UnpricedUnlogged         int64                     `json:"unpriced_unlogged"`
	ByAgent                  []WireBreakdown           `json:"by_agent"`
	ByProvider               []WireBreakdown           `json:"by_provider"`
	ByModel                  []WireBreakdown           `json:"by_model"`
	TranscriptTotal          int64                     `json:"transcript_total"`
	TranscriptCaptured       int64                     `json:"transcript_captured"`
	TranscriptMissed         int64                     `json:"transcript_missed"`
	TranscriptZeroToken      int64                     `json:"transcript_zero_token,omitempty"`
	WireCapturePct           float64                   `json:"wire_capture_pct"`
	TranscriptMissedCostPico int64                     `json:"transcript_missed_cost_pico"`
	TranscriptMissedUSD      float64                   `json:"transcript_missed_usd"`
	MissedByHarness          []TranscriptWireBreakdown `json:"missed_by_harness"`
	MissedByProvider         []TranscriptWireBreakdown `json:"missed_by_provider"`
	MissedByModel            []TranscriptWireBreakdown `json:"missed_by_model"`
	TokenDriftCount          int64                     `json:"token_drift_count"`
	TokenDriftMaxDelta       int64                     `json:"token_drift_max_delta"`
	TokenDriftSamples        []WireTokenDriftSample    `json:"token_drift_samples"`
}

type rawWireEvent struct {
	SchemaVersion    *int   `json:"schema_version"`
	Schema           *int   `json:"schema"`
	EventID          string `json:"event_id"`
	AtMS             int64  `json:"at_ms"`
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	RequestID        string `json:"request_id"`
	InputTokens      int64  `json:"input_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	ReasoningTokens  int64  `json:"reasoning_tokens"`
	TTFTMS           *int64 `json:"ttft_ms"`
	DurationMS       *int64 `json:"duration_ms"`
	TimingGrain      string `json:"timing_grain"`
	HTTPStatus       int    `json:"http_status"`
	Host             string `json:"host"`
	Path             string `json:"path"`
	PID              int    `json:"pid"`
	PPID             int    `json:"ppid"`
	Comm             string `json:"comm"`
	Agent            string `json:"agent"`
	CWD              string `json:"cwd"`
	Truncated        bool   `json:"truncated"`
}

// ParseWireEventLine validates and normalizes one content-free wire-usage JSONL line.
// It never includes raw line contents in returned errors.
func ParseWireEventLine(line []byte) (WireEvent, error) {
	if len(line) > MaxWireLineBytes {
		return WireEvent{}, ErrWireOversize
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return WireEvent{}, fmt.Errorf("%w: empty line", ErrWireMalformed)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &top); err != nil {
		return WireEvent{}, fmt.Errorf("%w: invalid json", ErrWireMalformed)
	}
	for k := range top {
		lower := strings.ToLower(strings.TrimSpace(k))
		if _, bad := forbiddenWireKeys[lower]; bad {
			return WireEvent{}, fmt.Errorf("%w: %s", ErrWireForbidden, lower)
		}
	}

	var raw rawWireEvent
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return WireEvent{}, fmt.Errorf("%w: invalid field types", ErrWireMalformed)
	}

	if raw.SchemaVersion != nil && *raw.SchemaVersion != 1 {
		return WireEvent{}, fmt.Errorf("%w: unsupported schema_version", ErrWireMalformed)
	}
	if raw.Schema != nil && *raw.Schema != 1 {
		return WireEvent{}, fmt.Errorf("%w: unsupported schema", ErrWireMalformed)
	}

	tg := strings.TrimSpace(raw.TimingGrain)
	if tg == "" {
		tg = WireTimingGrain
	} else if tg != WireTimingGrain {
		return WireEvent{}, fmt.Errorf("%w: unsupported timing_grain", ErrWireMalformed)
	}

	if raw.AtMS <= 0 {
		return WireEvent{}, fmt.Errorf("%w: at_ms must be > 0", ErrWireMalformed)
	}

	prov := strings.ToLower(strings.TrimSpace(raw.Provider))
	if prov == "" {
		return WireEvent{}, fmt.Errorf("%w: provider is required", ErrWireMalformed)
	}
	if _, ok := knownWireProviders[prov]; !ok {
		prov = "unknown"
	}

	model := strings.TrimSpace(raw.Model)
	if model == "" || len(model) > 128 {
		return WireEvent{}, fmt.Errorf("%w: invalid model", ErrWireMalformed)
	}

	eventID := strings.TrimSpace(raw.EventID)
	if len(eventID) > 128 {
		return WireEvent{}, fmt.Errorf("%w: event_id too long", ErrWireMalformed)
	}

	reqID := strings.TrimSpace(raw.RequestID)
	if len(reqID) > 128 {
		return WireEvent{}, fmt.Errorf("%w: request_id too long", ErrWireMalformed)
	}

	if raw.InputTokens < 0 || raw.OutputTokens < 0 || raw.CacheReadTokens < 0 || raw.CacheWriteTokens < 0 || raw.ReasoningTokens < 0 {
		return WireEvent{}, fmt.Errorf("%w: negative token count", ErrWireMalformed)
	}
	if raw.TTFTMS != nil && *raw.TTFTMS < 0 {
		return WireEvent{}, fmt.Errorf("%w: negative ttft_ms", ErrWireMalformed)
	}
	if raw.DurationMS != nil && *raw.DurationMS < 0 {
		return WireEvent{}, fmt.Errorf("%w: negative duration_ms", ErrWireMalformed)
	}
	if raw.HTTPStatus != 0 && (raw.HTTPStatus < 100 || raw.HTTPStatus > 599) {
		return WireEvent{}, fmt.Errorf("%w: invalid http_status", ErrWireMalformed)
	}
	if raw.PID < 0 || raw.PPID < 0 {
		return WireEvent{}, fmt.Errorf("%w: negative pid/ppid", ErrWireMalformed)
	}

	host := strings.TrimSpace(raw.Host)
	if len(host) > 255 || strings.ContainsAny(host, "@/?") {
		return WireEvent{}, fmt.Errorf("%w: invalid host", ErrWireMalformed)
	}

	path := strings.TrimSpace(raw.Path)
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	if len(path) > 256 {
		return WireEvent{}, fmt.Errorf("%w: path too long", ErrWireMalformed)
	}

	comm := strings.TrimSpace(raw.Comm)
	if len(comm) > 64 {
		return WireEvent{}, fmt.Errorf("%w: comm too long", ErrWireMalformed)
	}
	agent := strings.TrimSpace(raw.Agent)
	if len(agent) > 64 {
		return WireEvent{}, fmt.Errorf("%w: agent too long", ErrWireMalformed)
	}
	cwd := strings.TrimSpace(raw.CWD)
	if len(cwd) > 512 {
		return WireEvent{}, fmt.Errorf("%w: cwd too long", ErrWireMalformed)
	}

	if raw.InputTokens == 0 && raw.OutputTokens == 0 && raw.CacheReadTokens == 0 && raw.CacheWriteTokens == 0 && raw.ReasoningTokens == 0 && raw.HTTPStatus < 400 {
		return WireEvent{}, fmt.Errorf("%w: empty usage record", ErrWireMalformed)
	}

	if eventID == "" {
		canonical := fmt.Sprintf("%d|%s|%s|%s|%d|%d|%d|%d|%d|%d",
			raw.AtMS, prov, model, reqID, raw.PID,
			raw.InputTokens, raw.OutputTokens, raw.CacheReadTokens, raw.CacheWriteTokens, raw.ReasoningTokens,
		)
		sum := sha256.Sum256([]byte(canonical))
		eventID = hex.EncodeToString(sum[:])[:32]
	}

	return WireEvent{
		SchemaVersion:    1,
		EventID:          eventID,
		AtMS:             raw.AtMS,
		Provider:         prov,
		Model:            model,
		RequestID:        reqID,
		InputTokens:      raw.InputTokens,
		OutputTokens:     raw.OutputTokens,
		CacheReadTokens:  raw.CacheReadTokens,
		CacheWriteTokens: raw.CacheWriteTokens,
		ReasoningTokens:  raw.ReasoningTokens,
		TTFTMS:           raw.TTFTMS,
		DurationMS:       raw.DurationMS,
		TimingGrain:      tg,
		HTTPStatus:       raw.HTTPStatus,
		Host:             host,
		Path:             path,
		PID:              raw.PID,
		PPID:             raw.PPID,
		Comm:             comm,
		Agent:            agent,
		CWD:              cwd,
		Truncated:        raw.Truncated,
	}, nil
}

type wireCursor struct {
	Dev    uint64 `json:"dev"`
	Ino    uint64 `json:"ino"`
	Offset int64  `json:"offset"`
}

func wireCursorKey(cleanPath string) string {
	sum := sha256.Sum256([]byte(cleanPath))
	return wireCursorPrefix + hex.EncodeToString(sum[:])[:16]
}

func statDevIno(fi os.FileInfo) (uint64, uint64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint64(st.Dev), uint64(st.Ino)
	}
	return 0, 0
}

// IngestWireJSONL incrementally reads complete JSONL lines from path, prices valid events,
// and commits them idempotently with a per-path (dev, ino, offset) cursor in meta.
func (s *Store) IngestWireJSONL(ctx context.Context, path string) (IngestResult, error) {
	cleanPath := filepath.Clean(path)
	res := IngestResult{File: cleanPath}

	f, err := os.OpenFile(cleanPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if os.IsNotExist(err) {
			res.Missing = true
			return res, nil
		}
		return res, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return res, err
	}
	if !fi.Mode().IsRegular() {
		return res, fmt.Errorf("wire file %s is not a regular file", cleanPath)
	}

	dev, ino := statDevIno(fi)
	size := fi.Size()
	cursorKey := wireCursorKey(cleanPath)

	var cur wireCursor
	var hadCursor bool
	var curRaw string
	err = s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, cursorKey).Scan(&curRaw)
	if err == nil {
		if json.Unmarshal([]byte(curRaw), &cur) == nil {
			hadCursor = true
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}

	startOffset := int64(0)
	if hadCursor && cur.Dev == dev && cur.Ino == ino && cur.Offset >= 0 && size >= cur.Offset {
		startOffset = cur.Offset
	}
	if hadCursor && cur.Dev == dev && cur.Ino == ino && startOffset == size {
		return res, nil
	}

	if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
		return res, err
	}

	reader := bufio.NewReaderSize(f, MaxWireLineBytes+2)
	newOffset := startOffset
	batch := make([]WireEvent, 0, wireIngestBatchSize)

	flush := func() error {
		if len(batch) == 0 && newOffset == startOffset && hadCursor {
			return nil
		}
		nowMS := time.Now().UnixMilli()
		curJSON, err := json.Marshal(wireCursor{Dev: dev, Ino: ino, Offset: newOffset})
		if err != nil {
			return err
		}
		var inserted int
		err = s.write(ctx, func(tx *sql.Tx) (bool, error) {
			if len(batch) > 0 {
				stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO wire_events (
  event_id, at_ms, provider, model, request_id,
  input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens,
  ttft_ms, duration_ms, timing_grain, http_status, host, path,
  pid, ppid, comm, agent, cwd, truncated,
  priced, cost_pico, rate_id, ingested_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
				if err != nil {
					return false, err
				}
				defer stmt.Close()

				for _, ev := range batch {
					r, err := stmt.ExecContext(ctx,
						ev.EventID, ev.AtMS, ev.Provider, ev.Model, ev.RequestID,
						ev.InputTokens, ev.OutputTokens, ev.CacheReadTokens, ev.CacheWriteTokens, ev.ReasoningTokens,
						ev.TTFTMS, ev.DurationMS, ev.TimingGrain, ev.HTTPStatus, ev.Host, ev.Path,
						ev.PID, ev.PPID, ev.Comm, ev.Agent, ev.CWD, b2i(ev.Truncated),
						b2i(ev.Priced), ev.CostPico, ev.RateID, nowMS,
					)
					if err != nil {
						return false, err
					}
					n, _ := r.RowsAffected()
					if n > 0 {
						inserted++
						res.Ingested++
					} else {
						res.Duplicates++
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?1, ?2)
			  ON CONFLICT (key) DO UPDATE SET value = excluded.value`, cursorKey, string(curJSON)); err != nil {
				return false, err
			}
			if inserted > 0 {
				if _, err := bumpGeneration(ctx, tx); err != nil {
					return false, err
				}
			}
			return true, nil
		})
		if err != nil {
			return err
		}
		hadCursor = true
		startOffset = newOffset
		batch = batch[:0]
		return nil
	}

	for {
		slice, err := reader.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			lineBytes := int64(len(slice))
			sawEOF := false
			for err == bufio.ErrBufferFull {
				slice, err = reader.ReadSlice('\n')
				lineBytes += int64(len(slice))
				if err == io.EOF {
					sawEOF = true
					break
				}
			}
			if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
				return res, err
			}
			if sawEOF || err == io.EOF {
				// Incomplete oversize trailing line without '\n': defer until next pass.
				break
			}
			newOffset += lineBytes
			res.SkippedOversize++
			continue
		}
		if err == io.EOF {
			// Trailing bytes without '\n' are an incomplete line: defer until next pass.
			break
		}
		if err != nil {
			return res, err
		}

		newOffset += int64(len(slice))
		trimmedLine := bytes.TrimRight(slice, "\r\n")
		if len(bytes.TrimSpace(trimmedLine)) == 0 {
			continue
		}
		if len(trimmedLine) > MaxWireLineBytes {
			res.SkippedOversize++
			continue
		}

		ev, perr := ParseWireEventLine(trimmedLine)
		if perr != nil {
			switch {
			case errors.Is(perr, ErrWireOversize):
				res.SkippedOversize++
			case errors.Is(perr, ErrWireForbidden):
				res.SkippedForbidden++
			default:
				res.SkippedMalformed++
			}
			continue
		}

		s.priceWireEvent(&ev)
		batch = append(batch, ev)
		if len(batch) >= wireIngestBatchSize {
			if err := flush(); err != nil {
				return res, err
			}
		}
	}

	if err := flush(); err != nil {
		return res, err
	}
	return res, nil
}

func (s *Store) priceWireEvent(ev *WireEvent) {
	if s.cat == nil {
		return
	}
	in := ev.InputTokens
	out := ev.OutputTokens
	cr := ev.CacheReadTokens
	cw := ev.CacheWriteTokens
	// OpenAI / GitHub Copilot wire prompt_tokens includes cached_tokens; split
	// uncached input so cache_read tokens are not charged at full input rates.
	// Antigravity / Gemini promptTokenCount also includes cachedContentTokenCount,
	// and thinking tokens are billed at output rate separately from candidatesTokenCount.
	if (ev.Provider == "github-copilot" || ev.Provider == "openai" || ev.Provider == "antigravity" || ev.Provider == "gemini") && cr > 0 && in >= cr {
		in -= cr
	}
	if (ev.Provider == "antigravity" || ev.Provider == "gemini") && ev.ReasoningTokens > 0 {
		out += ev.ReasoningTokens
	}
	req := price.Request{
		Model:   ev.Model,
		At:      time.UnixMilli(ev.AtMS).UTC(),
		HasTime: true,
		Tokens: price.Tokens{
			Input:             &in,
			Output:            &out,
			CacheRead:         &cr,
			CacheWriteUnsplit: &cw,
		},
	}
	var pr price.Result
	if ev.Provider != "" && ev.Provider != "bedrock" && ev.Provider != "unknown" {
		route := ev.Provider
		if mapped, ok := perTokenProviders[ev.Provider]; ok {
			route = mapped
			req.UnsplitDuration = "1h"
		}
		pr = s.cat.PriceRoute(route, req)
	}
	if !pr.Priced {
		req.UnsplitDuration = ""
		pr = s.cat.Price(req)
	}
	if !pr.Priced {
		if base := stripWireEffortSuffix(ev.Model); strings.HasPrefix(base, "gemini-4-") {
			r := req
			r.Model = base
			r.UnsplitDuration = "1h"
			pr = s.cat.PriceRoute("copilot", r)
		}
	}
	if pr.Priced {
		ev.Priced = true
		ev.CostPico = pr.CostPico
		ev.RateID = pr.RateID
	} else {
		ev.Priced = false
		ev.CostPico = 0
		ev.RateID = ""
	}
}

// RepriceUnpricedWireEvents prices any wire_events rows with priced = 0 that
// now match the catalog (for example after adding provider-route pricing).
// Reads run lock-free on s.readDB and updates commit in bounded chunks.
func (s *Store) RepriceUnpricedWireEvents(ctx context.Context) (int, error) {
	if s.cat == nil {
		return 0, nil
	}
	rdb := s.readDB
	if rdb == nil {
		rdb = s.db
	}
	rows, err := rdb.QueryContext(ctx, `SELECT event_id, at_ms, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens
FROM wire_events
WHERE priced = 0 AND model != ''`)
	if err != nil {
		return 0, err
	}
	type updateRow struct {
		eventID  string
		costPico int64
		rateID   string
	}
	var updates []updateRow
	for rows.Next() {
		var ev WireEvent
		if err := rows.Scan(&ev.EventID, &ev.AtMS, &ev.Provider, &ev.Model, &ev.InputTokens, &ev.OutputTokens, &ev.CacheReadTokens, &ev.CacheWriteTokens, &ev.ReasoningTokens); err != nil {
			rows.Close()
			return 0, err
		}
		s.priceWireEvent(&ev)
		if ev.Priced {
			updates = append(updates, updateRow{eventID: ev.EventID, costPico: ev.CostPico, rateID: ev.RateID})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(updates) == 0 {
		return 0, nil
	}
	const chunkSize = 500
	updated := 0
	for start := 0; start < len(updates); start += chunkSize {
		end := min(start+chunkSize, len(updates))
		chunkUpdated := 0
		if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			stmt, err := tx.PrepareContext(ctx, `UPDATE wire_events SET priced = 1, cost_pico = ?, rate_id = ? WHERE event_id = ? AND priced = 0`)
			if err != nil {
				return false, err
			}
			defer stmt.Close()
			for _, u := range updates[start:end] {
				res, err := stmt.ExecContext(ctx, u.costPico, u.rateID, u.eventID)
				if err != nil {
					return false, err
				}
				n, err := res.RowsAffected()
				if err != nil {
					return false, err
				}
				chunkUpdated += int(n)
			}
			if chunkUpdated == 0 {
				return false, nil
			}
			if _, err := bumpGeneration(ctx, tx); err != nil {
				return false, err
			}
			return true, nil
		}); err != nil {
			return updated, err
		}
		updated += chunkUpdated
	}
	return updated, nil
}

// ResetWireIngest clears all wire_events rows and wire_cursor:* meta entries so
// a subsequent IngestWireJSONL re-ingests wire-usage.jsonl cleanly from byte 0.
func (s *Store) ResetWireIngest(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		if _, err := tx.ExecContext(ctx, `DELETE FROM wire_events`); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key LIKE ? OR key IN (?, ?)`, wireCursorPrefix+"%", wireReconcileMaxFactMeta, wireReconcileDirtyFactsMeta); err != nil {
			return false, err
		}
		if _, err := bumpGeneration(ctx, tx); err != nil {
			return false, err
		}
		return true, nil
	})
}

func wireHeuristicWindowMS(durationMS int64) int64 {
	if durationMS < 0 {
		durationMS = 0
	}
	if durationMS > 120_000 {
		durationMS = 120_000
	}
	return int64(10_000) + durationMS
}

func stripWireEffortSuffix(model string) string {
	k := strings.ToLower(strings.TrimSpace(model))
	for _, suffix := range []string{"-minimal", "-medium", "-xhigh", "-high", "-low", "-max"} {
		if strings.HasSuffix(k, suffix) {
			return strings.TrimSuffix(k, suffix)
		}
	}
	return k
}

// wireHeuristicModelKey normalizes minor version separators (e.g. "claude-haiku-5.5" <-> "claude-haiku-5-5")
// so heuristic reconciliation matches transcripts and provider wire model IDs consistently.
func wireHeuristicModelKey(model string) string {
	return stripWireEffortSuffix(strings.ReplaceAll(model, ".", "-"))
}

func wireHeuristicModelsMatch(factModel, factWireModel, wireModel string) bool {
	wk := wireHeuristicModelKey(wireModel)
	if wk == "" {
		return false
	}
	return wireHeuristicModelKey(factModel) == wk || wireHeuristicModelKey(factWireModel) == wk
}

// ReconcileWireEvents performs deterministic 1-to-1 matching of unmatched wire_events
// against local facts without mutating facts, minute_usage, or run_totals.
//
// All candidate lookups run on the read-only WAL connection so transcript ingestion
// writers are never starved. Matches and checked-state updates are then committed in
// short chunked write transactions.
func (s *Store) ReconcileWireEvents(ctx context.Context) (ReconcileWireResult, error) {
	var res ReconcileWireResult
	rdb := s.readDB
	if rdb == nil {
		rdb = s.db
	}

	type wireMatch struct {
		eventID   string
		factID    int64
		requestID string
		method    string
	}
	type uncheckedEvent struct {
		eventID    string
		requestID  string
		atMS       int64
		durationMS int64
		model      string
		input      int64
		cacheRead  int64
		output     int64
		reasoning  int64
	}

	// --- Read phase (lock-free WAL snapshot on readDB) ---
	var lastFactID int64
	var lastFactStr string
	if err := rdb.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, wireReconcileMaxFactMeta).Scan(&lastFactStr); err == nil {
		var parsed int64
		if _, perr := fmt.Sscan(lastFactStr, &parsed); perr == nil && parsed > 0 {
			lastFactID = parsed
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return res, err
	}

	var curMaxFactID int64
	if err := rdb.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM facts`).Scan(&curMaxFactID); err != nil {
		return res, err
	}

	dirtyFactIDs, dirtySet, err := loadWireReconcileDirtyFacts(ctx, rdb)
	if err != nil {
		return res, err
	}

	// Collect newly-ingested wire events (reconcile_checked = 0).
	var unchecked []uncheckedEvent
	rows, err := rdb.QueryContext(ctx, `SELECT event_id, request_id, at_ms, COALESCE(duration_ms, 0), model, input_tokens, cache_read_tokens, output_tokens, reasoning_tokens
FROM wire_events
WHERE matched_fact_id IS NULL AND reconcile_checked = 0
ORDER BY at_ms ASC, event_id ASC`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var c uncheckedEvent
		if err := rows.Scan(&c.eventID, &c.requestID, &c.atMS, &c.durationMS, &c.model, &c.input, &c.cacheRead, &c.output, &c.reasoning); err != nil {
			rows.Close()
			return res, err
		}
		unchecked = append(unchecked, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	type factReqKey struct {
		factID    int64
		requestID string
	}
	var matches []wireMatch
	claimedFacts := make(map[int64]struct{})
	claimedFactReqs := make(map[factReqKey]struct{})
	matchedEvents := make(map[string]struct{})

	// Phase A, Pass 1: exact request_id match for unchecked wire events via requests_request_id index.
	// Multi-request aggregated facts (e.g. multi-stage Pi compactions) may have multiple distinct
	// request_id rows pointing to the same fact_id; allow one wire event per (fact_id, request_id)
	// while still marking claimedFacts so heuristic passes remain strictly 1-to-1.
	for _, c := range unchecked {
		if c.requestID == "" {
			continue
		}
		rrows, err := rdb.QueryContext(ctx, `SELECT r.fact_id
FROM requests r
WHERE r.request_id = ?
  AND r.fact_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = r.fact_id AND w.request_id = r.request_id)
ORDER BY r.fact_id ASC`, c.requestID)
		if err != nil {
			return res, err
		}
		var picked int64
		var found bool
		for rrows.Next() {
			var fid int64
			if err := rrows.Scan(&fid); err != nil {
				rrows.Close()
				return res, err
			}
			if _, used := claimedFactReqs[factReqKey{factID: fid, requestID: c.requestID}]; used {
				continue
			}
			picked = fid
			found = true
			break
		}
		rrows.Close()
		if err := rrows.Err(); err != nil {
			return res, err
		}
		if found {
			claimedFacts[picked] = struct{}{}
			claimedFactReqs[factReqKey{factID: picked, requestID: c.requestID}] = struct{}{}
			matchedEvents[c.eventID] = struct{}{}
			matches = append(matches, wireMatch{eventID: c.eventID, factID: picked, requestID: c.requestID, method: "request_id"})
		}
	}

	// Reserve exact matches for checked events before either heuristic pass.
	// A zero watermark can mean wire events arrived before the first fact.
	var hasCheckedUnmatched int
	if curMaxFactID > lastFactID || len(dirtyFactIDs) > 0 {
		if err := rdb.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM wire_events WHERE matched_fact_id IS NULL AND reconcile_checked = 1)`).Scan(&hasCheckedUnmatched); err != nil {
			return res, err
		}
	}
	if hasCheckedUnmatched == 1 {
		// Delta Pass 1: newly-facted or mutated requests matched against wire_events_request_id.
		type newReq struct {
			factID    int64
			requestID string
		}
		var newReqs []newReq
		for _, df := range wireFactDeltaFilters("r.fact_id", lastFactID, dirtyFactIDs) {
			rqRows, err := rdb.QueryContext(ctx, `SELECT r.fact_id, r.request_id
FROM requests r
WHERE `+df.where+` AND r.request_id != ''
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = r.fact_id AND w.request_id = r.request_id)
ORDER BY r.fact_id ASC, r.request_id ASC`, df.args...)
			if err != nil {
				return res, err
			}
			for rqRows.Next() {
				var nr newReq
				if err := rqRows.Scan(&nr.factID, &nr.requestID); err != nil {
					rqRows.Close()
					return res, err
				}
				newReqs = append(newReqs, nr)
			}
			rqRows.Close()
			if err := rqRows.Err(); err != nil {
				return res, err
			}
		}
		if len(dirtyFactIDs) > maxWireDirtyFactBatch {
			slices.SortFunc(newReqs, func(a, b newReq) int {
				if c := cmp.Compare(a.factID, b.factID); c != 0 {
					return c
				}
				return cmp.Compare(a.requestID, b.requestID)
			})
		}

		for _, nr := range newReqs {
			key := factReqKey(nr)
			if _, used := claimedFactReqs[key]; used {
				continue
			}
			wrows, err := rdb.QueryContext(ctx, `SELECT event_id
FROM wire_events
WHERE request_id != '' AND request_id = ? AND matched_fact_id IS NULL AND reconcile_checked = 1
ORDER BY at_ms ASC, event_id ASC`, nr.requestID)
			if err != nil {
				return res, err
			}
			var pickedEvent string
			for wrows.Next() {
				var eid string
				if err := wrows.Scan(&eid); err != nil {
					wrows.Close()
					return res, err
				}
				if _, used := matchedEvents[eid]; used {
					continue
				}
				pickedEvent = eid
				break
			}
			wrows.Close()
			if err := wrows.Err(); err != nil {
				return res, err
			}
			if pickedEvent != "" {
				claimedFacts[nr.factID] = struct{}{}
				claimedFactReqs[key] = struct{}{}
				matchedEvents[pickedEvent] = struct{}{}
				matches = append(matches, wireMatch{eventID: pickedEvent, factID: nr.factID, requestID: nr.requestID, method: "request_id"})
			}
		}
	}

	// Phase A, Pass 2: heuristic match for remaining unchecked wire events via facts_at_ms range index.
	for _, c := range unchecked {
		if _, done := matchedEvents[c.eventID]; done {
			continue
		}
		windowMS := wireHeuristicWindowMS(c.durationMS)
		frows, err := rdb.QueryContext(ctx, `SELECT f.id, COALESCE(f.model, ''), COALESCE(f.wire_model, '')
FROM facts f
WHERE f.at_ms IS NOT NULL
  AND f.at_ms >= ? AND f.at_ms <= ?
  AND (
    COALESCE(f.input, 0) = ?
    OR (COALESCE(f.input, 0) + COALESCE(f.cache_read, 0) = ? AND COALESCE(f.cache_read, 0) = ?)
  )
  AND (
    COALESCE(f.output, 0) = ?
    OR (? > 0 AND COALESCE(f.output, 0) = ?)
  )
  AND (? = '' OR NOT EXISTS (
    SELECT 1 FROM requests r WHERE r.fact_id = f.id AND r.request_id != '' AND r.request_id != ?
  ))
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = f.id)
ORDER BY ABS(f.at_ms - ?) ASC, f.id ASC`,
			c.atMS-windowMS, c.atMS+windowMS, c.input, c.input, c.cacheRead, c.output, c.reasoning, c.output+c.reasoning, c.requestID, c.requestID, c.atMS)
		if err != nil {
			return res, err
		}
		var picked int64
		var found bool
		for frows.Next() {
			var fid int64
			var fModel, fWireModel string
			if err := frows.Scan(&fid, &fModel, &fWireModel); err != nil {
				frows.Close()
				return res, err
			}
			if _, used := claimedFacts[fid]; used {
				continue
			}
			if !wireHeuristicModelsMatch(fModel, fWireModel, c.model) {
				continue
			}
			picked = fid
			found = true
			break
		}
		frows.Close()
		if err := frows.Err(); err != nil {
			return res, err
		}
		if found {
			claimedFacts[picked] = struct{}{}
			matchedEvents[c.eventID] = struct{}{}
			matches = append(matches, wireMatch{eventID: c.eventID, factID: picked, method: "heuristic"})
		}
	}

	if hasCheckedUnmatched == 1 {
		// Delta Pass 2: newly-added facts matched against wire_events_unmatched within ±130s.
		type newFact struct {
			id        int64
			atMS      int64
			model     string
			wireModel string
			input     int64
			cacheRead int64
			output    int64
		}
		var newFacts []newFact
		for _, df := range wireFactDeltaFilters("f.id", lastFactID, dirtyFactIDs) {
			nfRows, err := rdb.QueryContext(ctx, `SELECT f.id, f.at_ms, f.model, f.wire_model, COALESCE(f.input, 0), COALESCE(f.cache_read, 0), COALESCE(f.output, 0)
FROM facts f
WHERE `+df.where+` AND f.at_ms IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = f.id)
ORDER BY f.id ASC`, df.args...)
			if err != nil {
				return res, err
			}
			for nfRows.Next() {
				var nf newFact
				if err := nfRows.Scan(&nf.id, &nf.atMS, &nf.model, &nf.wireModel, &nf.input, &nf.cacheRead, &nf.output); err != nil {
					nfRows.Close()
					return res, err
				}
				newFacts = append(newFacts, nf)
			}
			nfRows.Close()
			if err := nfRows.Err(); err != nil {
				return res, err
			}
		}
		if len(dirtyFactIDs) > maxWireDirtyFactBatch {
			slices.SortFunc(newFacts, func(a, b newFact) int {
				return cmp.Compare(a.id, b.id)
			})
		}

		const maxHeuristicWindowMS = int64(130_000)
		for _, nf := range newFacts {
			if _, used := claimedFacts[nf.id]; used {
				continue
			}
			wrows, err := rdb.QueryContext(ctx, `SELECT event_id, at_ms, COALESCE(duration_ms, 0), model, input_tokens, cache_read_tokens, output_tokens, reasoning_tokens
FROM wire_events INDEXED BY wire_events_unmatched
WHERE matched_fact_id IS NULL AND reconcile_checked = 1
  AND at_ms >= ? AND at_ms <= ?
  AND (request_id = '' OR NOT EXISTS (
    SELECT 1 FROM requests r WHERE r.fact_id = ? AND r.request_id != '' AND r.request_id != wire_events.request_id
  ))
ORDER BY ABS(at_ms - ?) ASC, event_id ASC`,
				nf.atMS-maxHeuristicWindowMS, nf.atMS+maxHeuristicWindowMS, nf.id, nf.atMS)
			if err != nil {
				return res, err
			}
			var pickedEvent string
			for wrows.Next() {
				var eid, wmodel string
				var wat, wdur, win, wcr, wout, wreas int64
				if err := wrows.Scan(&eid, &wat, &wdur, &wmodel, &win, &wcr, &wout, &wreas); err != nil {
					wrows.Close()
					return res, err
				}
				if _, used := matchedEvents[eid]; used {
					continue
				}
				diff := nf.atMS - wat
				if diff < 0 {
					diff = -diff
				}
				if diff > wireHeuristicWindowMS(wdur) {
					continue
				}
				if !wireHeuristicModelsMatch(nf.model, nf.wireModel, wmodel) {
					continue
				}
				if nf.output != wout && !(wreas > 0 && nf.output == wout+wreas) {
					continue
				}
				if nf.input != win && !(nf.input+nf.cacheRead == win && nf.cacheRead == wcr) {
					continue
				}
				pickedEvent = eid
				break
			}
			wrows.Close()
			if err := wrows.Err(); err != nil {
				return res, err
			}
			if pickedEvent != "" {
				claimedFacts[nf.id] = struct{}{}
				matchedEvents[pickedEvent] = struct{}{}
				matches = append(matches, wireMatch{eventID: pickedEvent, factID: nf.id, method: "heuristic"})
			}
		}
	}

	// --- Write phase (short chunked transactions on s.db) ---
	for i := 0; i < len(matches); i += wireReconcileWriteBatch {
		end := min(i+wireReconcileWriteBatch, len(matches))
		chunk := matches[i:end]
		if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			var wrote int
			for _, m := range chunk {
				var (
					r   sql.Result
					err error
				)
				if m.method == "request_id" {
					r, err = tx.ExecContext(ctx, `UPDATE wire_events
SET matched_fact_id = ?, match_method = ?, reconcile_checked = 1
WHERE event_id = ? AND matched_fact_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = ? AND w.request_id = ?)`,
						m.factID, m.method, m.eventID, m.factID, m.requestID)
				} else {
					r, err = tx.ExecContext(ctx, `UPDATE wire_events
SET matched_fact_id = ?, match_method = ?, reconcile_checked = 1
WHERE event_id = ? AND matched_fact_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = ?)`,
						m.factID, m.method, m.eventID, m.factID)
				}
				if err != nil {
					return false, err
				}
				if n, _ := r.RowsAffected(); n > 0 {
					wrote++
					if m.method == "request_id" {
						res.MatchedRequestID++
					} else {
						res.MatchedHeuristic++
					}
				}
			}
			if wrote == 0 {
				return false, nil
			}
			if _, err := bumpGeneration(ctx, tx); err != nil {
				return false, err
			}
			return true, nil
		}); err != nil {
			return res, err
		}
	}

	// Mark remaining processed unchecked events as reconcile_checked = 1 in short batches.
	var toMark []string
	for _, c := range unchecked {
		if _, matched := matchedEvents[c.eventID]; !matched {
			toMark = append(toMark, c.eventID)
		}
	}
	for i := 0; i < len(toMark); i += wireReconcileWriteBatch {
		end := min(i+wireReconcileWriteBatch, len(toMark))
		chunk := toMark[i:end]
		if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			for _, eid := range chunk {
				if _, err := tx.ExecContext(ctx, `UPDATE wire_events SET reconcile_checked = 1 WHERE event_id = ? AND reconcile_checked = 0`, eid); err != nil {
					return false, err
				}
			}
			return true, nil
		}); err != nil {
			return res, err
		}
	}

	// Advance watermark and clear processed dirty fact IDs without bumping generation
	// (no user-visible rollup change).
	if curMaxFactID > lastFactID || len(dirtyFactIDs) > 0 {
		if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
			if curMaxFactID > lastFactID {
				if _, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value`, wireReconcileMaxFactMeta, fmt.Sprint(curMaxFactID)); err != nil {
					return false, err
				}
			}
			if len(dirtyFactIDs) > 0 {
				if err := clearWireReconcileDirtyFactsTx(ctx, tx, dirtySet); err != nil {
					return false, err
				}
			}
			return true, nil
		}); err != nil {
			return res, err
		}
	}

	// Backfill previously unpriced wire_events once per catalog revision (e.g.
	// after adding provider-route pricing for github-copilot).
	if s.cat != nil {
		wantRev := s.cat.Revision() + ":provider-route-v2"
		var curRev string
		_ = rdb.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'wire_reprice_catalog_rev'`).Scan(&curRev)
		if curRev != wantRev {
			if _, err := s.RepriceUnpricedWireEvents(ctx); err != nil {
				return res, err
			}
			if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
				_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('wire_reprice_catalog_rev', ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value`, wantRev)
				return true, err
			}); err != nil {
				return res, err
			}
		}
	}

	if err := rdb.QueryRowContext(ctx, `SELECT count(*) FROM wire_events WHERE matched_fact_id IS NULL`).Scan(&res.UnloggedTotal); err != nil {
		return res, err
	}
	return res, nil
}

// WireCoverageSummary returns wire-vs-local coverage and unlogged spend for [sinceMS, untilMS).
func (s *Store) WireCoverageSummary(ctx context.Context, sinceMS, untilMS int64) (WireCoverageSummary, error) {
	return wireCoverageSummary(ctx, s.db, sinceMS, untilMS)
}

// WireCoverageSummary returns wire-vs-local coverage and unlogged spend for [sinceMS, untilMS).
func (r *Reader) WireCoverageSummary(ctx context.Context, sinceMS, untilMS int64) (WireCoverageSummary, error) {
	return wireCoverageSummary(ctx, r.db, sinceMS, untilMS)
}

func wireCoverageSummary(ctx context.Context, db *sql.DB, sinceMS, untilMS int64) (WireCoverageSummary, error) {
	out := WireCoverageSummary{
		SinceMS:           sinceMS,
		UntilMS:           untilMS,
		ByAgent:           []WireBreakdown{},
		ByProvider:        []WireBreakdown{},
		ByModel:           []WireBreakdown{},
		MissedByHarness:   []TranscriptWireBreakdown{},
		MissedByProvider:  []TranscriptWireBreakdown{},
		MissedByModel:     []TranscriptWireBreakdown{},
		TokenDriftSamples: []WireTokenDriftSample{},
	}

	var conds []string
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "at_ms < ?")
		args = append(args, untilMS)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	err := db.QueryRowContext(ctx, `SELECT
  count(*),
  coalesce(sum(CASE WHEN matched_fact_id IS NOT NULL THEN 1 ELSE 0 END), 0),
  coalesce(sum(CASE WHEN match_method = 'request_id' THEN 1 ELSE 0 END), 0),
  coalesce(sum(CASE WHEN match_method = 'heuristic' THEN 1 ELSE 0 END), 0),
  coalesce(sum(CASE WHEN matched_fact_id IS NULL THEN 1 ELSE 0 END), 0),
  coalesce(sum(CASE WHEN matched_fact_id IS NULL AND priced = 1 THEN cost_pico ELSE 0 END), 0),
  coalesce(sum(CASE WHEN matched_fact_id IS NULL AND priced = 0 THEN 1 ELSE 0 END), 0)
FROM wire_events`+where, args...).Scan(
		&out.Total,
		&out.Matched,
		&out.MatchedRequestID,
		&out.MatchedHeuristic,
		&out.Unlogged,
		&out.UnloggedCostPico,
		&out.UnpricedUnlogged,
	)
	if err != nil {
		return out, err
	}
	if out.Total > 0 {
		out.CoveragePct = 100.0 * float64(out.Matched) / float64(out.Total)
	}
	out.UnloggedUSD = float64(out.UnloggedCostPico) / 1e12

	queryBreakdown := func(col string) ([]WireBreakdown, error) {
		rows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT
  %s,
  count(*) AS total,
  coalesce(sum(CASE WHEN matched_fact_id IS NOT NULL THEN 1 ELSE 0 END), 0) AS matched,
  coalesce(sum(CASE WHEN matched_fact_id IS NULL THEN 1 ELSE 0 END), 0) AS unlogged,
  coalesce(sum(CASE WHEN matched_fact_id IS NULL AND priced = 1 THEN cost_pico ELSE 0 END), 0) AS unlogged_cost_pico
FROM wire_events%s
GROUP BY %s
ORDER BY unlogged DESC, total DESC, %s ASC`, col, where, col, col), args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		list := []WireBreakdown{}
		for rows.Next() {
			var b WireBreakdown
			if err := rows.Scan(&b.Key, &b.Total, &b.Matched, &b.Unlogged, &b.UnloggedCostPico); err != nil {
				return nil, err
			}
			b.UnloggedUSD = float64(b.UnloggedCostPico) / 1e12
			list = append(list, b)
		}
		return list, rows.Err()
	}

	if out.ByAgent, err = queryBreakdown("agent"); err != nil {
		return out, err
	}
	if out.ByProvider, err = queryBreakdown("provider"); err != nil {
		return out, err
	}
	if out.ByModel, err = queryBreakdown("model"); err != nil {
		return out, err
	}

	if err := populateTranscriptWireCoverage(ctx, db, sinceMS, untilMS, &out); err != nil {
		return out, err
	}
	if err := populateWireTokenDrift(ctx, db, sinceMS, untilMS, &out); err != nil {
		return out, err
	}

	return out, nil
}

func populateTranscriptWireCoverage(ctx context.Context, db *sql.DB, sinceMS, untilMS int64, out *WireCoverageSummary) error {
	conds := []string{
		"f.at_ms IS NOT NULL",
		"f.response_kind != 'subagent'",
	}
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "f.at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "f.at_ms < ?")
		args = append(args, untilMS)
	}
	where := " WHERE " + strings.Join(conds, " AND ")

	// Unmatched 0-token turns (aborted/empty completions with 0 input, output, and cache tokens)
	// cannot produce a 2xx yeet-tap wire record (yeet-tap drops 2xx responses with 0 tokens).
	// Report them explicitly in TranscriptZeroToken rather than counting them as missed wire capture.
	const hasTokensExpr = `(COALESCE(f.input, 0) + COALESCE(f.output, 0) + COALESCE(f.cache_read, 0) + COALESCE(f.cw5m, 0) + COALESCE(f.cw1h, 0) + COALESCE(f.cw_unsplit, 0)) > 0`
	const matchedExpr = `EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = f.id)`

	rows, err := db.QueryContext(ctx, `SELECT
  f.harness,
  CASE
    WHEN f.bedrock = 1 THEN 'bedrock'
    WHEN f.other_provider != '' THEN f.other_provider
    WHEN f.route != '' THEN f.route
    ELSE ''
  END AS provider_key,
  f.model,
  coalesce(sum(CASE WHEN `+hasTokensExpr+` OR `+matchedExpr+` THEN 1 ELSE 0 END), 0) AS total,
  coalesce(sum(CASE WHEN `+matchedExpr+` THEN 1 ELSE 0 END), 0) AS captured,
  coalesce(sum(CASE WHEN `+hasTokensExpr+` AND NOT `+matchedExpr+` THEN 1 ELSE 0 END), 0) AS missed,
  coalesce(sum(CASE WHEN NOT (`+hasTokensExpr+`) AND NOT `+matchedExpr+` THEN 1 ELSE 0 END), 0) AS zero_token,
  coalesce(sum(CASE WHEN `+hasTokensExpr+` AND NOT `+matchedExpr+` AND f.priced = 1 THEN f.cost_pico ELSE 0 END), 0) AS missed_cost_pico
FROM facts f`+where+`
GROUP BY f.harness, provider_key, f.model`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	byHarness := map[string]*TranscriptWireBreakdown{}
	byProvider := map[string]*TranscriptWireBreakdown{}
	byModel := map[string]*TranscriptWireBreakdown{}
	add := func(m map[string]*TranscriptWireBreakdown, key string, total, captured, missed, zeroToken, missedCostPico int64) {
		b := m[key]
		if b == nil {
			b = &TranscriptWireBreakdown{Key: key}
			m[key] = b
		}
		b.Total += total
		b.Captured += captured
		b.Missed += missed
		b.ZeroToken += zeroToken
		b.MissedCostPico += missedCostPico
	}

	for rows.Next() {
		var harness, provider, model string
		var total, captured, missed, zeroToken, missedCostPico int64
		if err := rows.Scan(&harness, &provider, &model, &total, &captured, &missed, &zeroToken, &missedCostPico); err != nil {
			return err
		}
		out.TranscriptTotal += total
		out.TranscriptCaptured += captured
		out.TranscriptMissed += missed
		out.TranscriptZeroToken += zeroToken
		out.TranscriptMissedCostPico += missedCostPico
		add(byHarness, harness, total, captured, missed, zeroToken, missedCostPico)
		add(byProvider, provider, total, captured, missed, zeroToken, missedCostPico)
		add(byModel, model, total, captured, missed, zeroToken, missedCostPico)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	if out.TranscriptTotal > 0 {
		out.WireCapturePct = 100.0 * float64(out.TranscriptCaptured) / float64(out.TranscriptTotal)
	}
	out.TranscriptMissedUSD = float64(out.TranscriptMissedCostPico) / 1e12

	sortBreakdowns := func(m map[string]*TranscriptWireBreakdown) []TranscriptWireBreakdown {
		list := make([]TranscriptWireBreakdown, 0, len(m))
		for _, b := range m {
			b.MissedUSD = float64(b.MissedCostPico) / 1e12
			list = append(list, *b)
		}
		slices.SortFunc(list, func(a, b TranscriptWireBreakdown) int {
			if a.Missed != b.Missed {
				if a.Missed > b.Missed {
					return -1
				}
				return 1
			}
			if a.Total != b.Total {
				if a.Total > b.Total {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Key, b.Key)
		})
		return list
	}

	out.MissedByHarness = sortBreakdowns(byHarness)
	out.MissedByProvider = sortBreakdowns(byProvider)
	out.MissedByModel = sortBreakdowns(byModel)
	return nil
}

func populateWireTokenDrift(ctx context.Context, db *sql.DB, sinceMS, untilMS int64, out *WireCoverageSummary) error {
	conds := []string{"w.matched_fact_id IS NOT NULL"}
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "w.at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "w.at_ms < ?")
		args = append(args, untilMS)
	}
	where := " WHERE " + strings.Join(conds, " AND ")

	rows, err := db.QueryContext(ctx, `SELECT
  w.event_id,
  w.at_ms,
  w.provider,
  w.model,
  w.agent,
  w.match_method,
  w.input_tokens,
  w.output_tokens,
  w.reasoning_tokens,
  w.cache_read_tokens,
  f.input,
  f.output,
  f.cache_read,
  f.harness
FROM wire_events w
JOIN facts f ON f.id = w.matched_fact_id`+where, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	var samples []WireTokenDriftSample
	for rows.Next() {
		var s WireTokenDriftSample
		var reasoningTokens int64
		var input, output, cacheRead sql.NullInt64
		if err := rows.Scan(
			&s.EventID,
			&s.AtMS,
			&s.Provider,
			&s.Model,
			&s.Agent,
			&s.MatchMethod,
			&s.WireInput,
			&s.WireOutput,
			&reasoningTokens,
			&s.WireCacheRead,
			&input,
			&output,
			&cacheRead,
			&s.Harness,
		); err != nil {
			return err
		}
		s.FactInput, s.FactOutput, s.FactCacheRead = input.Int64, output.Int64, cacheRead.Int64
		inDelta, outDelta, maxRel := computeWireTokenDrift(s, reasoningTokens, input, output, cacheRead)
		totalDelta := inDelta + outDelta
		if totalDelta == 0 {
			continue
		}
		s.InputDelta = inDelta
		s.OutputDelta = outDelta
		s.TotalDelta = totalDelta
		s.MaxRelDriftPct = maxRel
		out.TokenDriftCount++
		if totalDelta > out.TokenDriftMaxDelta {
			out.TokenDriftMaxDelta = totalDelta
		}
		samples = append(samples, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	slices.SortFunc(samples, func(a, b WireTokenDriftSample) int {
		if a.TotalDelta != b.TotalDelta {
			if a.TotalDelta > b.TotalDelta {
				return -1
			}
			return 1
		}
		if a.AtMS != b.AtMS {
			if a.AtMS > b.AtMS {
				return -1
			}
			return 1
		}
		return strings.Compare(a.EventID, b.EventID)
	})
	if len(samples) > 10 {
		samples = samples[:10]
	}
	if samples == nil {
		samples = []WireTokenDriftSample{}
	}
	out.TokenDriftSamples = samples
	return nil
}

// Wire v1 stores omitted counters as zero. Only facts distinguish missing
// counters from measured zero, so check their presence independently.
func computeWireTokenDrift(s WireTokenDriftSample, reasoningTokens int64, input, output, cacheRead sql.NullInt64) (inputDelta, outputDelta int64, maxRelPct float64) {
	relPct := func(delta, a, b int64) float64 {
		if delta == 0 {
			return 0
		}
		denom := max(a, b)
		if denom <= 0 {
			return 100.0
		}
		return 100.0 * float64(delta) / float64(denom)
	}
	if output.Valid {
		wireOut := s.WireOutput
		if (s.Provider == "antigravity" || s.Provider == "gemini") && reasoningTokens > 0 {
			wireOut += reasoningTokens
		}
		outputDelta = abs64(wireOut - output.Int64)
		maxRelPct = relPct(outputDelta, wireOut, output.Int64)
	}
	if !input.Valid {
		return
	}

	wireRef, factRef := s.WireInput, input.Int64
	if s.Provider == "openai" || s.Provider == "github-copilot" {
		// Wire prompt tokens already include cache reads; ledger input excludes them.
		if !cacheRead.Valid {
			return
		}
		factRef += cacheRead.Int64
		inputDelta = abs64(wireRef - factRef)
	} else {
		// Other routes retain the legacy closest-convention fallback.
		inputDelta = abs64(wireRef - factRef)
		bestWireRef, bestFactRef := wireRef, factRef
		if cacheRead.Valid {
			candFact := factRef + cacheRead.Int64
			if d := abs64(wireRef - candFact); d < inputDelta {
				inputDelta, bestWireRef, bestFactRef = d, wireRef, candFact
			}
			candWire := wireRef + s.WireCacheRead
			if d := abs64(candWire - candFact); d < inputDelta {
				inputDelta, bestWireRef, bestFactRef = d, candWire, candFact
			}
		}
		wireRef, factRef = bestWireRef, bestFactRef
	}
	maxRelPct = math.Max(maxRelPct, relPct(inputDelta, wireRef, factRef))
	return
}

// UnloggedWireRow summarizes unmatched wire_events (matched_fact_id IS NULL) for one
// (provider, model, agent) tuple.
type UnloggedWireRow struct {
	Provider        string  `json:"provider"`
	Model           string  `json:"model"`
	Agent           string  `json:"agent"`
	Requests        int64   `json:"requests"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	CacheReadTokens int64   `json:"cache_read_tokens"`
	CostPico        int64   `json:"cost_pico"`
	CostUSD         float64 `json:"cost_usd"`
	Unpriced        int64   `json:"unpriced"`
}

// UnloggedWireReport aggregates unmatched wire_events in [sinceMS, untilMS).
type UnloggedWireReport struct {
	SinceMS      int64             `json:"since_ms"`
	UntilMS      int64             `json:"until_ms"`
	Requests     int64             `json:"requests"`
	TotalCostUSD float64           `json:"total_cost_usd"`
	CostPico     int64             `json:"cost_pico"`
	Unpriced     int64             `json:"unpriced"`
	Rows         []UnloggedWireRow `json:"rows"`
}

// UnloggedWireSummary returns unmatched (unlogged) wire events in [sinceMS, untilMS).
func (s *Store) UnloggedWireSummary(ctx context.Context, sinceMS, untilMS int64) (UnloggedWireReport, error) {
	return unloggedWireSummary(ctx, s.db, sinceMS, untilMS)
}

// UnloggedWireSummary returns unmatched (unlogged) wire events in [sinceMS, untilMS).
func (r *Reader) UnloggedWireSummary(ctx context.Context, sinceMS, untilMS int64) (UnloggedWireReport, error) {
	return unloggedWireSummary(ctx, r.db, sinceMS, untilMS)
}

func unloggedWireSummary(ctx context.Context, db *sql.DB, sinceMS, untilMS int64) (UnloggedWireReport, error) {
	out := UnloggedWireReport{
		SinceMS: sinceMS,
		UntilMS: untilMS,
		Rows:    []UnloggedWireRow{},
	}
	conds := []string{"matched_fact_id IS NULL"}
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "at_ms < ?")
		args = append(args, untilMS)
	}
	rows, err := db.QueryContext(ctx, `SELECT
  provider,
  model,
  agent,
  count(*) AS requests,
  coalesce(sum(input_tokens), 0),
  coalesce(sum(output_tokens), 0),
  coalesce(sum(cache_read_tokens), 0),
  coalesce(sum(CASE WHEN priced = 1 THEN cost_pico ELSE 0 END), 0),
  coalesce(sum(CASE WHEN priced = 0 THEN 1 ELSE 0 END), 0)
FROM wire_events
WHERE `+strings.Join(conds, " AND ")+`
GROUP BY provider, model, agent
ORDER BY coalesce(sum(CASE WHEN priced = 1 THEN cost_pico ELSE 0 END), 0) DESC, requests DESC, provider ASC, model ASC, agent ASC`, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var row UnloggedWireRow
		if err := rows.Scan(
			&row.Provider, &row.Model, &row.Agent,
			&row.Requests, &row.InputTokens, &row.OutputTokens, &row.CacheReadTokens,
			&row.CostPico, &row.Unpriced,
		); err != nil {
			return out, err
		}
		row.CostUSD = float64(row.CostPico) / 1e12
		out.Requests += row.Requests
		out.CostPico += row.CostPico
		out.Unpriced += row.Unpriced
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.TotalCostUSD = float64(out.CostPico) / 1e12
	return out, nil
}

// WirePerfRow holds ebpf_wire latency, cache-hit, and HTTP retry/error metrics for one (provider, model).
type WirePerfRow struct {
	Provider            string   `json:"provider"`
	Model               string   `json:"model"`
	Requests            int64    `json:"requests"`
	OKCount             int64    `json:"ok_count"`
	HTTP429Count        int64    `json:"http_429_count"`
	HTTP5xxCount        int64    `json:"http_5xx_count"`
	ErrorCount          int64    `json:"error_count"`
	WastedRetryMS       int64    `json:"wasted_retry_ms"`
	P50TTFTMS           *float64 `json:"p50_ttft_ms"`
	P95TTFTMS           *float64 `json:"p95_ttft_ms"`
	P50DurationMS       *float64 `json:"p50_duration_ms"`
	P95DurationMS       *float64 `json:"p95_duration_ms"`
	MeanOutputTokPerSec *float64 `json:"mean_output_tok_per_sec"`
	CacheHitPct         *float64 `json:"cache_hit_pct"`
	InputTokens         int64    `json:"input_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
}

// WirePerfSummary is the top-level ebpf_wire performance and retry report.
// Timing grain is always "ebpf_wire" and is never pooled with client/SDK grains.
type WirePerfSummary struct {
	Grain         string        `json:"grain"`
	Boundary      string        `json:"boundary"`
	SinceMS       int64         `json:"since_ms"`
	UntilMS       int64         `json:"until_ms"`
	TotalRequests int64         `json:"total_requests"`
	OKRequests    int64         `json:"ok_requests"`
	ErrorRequests int64         `json:"error_requests"`
	HTTP429Count  int64         `json:"http_429_count"`
	HTTP5xxCount  int64         `json:"http_5xx_count"`
	WastedRetryMS int64         `json:"wasted_retry_ms"`
	Rows          []WirePerfRow `json:"rows"`
}

// WirePerformanceSummary computes ebpf_wire latency, cache-hit, and HTTP 429/5xx retry stats.
func (s *Store) WirePerformanceSummary(ctx context.Context, sinceMS, untilMS int64, providerFilter, modelFilter string) (WirePerfSummary, error) {
	return wirePerformanceSummary(ctx, s.db, sinceMS, untilMS, providerFilter, modelFilter)
}

// WirePerformanceSummary computes ebpf_wire latency, cache-hit, and HTTP 429/5xx retry stats.
func (r *Reader) WirePerformanceSummary(ctx context.Context, sinceMS, untilMS int64, providerFilter, modelFilter string) (WirePerfSummary, error) {
	return wirePerformanceSummary(ctx, r.db, sinceMS, untilMS, providerFilter, modelFilter)
}

func wirePerformanceSummary(ctx context.Context, db *sql.DB, sinceMS, untilMS int64, providerFilter, modelFilter string) (WirePerfSummary, error) {
	out := WirePerfSummary{
		Grain:    "ebpf_wire",
		Boundary: "eBPF socket/TLS write-to-read boundary (never pooled with SDK/transcript grains)",
		SinceMS:  sinceMS,
		UntilMS:  untilMS,
		Rows:     []WirePerfRow{},
	}
	var conds []string
	var args []any
	if sinceMS > 0 {
		conds = append(conds, "at_ms >= ?")
		args = append(args, sinceMS)
	}
	if untilMS > 0 {
		conds = append(conds, "at_ms < ?")
		args = append(args, untilMS)
	}
	if p := strings.TrimSpace(providerFilter); p != "" {
		conds = append(conds, "provider = ?")
		args = append(args, p)
	}
	if m := strings.TrimSpace(modelFilter); m != "" {
		conds = append(conds, "model = ?")
		args = append(args, m)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	rows, err := db.QueryContext(ctx, `SELECT
  provider, model, http_status, COALESCE(ttft_ms, 0), COALESCE(duration_ms, 0),
  input_tokens, output_tokens, cache_read_tokens
FROM wire_events`+where, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	type groupKey struct{ provider, model string }
	type accum struct {
		row              WirePerfRow
		ttfts            []float64
		durs             []float64
		streamTok        int64
		streamMS         int64
		totalPromptInput int64
	}
	groups := map[groupKey]*accum{}

	for rows.Next() {
		var (
			prov, model       string
			status            int
			ttftMS, durMS     int64
			inTok, outTok, cr int64
		)
		if err := rows.Scan(&prov, &model, &status, &ttftMS, &durMS, &inTok, &outTok, &cr); err != nil {
			return out, err
		}
		k := groupKey{prov, model}
		a := groups[k]
		if a == nil {
			a = &accum{row: WirePerfRow{Provider: prov, Model: model}}
			groups[k] = a
		}
		a.row.Requests++
		out.TotalRequests++
		a.row.InputTokens += inTok
		a.row.OutputTokens += outTok
		a.row.CacheReadTokens += cr
		a.totalPromptInput += wireRowPromptInput(prov, inTok, cr)

		isErr := status >= 400
		if isErr {
			a.row.ErrorCount++
			out.ErrorRequests++
			if status == 429 {
				a.row.HTTP429Count++
				out.HTTP429Count++
			} else if status >= 500 && status < 600 {
				a.row.HTTP5xxCount++
				out.HTTP5xxCount++
			}
			if durMS > 0 {
				a.row.WastedRetryMS += durMS
				out.WastedRetryMS += durMS
			}
			continue
		}

		a.row.OKCount++
		out.OKRequests++
		if ttftMS > 0 {
			a.ttfts = append(a.ttfts, float64(ttftMS))
		}
		if durMS > 0 {
			a.durs = append(a.durs, float64(durMS))
			streamMS := durMS - ttftMS
			if streamMS <= 0 {
				streamMS = durMS
			}
			if outTok > 0 {
				a.streamTok += outTok
				a.streamMS += streamMS
			}
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}

	keys := make([]groupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b groupKey) int {
		if groups[a].row.Requests != groups[b].row.Requests {
			if groups[a].row.Requests > groups[b].row.Requests {
				return -1
			}
			return 1
		}
		if a.provider != b.provider {
			return strings.Compare(a.provider, b.provider)
		}
		return strings.Compare(a.model, b.model)
	})

	for _, k := range keys {
		a := groups[k]
		a.row.P50TTFTMS = wirePercentile(a.ttfts, 0.50)
		a.row.P95TTFTMS = wirePercentile(a.ttfts, 0.95)
		a.row.P50DurationMS = wirePercentile(a.durs, 0.50)
		a.row.P95DurationMS = wirePercentile(a.durs, 0.95)
		if a.streamMS > 0 && a.streamTok > 0 {
			v := float64(a.streamTok) / (float64(a.streamMS) / 1000.0)
			a.row.MeanOutputTokPerSec = &v
		}
		if a.totalPromptInput > 0 {
			v := 100.0 * float64(a.row.CacheReadTokens) / float64(a.totalPromptInput)
			a.row.CacheHitPct = &v
		}
		out.Rows = append(out.Rows, a.row)
	}
	return out, nil
}

// wireRowPromptInput returns total prompt input tokens for a wire_events row.
// OpenAI/Copilot/Gemini/Antigravity report input_tokens inclusive of cache_read_tokens,
// whereas Anthropic/Bedrock report non-cached input tokens separately.
func wireRowPromptInput(provider string, inTok, cacheRead int64) int64 {
	switch strings.ToLower(provider) {
	case "openai", "github-copilot", "gemini", "antigravity":
		return max(inTok, cacheRead)
	default:
		return inTok + cacheRead
	}
}

func parseWireReconcileDirtyFacts(raw string) ([]int64, map[int64]struct{}) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	ids := make([]int64, 0, len(parts))
	seen := make(map[int64]struct{}, len(parts))
	for _, p := range parts {
		id, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, seen
}

func formatWireReconcileDirtyFacts(ids map[int64]struct{}) string {
	if len(ids) == 0 {
		return ""
	}
	sorted := make([]int64, 0, len(ids))
	for id := range ids {
		if id > 0 {
			sorted = append(sorted, id)
		}
	}
	slices.Sort(sorted)
	parts := make([]string, len(sorted))
	for i, id := range sorted {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

func loadWireReconcileDirtyFacts(ctx context.Context, db *sql.DB) ([]int64, map[int64]struct{}, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, wireReconcileDirtyFactsMeta).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	ids, set := parseWireReconcileDirtyFacts(raw)
	return ids, set, nil
}

func recordWireReconcileDirtyFactsTx(ctx context.Context, tx *sql.Tx, ids map[int64]struct{}) error {
	if len(ids) == 0 {
		return nil
	}
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, wireReconcileDirtyFactsMeta).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, merged := parseWireReconcileDirtyFacts(raw)
	if merged == nil {
		merged = make(map[int64]struct{}, len(ids))
	}
	for id := range ids {
		if id > 0 {
			merged[id] = struct{}{}
		}
	}
	val := formatWireReconcileDirtyFacts(merged)
	if val == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value`, wireReconcileDirtyFactsMeta, val)
	return err
}

func clearWireReconcileDirtyFactsTx(ctx context.Context, tx *sql.Tx, processed map[int64]struct{}) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, wireReconcileDirtyFactsMeta).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, current := parseWireReconcileDirtyFacts(raw)
	for id := range processed {
		delete(current, id)
	}
	if len(current) == 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, wireReconcileDirtyFactsMeta)
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value`, wireReconcileDirtyFactsMeta, formatWireReconcileDirtyFacts(current))
	return err
}

const maxWireDirtyFactBatch = 500

type wireDeltaFilter struct {
	where string
	args  []any
}

func wireFactDeltaFilters(col string, lastFactID int64, dirtyFactIDs []int64) []wireDeltaFilter {
	if len(dirtyFactIDs) == 0 {
		return []wireDeltaFilter{{where: col + " > ?", args: []any{lastFactID}}}
	}
	if len(dirtyFactIDs) <= maxWireDirtyFactBatch {
		args := make([]any, 0, 1+len(dirtyFactIDs))
		args = append(args, lastFactID)
		placeholders := make([]string, len(dirtyFactIDs))
		for i, id := range dirtyFactIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		return []wireDeltaFilter{{
			where: fmt.Sprintf("(%s > ? OR %s IN (%s))", col, col, strings.Join(placeholders, ",")),
			args:  args,
		}}
	}
	// Chunk dirty fact IDs into batches of <= maxWireDirtyFactBatch to stay well
	// below SQLite's bind parameter limit while reconciling every dirty fact.
	filters := make([]wireDeltaFilter, 0, 1+(len(dirtyFactIDs)+maxWireDirtyFactBatch-1)/maxWireDirtyFactBatch)
	filters = append(filters, wireDeltaFilter{where: col + " > ?", args: []any{lastFactID}})
	for start := 0; start < len(dirtyFactIDs); start += maxWireDirtyFactBatch {
		end := min(start+maxWireDirtyFactBatch, len(dirtyFactIDs))
		batch := dirtyFactIDs[start:end]
		args := make([]any, 0, 1+len(batch))
		args = append(args, lastFactID)
		placeholders := make([]string, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args = append(args, id)
		}
		filters = append(filters, wireDeltaFilter{
			where: fmt.Sprintf("(%s <= ? AND %s IN (%s))", col, col, strings.Join(placeholders, ",")),
			args:  args,
		})
	}
	return filters
}

func wirePercentile(vals []float64, p float64) *float64 {
	if len(vals) == 0 {
		return nil
	}
	cp := slices.Clone(vals)
	slices.Sort(cp)
	idx := int(math.Ceil(p*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	v := cp[idx]
	return &v
}
