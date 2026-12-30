package ledger

import (
	"context"
	"database/sql"
	"math"
	"sort"
	"strings"
)

const (
	// DefaultCacheRetentionMinCtxTokens is the default minimum prior-turn context
	// tokens required for a continuation to enter the cache-retention audit.
	DefaultCacheRetentionMinCtxTokens int64 = 10_000
	// DefaultCacheRetentionMinSamples is the minimum total continuations per
	// (model, provider) pair required to include it in the report.
	DefaultCacheRetentionMinSamples = 10
)

type cacheRetentionBucketDef struct {
	name   string
	loSec  float64
	hiSec  float64
	hasMax bool
}

var cacheRetentionBuckets = []cacheRetentionBucketDef{
	{name: "<1m", loSec: 0, hiSec: 60, hasMax: true},
	{name: "1-3m", loSec: 60, hiSec: 180, hasMax: true},
	{name: "3-5m", loSec: 180, hiSec: 300, hasMax: true},
	{name: "5-6m", loSec: 300, hiSec: 360, hasMax: true},
	{name: "6-15m", loSec: 360, hiSec: 900, hasMax: true},
	{name: "15-30m", loSec: 900, hiSec: 1800, hasMax: true},
	{name: "30-55m", loSec: 1800, hiSec: 3300, hasMax: true},
	{name: "55-65m", loSec: 3300, hiSec: 3900, hasMax: true},
	{name: ">65m", loSec: 3900, hasMax: false},
}

// CacheRetentionOptions configures Store.CacheRetention.
type CacheRetentionOptions struct {
	SinceMS      int64
	UntilMS      int64
	MinCtxTokens int64
	MinSamples   int
}

// CacheRetentionBucket summarizes prefix survival for one idle-gap bucket.
type CacheRetentionBucket struct {
	Bucket          string     `json:"bucket"`
	N               int        `json:"n"`
	Survived        int        `json:"survived"`
	Evicted         int        `json:"evicted"`
	Zero            int        `json:"zero"`
	EvictionPct     float64    `json:"eviction_pct"`
	EvictionCI95Pct [2]float64 `json:"eviction_ci95_pct"`
	EvictedMTok     float64    `json:"evicted_mtok"`
}

// CacheRetentionProvider summarizes one provider's retention for a model.
type CacheRetentionProvider struct {
	Provider     string                 `json:"provider"`
	TotalN       int                    `json:"total_n"`
	TotalEvicted int                    `json:"total_evicted"`
	EvictionPct  float64                `json:"eviction_pct"`
	EvictedMTok  float64                `json:"evicted_mtok"`
	Buckets      []CacheRetentionBucket `json:"buckets"`
}

// CacheRetentionModel groups per-provider retention for a normalized model.
type CacheRetentionModel struct {
	Model     string                   `json:"model"`
	Providers []CacheRetentionProvider `json:"providers"`
}

// CacheRetentionReport is the top-level output of Store.CacheRetention.
type CacheRetentionReport struct {
	SinceMS      int64                 `json:"since_ms"`
	UntilMS      int64                 `json:"until_ms,omitempty"`
	MinCtxTokens int64                 `json:"min_ctx_tokens"`
	MinSamples   int                   `json:"min_samples"`
	Models       []CacheRetentionModel `json:"models"`
}

type retentionCell struct {
	n             int
	survived      int
	evicted       int
	zero          int
	evictedTokens int64
}

func (c *retentionCell) add(prevCtx, curCR int64) {
	c.n++
	ratio := 0.0
	if prevCtx > 0 {
		ratio = float64(curCR) / float64(prevCtx)
	}
	if ratio >= 0.80 {
		c.survived++
	}
	if ratio < 0.50 {
		c.evicted++
		if prevCtx > curCR {
			c.evictedTokens += prevCtx - curCR
		}
	}
	if curCR == 0 {
		c.zero++
	}
}

