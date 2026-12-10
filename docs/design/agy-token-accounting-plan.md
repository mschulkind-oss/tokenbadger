---
title: "Plan: AGY Token Accounting — Containment, Totals, and Model Attribution"
date: 2026-12-10
status: accepted
stage: DECIDED
planning-actions: none
next: "s1: remove antigravitySettingsModel fallback and stale No-Total comments; then s2: add statusline conversation_id→model attribution index and wire AGYStatuslinePath into local.Scan"
depends-on: [agy-token-accounting.md]
---

# Plan: AGY Token Accounting: Containment, Totals, and Model Attribution

**Status:** 2026-12-10. Completed against the tree, written against `4a911ec`.
**Design:** [`agy-token-accounting.md`](agy-token-accounting.md).
Precedence: the design wins on behavior, the tree wins on fact (cosmetic drift only), this file is advice and is the first thing to be wrong.

**Stop and report; do not commit** when: a test does not fail the way the task predicted; a named file is dirty with someone else's work; a named symbol is gone; the fix needs a file outside the task's fence; a gate fails outside the task's scope.

## Map

| Path | Change |
| :--- | :--- |
| `internal/local/local.go` | Remove `antigravitySettingsModel` call (`~531`) and stale `"No Total"` comment (`~609-611`); add `AGYStatuslinePath string` to `Options` (`~30-46`); build statusline index once before home loop and look up initial `(model, level)` per `entry.Name()` |
| `internal/local/antigravity.go` | Remove `antigravitySettingsModel` (`~262-280`); update stale `settings.json` and `"No Total"` comments (`~12-14`, `~62-64`, `~82-83`) |
| `internal/local/antigravity_test.go` | Rewrite `TestGeminiBrainModelSwitchAttributesPerModel` (`~295`) and `TestModelSelectionKeepsVersionDot` (`~340`) without `settings.json`; add `settings.json`-ignored and `AGYStatuslinePath` join tests |
| `internal/agy/statusline.go` | Add `BuildModelAttributionIndex(r io.Reader) map[string]string` reusing `unwrapLine`, `statuslinePayload`, and `parseTime` |
| `internal/agy/statusline_test.go` | Unit tests for `BuildModelAttributionIndex` (earliest `observed_at`, undated agreement vs disagreement, malformed lines) |

## Reuse

- `internal/agy/statusline.go`: `unwrapLine` (`~494`), `statuslinePayload` (`~57`), `parseTime` (`~222`), and the `bufio.Scanner` (`4 MiB` cap) + SHA-256 line-dedupe pattern in `Ingest` (`~270-298`). Do not duplicate JSON unwrapping or `statuslinePayload` field paths in `internal/local`.
- `internal/local/antigravity.go`: `splitReasoningLevel(label)` (`~253`) splits trailing `" (High|Medium|Low)"` consistently for both `Model Selection` directives and statusline `model.id`; `unknownModel` (`~15`) is the fallback literal.
- `internal/local/local.go`: `warn("source_failure", "agy-statusline")` (`~426`) for unreadable `AGYStatuslinePath`.
- `internal/local/local_test.go`: `put(t, root, path, data)` (`~12`) and `run(root)` (`~22`).

## House style

- Always pass `-timeout 60s` (or similar explicit timeout) to `go test` and run named `-run` batches during development.
- `grep` and `find` are blocked in this environment; use `rg` and `fd`.

## Traps

- **Tests asserting old `settings.json` behavior:** `TestGeminiBrainModelSwitchAttributesPerModel` (`internal/local/antigravity_test.go:295`) and `TestModelSelectionKeepsVersionDot` (`~340`) currently write `gemini/antigravity-cli/settings.json` and assert the initial segment uses it. Rewrite them to the new behavior (`Model == "unknown"` before `Model Selection`); never preserve `settings.json` reading to keep them green.
- **Grain isolation & payload path isolation:** `internal/local` must never import `statuslinePayload` or inspect `context_window` / `quota` fields (`P4`, design §4.1). Keep all unconfirmed statusline JSON paths (`conversation_id`, `model.id`, `received_at`) inside `internal/agy/statusline.go`.
- **Undated statusline disagreement:** When all statusline records for a `conversation_id` lack `observed_at` and carry different non-empty `model.id` values, omit the entry (`unknown`), never pick first-seen or last-seen.
- **Unreadable `AGYStatuslinePath`:** Empty string is a silent no-op. Non-empty path that fails `os.Open` must emit `warn("source_failure", "agy-statusline")` and degrade to an empty index so transcript scanning completes.

---

## Tasks

