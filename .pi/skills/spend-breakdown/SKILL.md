---
name: spend-breakdown
description: Generate the rolling 30-minute Spend & Efficiency Trend (ET), Project Spend Matrix (PSM), and Model Mix breakdown from TokenBadger's SQLite usage ledger. Use when the user asks for a spend breakdown, last N hours breakdown, PSM, or efficiency trend.
---

# Spend Breakdown

Emit the rolling spend & efficiency breakdown directly from TokenBadger's SQLite usage ledger (`facts` table).

## Usage

Run the bundled script (read-only SQLite query):

```bash
python3 .pi/skills/spend-breakdown/scripts/spend_breakdown.py --hours 4
```

Options:
- `--hours N` — rolling window length in hours (default `4`, aligned to `--bucket-min` boundaries ending at the current partial bucket).
- `--bucket-min M` — bucket width in minutes (default `30`; use `240` for 4h full-day chunks).
- `--tz ZONE` — IANA timezone for display buckets (default `America/New_York`).
- `--db PATH` — explicit path to `ledger.sqlite` (defaults to `$TOKENBADGER_LEDGER`, then `/ctx/tokenbadger-state/ledger.sqlite`, then `~/.local/share/tokenbadger/ledger.sqlite`).

## Output Format

The script prints Markdown ready to relay verbatim:

1. **Summary line:** `Last ~N hours (\`HH:MM → HH:MM TZ\`): turns | tokens | API-equiv | Blended MPI: X.XX ($0.XX/Mtok)`
   - **Blended MPI** is anchored against Sol 6.1 (`$2/$10/$0.20` per Mtok = `MPI 2.00`) evaluated on the trailing 7-day token shape in the same ledger.
2. **`### <M>-Minute Spend & Efficiency Trend (ET)`** — `Window (ET)`, `Turns`, `Tokens`, `Spend` (with live pace on the partial final bucket), `$/1M`, `Cache Hit` (`cache_read / (input + cache_read)`), plus an exhaustive 4-tier token-share partition summing to **100%**:
   - **Frontier** (MPI ≥ 2.5): `gemini-4-neon`, `claude-opus-*`, `gpt-6.2-astra`, `claude-fable-*`
   - **Mid** (MPI 1.0–2.4): `gemini-4-hydrogen`, `claude-sonnet-*`, `gpt-6.1/6.2-sol`, `gpt-6.1-terra`, `glm-*`, `kimi-*`
   - **Workhorse** (MPI 0.3–0.9): `mai-code-2`
   - **Floor** (MPI < 0.3): `claude-haiku-*`, `mai-code-2-flash`, `gpt-6-luna`
3. **`### Project Spend Matrix ($, ET 30-Min Chunks)`** — projects × time-bucket `$` grid (`$0.0` for empty cells, bold on notable peaks and row/column totals).
4. **`### Model Mix`** — per-model turns, tokens, spend, share, `$/1M`, and cache hit %.