func normCacheRetentionModel(m string) string {
	m = strings.TrimSpace(m)
	for _, pfx := range []string{
		"global.openai.",
		"global.anthropic.",
		"global.amazon.",
		"us.anthropic.",
		"us.openai.",
	} {
		if strings.HasPrefix(m, pfx) {
			m = strings.TrimPrefix(m, pfx)
			break
		}
	}
	m = strings.ReplaceAll(m, "claude-haiku-5.5", "claude-haiku-5-5")
	m = strings.ReplaceAll(m, "claude-sonnet-5.5", "claude-sonnet-5-5")
	m = strings.ReplaceAll(m, "claude-opus-5.5", "claude-opus-5-5")
	return m
}

// isCacheRetentionAssistantTurn returns true only for genuine multi-turn
// conversation assistant turns. Pi session transcripts tag normal assistant
// turns with response_kind="assistant", while non-conversation rows carry
// "compaction", "branch_summary", "usage", "recap", "subagent", etc., and
// stateless auxiliary logs (pi-automode.jsonl) carry response_kind="". Other
// harnesses (such as Claude Code) emit normal assistant turns with "" or
// "assistant".
func isCacheRetentionAssistantTurn(harness, responseKind string) bool {
	rk := strings.TrimSpace(responseKind)
	if harness == "pi" {
		return rk == "assistant"
	}
	return rk == "" || rk == "assistant"
}