### Task s1: Remove `settings.json` fallback and stale `"No Total"` comments

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `antigravitySettingsModel` is removed from `internal/local/antigravity.go` and `internal/local/local.go` no longer falls back to `antigravity-cli/settings.json`, leaving initial `Model` as `"unknown"` (`unknownModel`) and `ReasoningLevel` as `""` when no positive per-session evidence exists.
  - **c2:** Stale `"No Total"` and `settings.json` comments in `internal/local/local.go` and `internal/local/antigravity.go` are removed or updated to match `Total = Input + CacheRead + Output`.
  - **c3:** `TestGeminiBrainIgnoresSettingsJSON`, updated `TestGeminiBrainModelSwitchAttributesPerModel`, and `TestModelSelectionKeepsVersionDot` pass under `go test -timeout 60s ./internal/local` and `go vet ./internal/local` passes.
- **Settled (OQ-AGY1, DL-AGY1, do not re-open):** Model identity is attributed strictly from positive per-session evidence; never read `antigravity-cli/settings.json` to infer a session's model. Without positive evidence, `Model` remains `"unknown"`. Total tokens equal `Input + CacheRead + Output` (`x.Tokens.Total` at `local.go:618`).
- **Preconditions:** `git status` is clean; `go test -timeout 60s ./internal/local -run 'TestGeminiBrain|TestModelSelection'` passes on base `4a911ec`. Stop and report if a named symbol is missing or a file is dirty.
- **Tests first:** Add `TestGeminiBrainIgnoresSettingsJSON` to `internal/local/antigravity_test.go` (red before removing `antigravitySettingsModel`), and update `TestGeminiBrainModelSwitchAttributesPerModel` and `TestModelSelectionKeepsVersionDot` in the same file:

