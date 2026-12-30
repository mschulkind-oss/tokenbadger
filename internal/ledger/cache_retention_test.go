package ledger

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStoreCacheRetention_ExcludesAuxiliaryAndResetsOnCompaction(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"), coldCacheTestCatalog(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	insertRun := func(harness, sessionID string) int64 {
		res, err := st.db.ExecContext(ctx,
			`INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES (?, ?, '', 'main', '/repo')`,
			harness, sessionID)
		if err != nil {
			t.Fatalf("insert run: %v", err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	insertFact := func(runID int64, respID string, atMS int64, harness, kind, model string, bedrock int, otherProv, channel string, inp, cr, cw5m int64) {
		_, err := st.db.ExecContext(ctx, `
			INSERT INTO facts (
				harness, response_id, run_id, workspace, role, at_ms, model,
				terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
				priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
			) VALUES (?, ?, ?, '/repo', 'main', ?, ?, 1, ?, 100, ?, ?, 0, 0, 1, 0, 'test-r1', ?, ?, ?, ?)`,
			harness, respID, runID, atMS, model, inp, cr, cw5m, bedrock, otherProv, channel, kind)
		if err != nil {
			t.Fatalf("insert fact %s: %v", respID, err)
		}
	}

	const baseMS int64 = 1_797_000_000_000

	// 1) Pi stateless auxiliary/automode rows (response_kind='') on Bedrock Haiku:
	//    alternating single-turn prompts must NOT be treated as continuations.
	auxRun := insertRun("pi", "aux-1")
	for i := 0; i < 15; i++ {
		t0 := baseMS + int64(i)*10_000
		insertFact(auxRun, "aux-a-"+string(rune('a'+i)), t0, "pi", "", "global.anthropic.claude-haiku-5-5", 1, "", "metered", 4, 2056, 8000)
		insertFact(auxRun, "aux-b-"+string(rune('a'+i)), t0+700, "pi", "", "global.anthropic.claude-haiku-5-5", 1, "", "metered", 4, 2453, 8200)
	}

	// 2) Pi Copilot Haiku sessions with compaction in the middle:
	//    post-compaction assistant turn (cr=0, ctx=42000) must NOT be compared against
	//    the compaction call (ctx=35000).
	for i := 0; i < 12; i++ {
		rid := insertRun("pi", "comp-"+string(rune('a'+i)))
		t0 := baseMS + int64(i)*20_000
		insertFact(rid, "c1-"+string(rune('a'+i)), t0, "pi", "assistant", "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 80_000, 0)
		insertFact(rid, "c2-"+string(rune('a'+i)), t0+5_000, "pi", "compaction", "claude-haiku-5.5", 0, "github-copilot", "subscription", 35_000, 0, 0)
		insertFact(rid, "c3-"+string(rune('a'+i)), t0+5_100, "pi", "assistant", "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 0, 42_000)
		insertFact(rid, "c4-"+string(rune('a'+i)), t0+10_000, "pi", "assistant", "claude-haiku-5.5", 0, "github-copilot", "subscription", 2, 42_000, 1_500)
	}

	// 3) Claude Code normal assistant turns (response_kind='') with 1 genuine <1m zero-cache eviction.
	ccRun := insertRun("claude", "cc-1")
	for i := 0; i < 12; i++ {
		t0 := baseMS + int64(i)*5_000
		cr := int64(50_000 + i*1000)
		inp := int64(10)
		cw := int64(1000)
		if i == 6 {
			// Genuine zero-cache eviction on turn 6.
			cr = 0
			cw = int64(50_000 + i*1000)
		}
		insertFact(ccRun, "cc-"+string(rune('a'+i)), t0, "claude", "", "claude-opus-5-5", 0, "", "subscription", inp, cr, cw)
	}

	rep, err := st.CacheRetention(ctx, CacheRetentionOptions{
		SinceMS:      baseMS - 1000,
		MinCtxTokens: 10_000,
		MinSamples:   10,
	})
	if err != nil {
		t.Fatalf("CacheRetention: %v", err)
	}

	find := func(model, prov string) *CacheRetentionProvider {
		for i := range rep.Models {
			if rep.Models[i].Model == model {
				for j := range rep.Models[i].Providers {
					if rep.Models[i].Providers[j].Provider == prov {
						return &rep.Models[i].Providers[j]
					}
				}
			}
		}
		return nil
	}

	// Stateless Pi auxiliary Bedrock Haiku rows must be completely absent.
	if got := find("claude-haiku-5-5", "bedrock"); got != nil {
		t.Fatalf("bedrock claude-haiku-5-5 should be excluded, got %+v", got)
	}

	// Copilot Haiku: 12 clean post-compaction assistant->assistant continuations, 0 evictions.
	haikuCop := find("claude-haiku-5-5", "github-copilot")
	if haikuCop == nil || haikuCop.TotalN != 12 || haikuCop.TotalEvicted != 0 {
		t.Fatalf("copilot claude-haiku-5-5 = %+v, want TotalN=12 TotalEvicted=0", haikuCop)
	}

	// Claude Code Opus: 11 transitions, 1 genuine zero-cache eviction.
	opus := find("claude-opus-5-5", "subscription")
	if opus == nil || opus.TotalN != 11 || opus.TotalEvicted != 1 {
		t.Fatalf("subscription claude-opus-5-5 = %+v, want TotalN=11 TotalEvicted=1", opus)
	}
	if len(opus.Buckets) != 1 || opus.Buckets[0].Bucket != "<1m" || opus.Buckets[0].Zero != 1 {
		t.Fatalf("opus buckets = %+v, want 1 <1m bucket with Zero=1", opus.Buckets)
	}
}

func TestStoreCacheRetention_UnsplitGuardAndNullAtMS(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ledger.sqlite"), coldCacheTestCatalog(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	res, err := st.db.ExecContext(ctx,
		`INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES ('claude', 's-unsplit', '', 'main', '/repo')`)
	if err != nil {
		t.Fatalf("insert run: %v", err)
	}
	runID, _ := res.LastInsertId()

	const baseMS int64 = 1_797_100_000_000
	// Undated terminal fact (at_ms IS NULL) must not cause a SQL NULL scan error
	// when SinceMS == 0 && UntilMS == 0.
	if _, err := st.db.ExecContext(ctx, `
		INSERT INTO facts (
			harness, response_id, run_id, workspace, role, at_ms, model,
			terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
			priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
		) VALUES ('claude', 'undated', ?, '/repo', 'main', NULL, 'claude-sonnet-4-5', 1, 100, 10, 0, 0, 0, 0, 1, 0, 'test-r1', 0, '', 'subscription', '')`,
		runID); err != nil {
		t.Fatalf("insert undated fact: %v", err)
	}

	// Facts carrying both cw5m=20_000 and cw_unsplit=20_000: effective cache write is 20_000,
	// so prevCtx = 10 + 50_000 + 20_000 = 70_010 (not 90_010). Next turn has cr=70_010, cw5m=1000,
	// so curCtx = 71_020 >= prevCtx and evicted = 0.
	for i := 0; i < 3; i++ {
		t0 := baseMS + int64(i)*10_000
		cr := int64(50_000)
		cw5m := int64(20_000)
		cwUnsplit := int64(20_000)
		if i > 0 {
			cr = 70_010 + int64(i-1)*1010
			cw5m = 1000
			cwUnsplit = 1000
		}
		if _, err := st.db.ExecContext(ctx, `
			INSERT INTO facts (
				harness, response_id, run_id, workspace, role, at_ms, model,
				terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
				priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
			) VALUES ('claude', ?, ?, '/repo', 'main', ?, 'claude-sonnet-4-5', 1, 10, 50, ?, ?, 0, ?, 1, 0, 'test-r1', 0, '', 'subscription', '')`,
			"turn-"+string(rune('a'+i)), runID, t0, cr, cw5m, cwUnsplit); err != nil {
			t.Fatalf("insert fact %d: %v", i, err)
		}
	}

	rep, err := st.CacheRetention(ctx, CacheRetentionOptions{
		MinCtxTokens: 10_000,
		MinSamples:   1,
	})
	if err != nil {
		t.Fatalf("CacheRetention: %v", err)
	}
	if len(rep.Models) != 1 || len(rep.Models[0].Providers) != 1 {
		t.Fatalf("unexpected models: %+v", rep.Models)
	}
	p := rep.Models[0].Providers[0]
	if p.TotalN != 2 || p.TotalEvicted != 0 {
		t.Fatalf("got TotalN=%d TotalEvicted=%d, want TotalN=2 TotalEvicted=0", p.TotalN, p.TotalEvicted)
	}
}