func wilsonCI95(k, n int) [2]float64 {
	if n <= 0 {
		return [2]float64{0, 100}
	}
	const z = 1.96
	nf := float64(n)
	p := float64(k) / nf
	z2 := z * z
	denom := 1.0 + z2/nf
	center := (p + z2/(2.0*nf)) / denom
	half := (z * math.Sqrt((p*(1.0-p)+z2/(4.0*nf))/nf)) / denom
	lo := math.Max(0.0, center-half) * 100.0
	hi := math.Min(1.0, center+half) * 100.0
	return [2]float64{round1(lo), round1(hi)}
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

// CacheRetention measures unexpected prompt-cache evictions (prefix survival)
// on genuine multi-turn assistant continuations grouped by normalized model,
// provider, and idle-gap bucket.
func (s *Store) CacheRetention(ctx context.Context, opts CacheRetentionOptions) (CacheRetentionReport, error) {
	return cacheRetention(ctx, s.db, opts)
}

// CacheRetention measures unexpected prompt-cache evictions on a read-only ledger Reader.
func (r *Reader) CacheRetention(ctx context.Context, opts CacheRetentionOptions) (CacheRetentionReport, error) {
	return cacheRetention(ctx, r.db, opts)
}

func cacheRetention(ctx context.Context, db *sql.DB, opts CacheRetentionOptions) (CacheRetentionReport, error) {
	minCtx := opts.MinCtxTokens
	if minCtx <= 0 {
		minCtx = DefaultCacheRetentionMinCtxTokens
	}
	minSamples := opts.MinSamples
	if minSamples <= 0 {
		minSamples = DefaultCacheRetentionMinSamples
	}

	report := CacheRetentionReport{
		SinceMS:      opts.SinceMS,
		UntilMS:      opts.UntilMS,
		MinCtxTokens: minCtx,
		MinSamples:   minSamples,
		Models:       []CacheRetentionModel{},
	}

	conds := []string{"terminal = 1", "at_ms IS NOT NULL"}
	args := make([]any, 0, 2)
	if opts.SinceMS > 0 {
		conds = append(conds, "at_ms >= ?")
		args = append(args, opts.SinceMS)
	}
	if opts.UntilMS > 0 {
		conds = append(conds, "at_ms <= ?")
		args = append(args, opts.UntilMS)
	}

	query := `
		SELECT run_id, id, at_ms, harness, response_kind, model,
		       CASE
		         WHEN bedrock = 1 THEN 'bedrock'
		         WHEN other_provider != '' THEN other_provider
		         ELSE channel
		       END AS src,
		       COALESCE(input, 0),
		       COALESCE(cache_read, 0),
		       (COALESCE(cw5m, 0) + COALESCE(cw1h, 0) + CASE WHEN cw5m IS NULL AND cw1h IS NULL THEN COALESCE(cw_unsplit, 0) ELSE 0 END)
		FROM facts
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY run_id, at_ms, id`

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return report, err
	}
	defer rows.Close()

	type rowRec struct {
		runID        int64
		id           int64
		atMS         int64
		harness      string
		responseKind string
		model        string
		normModel    string
		src          string
		inp          int64
		cr           int64
		cw           int64
	}
	type pairKey struct {
		model string
		src   string
	}

	cells := make(map[pairKey]map[string]*retentionCell)
	var prev *rowRec

	for rows.Next() {
		var r rowRec
		if err := rows.Scan(
			&r.runID, &r.id, &r.atMS, &r.harness, &r.responseKind,
			&r.model, &r.src, &r.inp, &r.cr, &r.cw,
		); err != nil {
			return report, err
		}
		if !isCacheRetentionAssistantTurn(r.harness, r.responseKind) {
			// Reset chain on compaction, branch_summary, usage, recap, subagent, or auxiliary rows.
			prev = nil
			continue
		}
		r.normModel = normCacheRetentionModel(r.model)
		curCtx := r.inp + r.cr + r.cw

		if prev != nil &&
			prev.runID == r.runID &&
			prev.normModel == r.normModel &&
			prev.src == r.src {
			prevCtx := prev.inp + prev.cr + prev.cw
			gapSec := float64(r.atMS-prev.atMS) / 1000.0
			if gapSec >= 0 && prevCtx >= minCtx && curCtx >= prevCtx {
				for _, b := range cacheRetentionBuckets {
					if gapSec >= b.loSec && (!b.hasMax || gapSec < b.hiSec) {
						k := pairKey{model: r.normModel, src: r.src}
						bm := cells[k]
						if bm == nil {
							bm = make(map[string]*retentionCell)
							cells[k] = bm
						}
						cell := bm[b.name]
						if cell == nil {
							cell = &retentionCell{}
							bm[b.name] = cell
						}
						cell.add(prevCtx, r.cr)
						break
					}
				}
			}
		}
		recCopy := r
		prev = &recCopy
	}
	if err := rows.Err(); err != nil {
		return report, err
	}

	byModel := make(map[string][]CacheRetentionProvider)
	for k, bm := range cells {
		var totalN, totalEvicted int
		var totalEvictedTok int64
		buckets := make([]CacheRetentionBucket, 0, len(bm))
		for _, b := range cacheRetentionBuckets {
			c := bm[b.name]
			if c == nil || c.n == 0 {
				continue
			}
			totalN += c.n
			totalEvicted += c.evicted
			totalEvictedTok += c.evictedTokens
			buckets = append(buckets, CacheRetentionBucket{
				Bucket:          b.name,
				N:               c.n,
				Survived:        c.survived,
				Evicted:         c.evicted,
				Zero:            c.zero,
				EvictionPct:     round2(100.0 * float64(c.evicted) / float64(c.n)),
				EvictionCI95Pct: wilsonCI95(c.evicted, c.n),
				EvictedMTok:     round2(float64(c.evictedTokens) / 1e6),
			})
		}
		if totalN < minSamples {
			continue
		}
		byModel[k.model] = append(byModel[k.model], CacheRetentionProvider{
			Provider:     k.src,
			TotalN:       totalN,
			TotalEvicted: totalEvicted,
			EvictionPct:  round2(100.0 * float64(totalEvicted) / float64(totalN)),
			EvictedMTok:  round2(float64(totalEvictedTok) / 1e6),
			Buckets:      buckets,
		})
	}

	modelNames := make([]string, 0, len(byModel))
	for m := range byModel {
		modelNames = append(modelNames, m)
	}
	sort.Strings(modelNames)

	for _, m := range modelNames {
		provs := byModel[m]
		sort.Slice(provs, func(i, j int) bool { return provs[i].Provider < provs[j].Provider })
		report.Models = append(report.Models, CacheRetentionModel{
			Model:     m,
			Providers: provs,
		})
	}
	return report, nil
}