```go
func TestGeminiBrainIgnoresSettingsJSON(t *testing.T) {
	d := t.TempDir()
	put(t, d, filepath.Join("gemini", "antigravity-cli", "settings.json"), `{"model":"Gemini 4 Hydrogen (Medium)"}`)
	put(t, d, brainPath("conv-no-sel"),
		`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Model != unknownModel {
		t.Fatalf("expected unknown model when settings.json is present, got %+v", r.Observations)
	}
	if len(r.AntigravitySegments) != 1 || r.AntigravitySegments[0].Model != unknownModel || r.AntigravitySegments[0].ReasoningLevel != "" {
		t.Fatalf("expected unknown segment without level, got %+v", r.AntigravitySegments)
	}
}
```

Red command: `go test -timeout 60s ./internal/local -run TestGeminiBrainIgnoresSettingsJSON` (fails with `Gemini 4 Hydrogen` instead of `unknown`).

- **Change:**
  - `internal/local/antigravity.go`: delete `antigravitySettingsModel` (`~262-280`); update comments at `~12-14`, `~62-64`, `~82-83` to remove `settings.json` and `"whether input_tokens already includes cache_read_tokens is unverified"`.
  - `internal/local/local.go`: replace `initialModel, initialLevel := antigravitySettingsModel(base.path)` (`~531`) and its comment (`~529-530`) with `unknownModel, ""` passed to `parseBrainTranscript` (`~552,558`); delete stale `"No Total"` comment (`~609-611`).
  - `internal/local/antigravity_test.go`: remove `settings.json` writes in `TestGeminiBrainModelSwitchAttributesPerModel` (`~297`) and `TestModelSelectionKeepsVersionDot` (`~342`), asserting `unknownModel` for the initial segment before `Model Selection`.
- **Gates:** `go test -timeout 60s ./internal/local -run 'TestGeminiBrain|TestModelSelection|TestParseBrainTranscript'` and `go vet ./internal/local`.
- **Fences (tier-3):** Touch only `internal/local/local.go`, `internal/local/antigravity.go`, and `internal/local/antigravity_test.go`. Do not touch `internal/agy/` or `docs/design/agy-token-accounting.md`.
- **Commit message:** `fix(local): remove AGY settings.json model fallback and stale comments`
- **Report:** Paste the red test output, the green targeted test + `go vet` output, and any line-number drift.

---

### Task s2: Statusline `conversation_id → model` attribution index and `local.Scan` join

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `agy.BuildModelAttributionIndex(r io.Reader) map[string]string` in `internal/agy/statusline.go` indexes `conversation_id → model.id` using earliest `observed_at` ascending (stable on file order), requires unanimity among undated non-empty `model.id` values (omitting conflicting undated records), and skips malformed lines without aborting.
  - **c2:** `local.Options.AGYStatuslinePath` is wired into `local.Scan` (silent no-op when empty, emits `warn("source_failure", "agy-statusline")` and degrades to an empty index on open failure), attributing initial segment `(Model, ReasoningLevel)` via `splitReasoningLevel` while preserving in-transcript `Model Selection` splits and never pooling statusline token or quota metrics into `Observation`.
  - **c3:** `TestBuildModelAttributionIndex` and `TestGeminiBrainStatuslineAttributionJoin` pass under `go test -timeout 60s ./internal/agy ./internal/local` and `go vet ./internal/agy ./internal/local` passes.
- **Settled (design §4.1, §5, do not re-open):**
  - When `Options.AGYStatuslinePath` is non-empty, build an in-memory `conversation_id → model.id` index once per `local.Scan` before iterating homes.
  - Earliest `observed_at` ascending (stable on file order) supplies the initial model before any in-transcript `Model Selection` directive.
  - If all events for a `conversation_id` lack `observed_at`, use `model.id` only when all non-empty `model.id` values agree; if they disagree without timestamps, emit `unknown` (`""`).
  - Split trailing ` (High|Medium|Low)` via `splitReasoningLevel` consistently.
  - Empty `AGYStatuslinePath`: silent no-op. Unreadable path: emit `warn("source_failure", "agy-statusline")` and degrade to empty index.
  - Never pool `"agy-statusline"` token or quota metrics into `Observation`.
- **Preconditions:** s1 is landed; `go test -timeout 60s ./internal/agy ./internal/local -run 'Test.*'` passes. Stop and report if `internal/agy/statusline.go` (`unwrapLine`, `statuslinePayload`, `parseTime`) changed incompatibly.
- **Tests first:**
  1. Unit test in `internal/agy/statusline_test.go`:

```go
func TestBuildModelAttributionIndex(t *testing.T) {
	input := strings.Join([]string{
		`{"received_at":"2026-09-20T00:05:00Z","payload":{"conversation_id":"conv-dated","model":{"id":"Gemini 4 Argon (High)"}}}`,
		`{"received_at":"2026-09-20T00:01:00Z","payload":{"conversation_id":"conv-dated","model":{"id":"Gemini 3.8 Flash (Low)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-agree","model":{"id":"Gemini 4 Argon (Medium)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-agree","model":{"id":"Gemini 4 Argon (Medium)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-conflict","model":{"id":"Gemini 4 Argon"}}}`,
		`{"payload":{"conversation_id":"conv-undated-conflict","model":{"id":"Gemini 4 Hydrogen"}}}`,
		`not json`,
	}, "\n")
	got := BuildModelAttributionIndex(strings.NewReader(input))
	if got["conv-dated"] != "Gemini 3.8 Flash (Low)" {
		t.Fatalf("earliest dated should win, got %q", got["conv-dated"])
	}
	if got["conv-undated-agree"] != "Gemini 4 Argon (Medium)" {
		t.Fatalf("unanimous undated should resolve, got %q", got["conv-undated-agree"])
	}
	if _, ok := got["conv-undated-conflict"]; ok {
		t.Fatalf("conflicting undated must be omitted, got %q", got["conv-undated-conflict"])
	}
}
```

  2. Integration test in `internal/local/antigravity_test.go`:

```go
func TestGeminiBrainStatuslineAttributionJoin(t *testing.T) {
	d := t.TempDir()
	slPath := filepath.Join(d, "statusline.jsonl")
	sl := `{"received_at":"2026-09-20T00:00:30Z","payload":{"conversation_id":"conv-sl","model":{"id":"Gemini 3.8 Flash (Low)"}}}` + "\n"
	if err := os.WriteFile(slPath, []byte(sl), 0600); err != nil {
		t.Fatal(err)
	}
	put(t, d, filepath.Join("gemini", "antigravity-cli", "settings.json"), `{"model":"Gemini 4 Hydrogen (Medium)"}`)
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":100,"output_tokens":10}` + "\n" +
		`{"step_index":1,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:02:00Z","content":"Model Selection from Gemini 3.8 Flash (Low) to Gemini 4 Argon (High)."}` + "\n" +
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:03:00Z","input_tokens":50,"output_tokens":5}` + "\n"
	put(t, d, brainPath("conv-sl"), data)

	r := Scan(Options{
		NoDefaults:        true,
		Homes:             []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}},
		AsOf:              time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
		AGYStatuslinePath: slPath,
	})
	if len(r.Observations) != 2 || r.Observations[0].Model != "Gemini 3.8 Flash" || r.Observations[1].Model != "Gemini 4 Argon" {
		t.Fatalf("statusline + switch attribution: %+v", r.Observations)
	}
	if r.AntigravitySegments[0].ReasoningLevel != "Low" || r.AntigravitySegments[1].ReasoningLevel != "High" {
		t.Fatalf("levels: %+v", r.AntigravitySegments)
	}

	missing := Scan(Options{
		NoDefaults:        true,
		Homes:             []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}},
		AsOf:              time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
		AGYStatuslinePath: filepath.Join(d, "missing.jsonl"),
	})
	if len(missing.Observations) != 2 || missing.Observations[0].Model != unknownModel {
		t.Fatalf("missing statusline should degrade to unknown: %+v", missing.Observations)
	}
	foundWarn := false
	for _, w := range missing.Warnings {
		if w.Code == "source_failure" && w.Source == "agy-statusline" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected source_failure warning for missing statusline, got %+v", missing.Warnings)
	}
}
```

Red command: `go test -timeout 60s ./internal/agy -run TestBuildModelAttributionIndex` and `go test -timeout 60s ./internal/local -run TestGeminiBrainStatuslineAttributionJoin` (fail to compile until symbols exist).

- **Change:**
  - `internal/agy/statusline.go`: add `BuildModelAttributionIndex(r io.Reader) map[string]string` (cheap choice: internal per-conversation struct/slice shape; keep the `unwrapLine` + `statuslinePayload` + `parseTime` + `bufio.Scanner` reuse).
  - `internal/local/local.go`: import `"github.com/mschulkind-oss/tokenbadger/internal/agy"`; add `AGYStatuslinePath string` to `Options` (`~30-46`); before the `homes` loop (`~427`), if `strings.TrimSpace(o.AGYStatuslinePath) != ""`, open and index via `agy.BuildModelAttributionIndex`, emitting `warn("source_failure", "agy-statusline")` on open error; inside `if base.agent == "gemini"` (`~551`), resolve `initialModel, initialLevel` from `statuslineModels[entry.Name()]` via `splitReasoningLevel` when non-empty, else `(unknownModel, "")`.
- **Gates:** `go test -timeout 60s ./internal/agy ./internal/local -run 'TestBuildModelAttributionIndex|TestIngest|TestGeminiBrain|TestModelSelection'` and `go vet ./internal/agy ./internal/local`.
- **Fences (tier-3):** Touch only `internal/agy/statusline.go`, `internal/agy/statusline_test.go`, `internal/local/local.go`, and `internal/local/antigravity_test.go`. Do not touch `cmd/tokenbadger/` CLI flags or `docs/design/agy-token-accounting.md`.
- **Commit message:** `feat(local): wire optional AGY statusline conversation_id model attribution`
- **Report:** Paste the red compile/test failure, the green targeted test + `go vet` output, and any line-number drift.

---

## Ships with

- **Unit & integration tests:**
  - `internal/local/antigravity_test.go`: `TestGeminiBrainIgnoresSettingsJSON`, rewritten `TestGeminiBrainModelSwitchAttributesPerModel` and `TestModelSelectionKeepsVersionDot`, and `TestGeminiBrainStatuslineAttributionJoin` (covers `Options.AGYStatuslinePath` match + `Model Selection` split + missing-file `source_failure` warning).
  - `internal/agy/statusline_test.go`: `TestBuildModelAttributionIndex` (dated earliest-wins, undated agreement, undated disagreement -> omitted, malformed lines).
- **Existing docs:** `docs/reference/` has no stale `settings.json` or `"No Total"` behavioral claims; after `s2` lands, graduate `docs/design/agy-token-accounting.md` to `docs/reference/` per its `next` field (separate graduation step, out of `s1`/`s2` scope).
- **Surface:** `local.Options.AGYStatuslinePath` defaults to `""` (disabled); warning code `source_failure` with source `"agy-statusline"` on unreadable non-empty path.
- **Cheap and yours:** Internal helper struct/ordering in `BuildModelAttributionIndex` (any slice/map structure that satisfies earliest-`observed_at` and undated-unanimity). **Stop and ask** if live statusline captures reveal different JSON field paths than `internal/agy/statusline.go:39-49` or if CLI flags for `AGYStatuslinePath` should be exposed now.

## Don't

- Don't read `antigravity-cli/settings.json` anywhere in `internal/local` (`P4`).
- Don't call `agy.Ingest` inside `local.Scan` and discard quota/token fields — `BuildModelAttributionIndex` avoids building unused `QuotaEdge` / `TokenDelta` slices and keeps grain boundaries explicit.
- Don't add CLI flags (`cmd/tokenbadger/`) for `AGYStatuslinePath` in this plan — `local.Options.AGYStatuslinePath` is the planned integration seam until live statusline payloads confirm the field paths in `internal/agy/statusline.go:39-49`.
