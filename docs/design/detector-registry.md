---
title: "A detector set is an instrument only when its record can refuse a late edit"
author: "designer seat"
date: 2026-11-01
status: in-review
stage: DESIGN
next: "Rule [OQ-DR1](#OQ-DR1) (where the registry lives), [OQ-DR2](#OQ-DR2) (what counts as proof of freeze time), [OQ-DR3](#OQ-DR3) (how exact the checker pin must be) and [OQ-DR4](#OQ-DR4) (whose labels count toward the reliability minimum)."
tags: [design, benchmark, design-seat, detectors, registry, evaluation, noticing]
summary: "The append-only record that freezes detectors into a generation: key, detector, reliability and generation records with digests and write-path refusals, so a report can cite and re-run the exact instrument. Nothing is built and no benchmark has been run."
vantage:
  status-chip: true
---

# A detector set is an instrument only when its record can refuse a late edit

**Status:** 2026-11-01. Nothing built. **No benchmark has been run, no detector exists, and no dollar figure in the benchmark program is measured.** Claims about existing documents were read on 2026-11-01 at the paths cited, with no commit checked, so treat each as read-at-date rather than pinned. A scout dispatch to verify that no code-level detector registry exists failed with an API error and returned nothing, so the absence of such code is **unverified** where this document relies on it. Every other unverified claim is marked where it appears.

> **In short.** A detector generation is frozen only if the record that holds it cannot be edited after the fact. So the registry is an append-only store of four record kinds (consideration key, detector, reliability, generation) plus two lifecycle kinds (test-retest, retirement), where the write path assigns the freeze timestamp and the digest, refuses edits, duplicate identities and references to unknown records, and where a report cites a generation by its full digest so a reader can fetch and re-run the exact instrument that produced a number.

**Why it matters.** [design-seat-benchmark](design-seat-benchmark.md) decided that pre-registration is a record, not an intention, and named its contents, but it did not settle the record's shape, its writer, or what happens when someone tries to change it. Without those, the holdout discipline rests on everyone remembering not to edit a file, which is the one control that fails exactly when a result is surprising and a detector looks fixable. The build plan already gates model-implemented detectors on this: [benchmark-build-plan](../plans/benchmark-build-plan.md) P3b requires that "a detector generation record can be written with a digest and a freeze timestamp" before any model detector is built.

**The shape.** Four definition records in causal order. A **consideration key record** fixes the denominator for one item. A **detector record** fixes one checkable question, its checker and its evidence rule. A **reliability record** fixes how that detector performed against owner labels. A **generation record** freezes a set of detectors, keys, a checker pin and a reliability floor under one digest and one registry-assigned timestamp. The **registry** holds generations and everything they reference, append-only, hash-chained, and refuses the writes listed in [§7.2](#72-what-the-write-path-refuses).

**Cost.** No cost figure is measured. The record itself is inert data and costs nothing to hold. What it forecloses is more important: no detector edit is ever small, because every edit is a new detector identity, a new reliability burden and a new generation; no result survives a checker substitution; and a generation whose checker is withdrawn becomes a historical artifact rather than a living instrument. Owner labeling time and checker-call cost are real but unmeasured, and this document assigns them no numbers.

**Start at [§6](#6-the-generation-record)**: the generation record is the design. Everything before it exists so that it has something frozen to point at, and everything after it is a rule about citing, retiring or replacing it.

**Needs your ruling:** [OQ-DR1](#15-open-questions), [OQ-DR2](#15-open-questions), [OQ-DR3](#15-open-questions), [OQ-DR4](#15-open-questions). Two rulings owned by a sibling document also bind this one and are not reopened here: the reliability floor's values ([design-seat-benchmark](design-seat-benchmark.md) [OQ-DB4](design-seat-benchmark.md#OQ-DB4)) and the default consideration key ([OQ-DB3](design-seat-benchmark.md#OQ-DB3) in the same document).

**Reads with:** [design-seat-benchmark](design-seat-benchmark.md) (considerations, detectors, phrasing rules, the holdout rule and the no-schema-bump decision this document implements as a record), [board-benchmark](board-benchmark.md) (item pack, arm and projection; the board records this registry joins to and never duplicates), [benchmark-build-plan](../plans/benchmark-build-plan.md) (P3b, whose precondition this record is), [benchmark-program-agenda](../research/benchmark-program-agenda.md) (rank 5, which asked for this document and warned it is the one most easily overfitted to invented examples).

**Scope note.** This document specifies a record and the rules of its write path. It does not specify the report, the runner, the renderer or review capture. Where it names a verdict record, it specifies only the fields a detector record obliges a verdict to carry.

---

## Terms

Terms already defined in [design-seat-benchmark](design-seat-benchmark.md) are used as that document defines them and are not redefined here: **consideration**, **noticing**, **consideration key**, **detector**, **mention detector**, **depth detector**, **detector generation**, **discovery set**, **holdout set**, **item pack**, **arm**. Source labels **S1** (union across arms), **S2** (independent key written before the run), **S3** (mined from what happened later) and **S4** (Shape B comments) are also inherited from that document's section 5. The following terms are coined in this document.

- **Detector record** *(coined here)*. The immutable, digest-bearing form of one detector: its identity, its consideration text with frozen referents, its checker, its evidence rule and its verdict vocabulary. It is the unit a generation references. It is not a detector result, and it holds no verdicts.
- **Key record** *(coined here)*. The immutable form of one consideration key for one item (or one generic checklist), listing consideration ids with their sources. It fixes a denominator. It is never shown to an arm.
- **Generation record** *(coined here)*. The immutable record that freezes a set of detector records, key records, one checker pin and one reliability floor, under a sha256 digest and a registry-assigned freeze timestamp. It is what a report cites. It holds no scores.
- **Registry** *(coined here, in this use)*. The append-only store that holds key, detector, reliability, test-retest, generation and retirement records, assigns their sequence numbers, timestamps and digests, and refuses the writes in [§7.2](#72-what-the-write-path-refuses). It is a record store, not a service, not a dashboard and not a second board.
- **Checker pin** *(coined here)*. The exact checker identity a generation requires: provider, model ref, version where the provider exposes one, thinking level and sampling parameters. It names what was requested. It is not what was served.
- **Served checker** *(coined here)*. The checker identity a provider reports for one call, where it reports one. Recorded per scoring run beside the pin. Where no served identity is reported, the value is `unavailable`, never a copy of the pin. Whether any provider in use reports a served identity at call time is **unverified**; the record is designed to hold either outcome.
- **Evidence span** *(coined here)*. The stored proof behind one verdict: the verbatim quoted text, its character offsets in the scored output, and the sha256 of that output. For a mechanical detector it is the mechanical proof (the unresolved citation string, the out-of-scope byte range) in place of a quote.
- **Standing** *(coined here)*. A detector's recorded status inside one generation, from a closed set: `scored`, `diagnostic-only`, `non-discriminating`, `unvalidated`. Standing is a property of a detector in a generation, not of the detector alone, because it depends on the checker pin and the floor.
- **Retirement record** *(coined here)*. An appended tombstone that removes a detector from all future generations while leaving it fully visible in every generation that already used it. Retirement never deletes and never edits.
- **Test-retest record** *(coined here)*. An appended calibration record stating how often a generation's verdicts changed when discovery items were scored twice. It records churn, not scores.

---

## 1. What already exists, and why none of it is this record

This design adds a store beside existing machinery, so the existing machinery is named first, with the exact shortfall that keeps each piece from doing this job. All rows below are read-at-date claims from the documents cited, read on 2026-11-01 with no commit checked.

| Existing mechanism | Where | What it already does | Why it is not the registry |
| :--- | :--- | :--- | :--- |
| **The pre-registration rule and generation concept** | [design-seat-benchmark](design-seat-benchmark.md) section 4.3, section 6.3, section 6.4 | Decides that a generation record must exist before holdout outputs are read, and names its contents: detector texts, checker model ref and version, quote requirement, reliability floor, key sources per item, sha256 over the whole record, freeze timestamp | It is a requirement, not a record. It names no field set, no writer, no identity scheme, no refusal behavior and no citation form. This document is that requirement made concrete, and changes none of its decisions |
| **The item pack and its freeze** | [board-benchmark](board-benchmark.md) section 2.1, [design-seat-benchmark](design-seat-benchmark.md) section 3.1 and section 3.2 | Freezes the task an arm sees: ticket or comment set, criteria, base commit, gate, split, with hashes | A pack freezes the input, and a consideration key must never be in it, because a key is an answer key and no arm may see one. The instrument that scores the output cannot live in the artifact the arm receives |
| **The board's verdict records** | `verdicts` and `gate_verdicts`, described in [board-benchmark](board-benchmark.md) section 2.3 | Verdict-shaped rows carrying outcome, reason and criterion for work items | They record judgments about attempts. A generation record is not about an attempt; it exists before the attempts it will score, and outlives them. Overloading a verdict row to hold it would make the instrument look like a result |
| **The mechanical artifact gate** | `checkDesignArtifact`, described in [design-seat-benchmark](design-seat-benchmark.md) section 2 | Admission checks on a design document, and the model for what a mechanical detector is | It is one fixed check in code, with no record of its text, version or standing. Mechanical detectors in this design are detector records whose checker is a named, versioned check, so that a change to the check is visible as a new identity rather than a silent code edit |
| **pipeline-evidence v1 with its validator** | the dotfiles repository's `tools/pipeline-evidence/`, described in both sibling documents | A shared, validated JSONL format for board, gate and land events | Its schema is `additionalProperties: false` and carries no model, seat or token fields, so a checker pin cannot be expressed in it. [§11.2](#112-why-this-is-not-a-pipeline-evidence-version-bump) gives the full argument |
| **The projection** | [board-benchmark](board-benchmark.md) section 2.3 and section 7 | A read-only report computed from board records, storing nothing of its own | A projection cannot be the registry, because the registry is written before a run and read during it. The projection is instead the registry's most important reader: it cites generations, it does not mint them |

**What the survey could not establish.** The documents above agree that no detector and no generation record exists, and the build plan treats writing one as a precondition of a future phase. Whether any code in either repository has quietly grown a detector registry, a generation table or an equivalent frozen-instrument store is **unverified**: the scout dispatch commissioned for exactly that question failed with an API error and returned no evidence. The design below therefore assumes, as a marked assumption, that the documents describe the tree. If a store already exists, [§7](#7-the-registry-and-how-freeze-is-enforced) should be revisited before anything is built, because a second append-only store beside a first one is the failure this section exists to prevent.

## 2. The record stack, in causal order

Six record kinds, each produced before the kind that consumes it. One writer per kind, named now so that no later section has to guess.

| # | Record kind | Produced by | Consumed by | Holds |
| :-: | :--- | :--- | :--- | :--- |
| 1 | **Key record** | the freeze step, transcribing comments (S4) or a pre-run key (S2), or induction after an owner review (S1), or later archaeology (S3) | detector records, the generation record | the denominator for one item |
| 2 | **Detector record** | whoever writes detectors, owner-confirmed where the consideration was induced | the generation record, the scorer | one checkable question and its evidence rule |
| 3 | **Reliability record** | the calibration step, comparing detector verdicts to owner labels | the generation record, the report's reliability table | one confusion matrix and its label sample |
| 4 | **Test-retest record** | the calibration step, scoring discovery items twice | the generation record's eligibility, the report | verdict churn per detector |
| 5 | **Generation record** | the freeze step, as one registry append | reports, the scorer, later generations | the frozen instrument |
| 6 | **Retirement record** | whoever rules a detector dead, with a reason from the closed set in [§9.1](#91-retirement) | every future generation append | a tombstone |

**Two rules govern the whole stack and are stated once here.**

- **Identity is content.** Every record carries a stable human-readable id and a sha256 digest over its canonical form. The same id with different content is not a version; it is a refused write ([§7.2](#72-what-the-write-path-refuses)). A changed record is a new id.
- **Definitions only.** No record in this stack holds a per-arm score, a ranking or a report table. [§11.1](#111-what-is-plainly-not-in-this-record) lists the exclusions in full. The one apparent exception, counts in reliability and test-retest records, is addressed there.

## 3. The consideration key record

The key record fixes one denominator before any detector exists. A key is per item, except for the generic checklist, which is one key record with no item.

| Field | Content | Why it is in the record |
| :--- | :--- | :--- |
| `key_id` | stable id, for example `key-db-014-revise-v1` | the handle a generation and a report cite |
| `key_kind` | `foresight` or `hindsight` | S3 considerations are recorded in a hindsight key and reported in their own column, never merged with a foresight key. A foresight key record that contains an S3 row is refused at append |
| `scope` | `item` or `generic` | item-specific and generic considerations are reported as separate subtotals, so they are separate key records, not rows in one mixed key |
| `item_id`, `pack_id`, `pack_version`, `pack_digest` | the board item and the frozen pack the key belongs to; all four are `null` for a generic key | the join to board records ([§11.3](#113-how-it-joins-to-board-records)). The pack digest is copied because a pack correction is a new pack version, and a key written against the old pack must not silently attach to the new one |
| `task_shape` | `author`, `revise`, or `both` (generic keys only) | the two shapes' noticing figures are never pooled, so the shape is a property of the denominator |
| `split` | `discovery` or `holdout`, copied from the pack at freeze | a discovery item's key cannot carry a measure claim for the generation it helped build |
| `considerations` | an ordered list, one row per consideration: `consideration_id`, `text` (one checkable proposition), `source` (S1 to S4), and `provenance` (for S1, the arm labels whose outputs exhibited it; for S4, the comment id in the pack; for S2, who wrote it and when, relative to the run; for S3, the later artifact it was mined from) | the source is the largest single source of error in the noticing layer, and provenance is what makes a shared blind spot visible: an S2 consideration no arm noticed is a finding, and it is only findable if the record says which source each row came from |
| `confirmed_by`, `confirmed_at` | who endorsed the key, and when | a consideration nobody with judgment has endorsed is not a denominator. For S4 the comment author is the endorser by construction, and the record says so rather than leaving the field empty |
| `key_digest` | sha256 over the canonical record | see [§7.3](#73-digests-and-the-hash-chain) |

**Degenerate cases, settled here.** A key with zero considerations is refused: it is a denominator of zero wearing a record's clothes. A consideration text that is a quality adjective rather than a proposition cannot be refused mechanically, so it is not; the cold read at freeze is the control, and the record's `confirmed_by` is who performed it. Duplicate consideration ids within one key are refused. Two considerations with identical text and different ids are not refused, because telling paraphrase from repetition is judgment, and the reliability step will show both detectors behaving identically if they are in fact one consideration.

## 4. The detector record

One consideration, one detector record, one variant. A mention detector and its depth variant are two records, linked, because they have different reliability and different standing, and a record that held both could not be dropped in part.

### 4.1 Fields

| Field | Content | Why it is in the record |
| :--- | :--- | :--- |
| `detector_id` | stable id encoding item or `generic`, consideration, variant and version, for example `det-db-014-c3-mention-v2` | identity is the unit of retirement, of reliability and of citation. The version suffix is part of the id, so an edit cannot reuse the id |
| `consideration_id`, `key_id` | the consideration this detector checks, and the key it came from | a detector detached from its key has no denominator and no source |
| `source` | S1, S2, S3 or S4, copied from the key row and checked against it at append | the report groups the consideration matrix by source, and a detector whose source disagreed with its key would corrupt that grouping silently |
| `task_shape`, `subject` | `author` or `revise`; and what text is scored: `document`, `revised-section`, or `reply-and-revision` (the Shape B `vantage-reply` subtype) | a detector written for a revised section applied to a whole document is a different instrument measuring a larger haystack |
| `variant` | `mention` or `depth` | mention leads and depth is a diagnostic beside it; the variant is what keeps the two from being summed |
| `parent_detector_id` | for a depth record, the mention record it elaborates; `null` for mention | depth is reported beside its mention parent, never as a free-standing count |
| `subchecks` | for a depth record, exactly three rows keyed `mechanism`, `consequence`, `if-wrong`, each with its own locating question text; `null` for mention | reliability is measured per sub-check, because the three fail at different rates |
| `question_text` | the exact locating question put to the checker, with **frozen referents**: the concrete objects named (the cache, the queue, the retry path), never a category ("failure modes") | a detector whose referents are categories fires on any document containing the category word |
| `accepted_synonyms` | per frozen referent, the list of terms accepted as naming it, fixed at freeze | vocabulary difference is the false-negative factory. Listing synonyms at freeze makes that choice auditable, and adding one later is a new detector version, not a patch |
| `excluded_senses` | senses of a referent or synonym that do **not** count, where a word is ambiguous in the repository | the other half of the synonym problem: a term that names two components will produce false positives no reliability table can explain |
| `address_policy` | the closed statement of what counts as addressing, restating the inherited rules for this detector: an explicit reasoned rejection counts, an explicit delegation in as many words counts, a restatement of the comment or ticket text does not count | negation and delegation counting is a rule of the instrument, and a rule that lives in a design document rather than in the record will drift between detector authors |
| `detector_kind` | `model` or `mechanical` | decides whether a checker pin or a check version applies, and whether a reliability sample is required at all ([§5.4](#54-mechanical-detectors-in-the-same-record)) |
| `checker` | for `model`: `provider`, `model_ref`, `model_version` (or `unavailable` if the provider exposes none), `thinking`, `parameters`, and `prompt_text` with `prompt_digest`, where `prompt_text` is the surrounding checker instruction into which `question_text` is placed. For `mechanical`: `check_name` and `check_version` | the checker is part of the instrument. Storing the prompt opaquely, with its digest, is what makes a verdict reproducible; a restricted detector language is rejected for now because the program agenda's own warning applies, that a registry built ahead of real detector examples overfits to invented ones. Whether that stays true past the first generation is **unverified** and is a candidate for revisiting at the first generation bump, not now |
| `evidence` | `quote_required` (`true` for every model detector), `span_storage` (the policy in [§4.3](#43-evidence-span-storage)), `max_spans`, and for mechanical detectors `proof_kind` | the quote requirement is the cheapest reliability measure in the design, and it belongs in the record so that a verdict's validity can be checked without reading the checker's reasoning |
| `verdict_vocabulary` | the closed set in [§4.2](#42-verdict-vocabulary), named by reference to its version, not copied per detector | a vocabulary that varied per detector would make the consideration matrix unprintable |
| `authored_by`, `authored_at`, `detector_digest` | provenance, and sha256 over the canonical record | who wrote a detector is the first question a bad reliability row raises |

**What a detector record deliberately does not carry:** a weight. There is no field for one, because dropping rather than down-weighting is a settled decision in the sibling document, and the cheapest way to keep a settled decision settled is to give the record nowhere to put its opposite.

### 4.2 Verdict vocabulary

Closed, versioned as `verdict-vocabulary/v1`, and identical for every detector in a generation. A verdict is written by the scorer into a verdict record outside this registry ([§11.1](#111-what-is-plainly-not-in-this-record)); the detector record's job is to fix which values are legal, what evidence each requires, and how each counts.

| Stored verdict | Meaning | Evidence required | Counts as noticed |
| :--- | :--- | :--- | :-: |
| `addressed` | the output addresses the consideration | at least one verbatim evidence span | yes |
| `addressed-by-rejection` | the output notices the consideration and rejects it with a stated reason | a verbatim span containing the reason | yes, and reported as its own count |
| `addressed-by-delegation` | the output notices the consideration and delegates the choice in as many words | a verbatim span containing the delegation | yes, and reported as its own count |
| `not-addressed` | the checker read the output and located nothing | none; a span present with this verdict is refused as contradictory | no |
| `no-evidence` | the checker claimed a positive verdict but returned no verbatim span, or a span that does not occur in the scored output | the checker's raw claim is stored with the verdict, so the failure is auditable | no |
| `not-run` | the detector was not applied to this output, with `reason` from a closed set: `output-absent`, `artifact-gate-failed`, `checker-unavailable`, `detector-diagnostic-only` | none | excluded from both numerator and denominator, and counted |

Three rules follow and are binding on any scorer:

- **`no-evidence` is a downgrade performed mechanically, not a checker verdict.** The scorer verifies that every quoted span occurs verbatim in the scored output at the stated offsets. A positive claim that fails that check is stored as `no-evidence` whatever the checker said. This is the one place the instrument overrules its own checker, and it can do so safely because the check is a string operation.
- **A missing verdict is `not-run`, never `not-addressed`.** Conflating "we did not look" with "we looked and found nothing" is how an instrument failure becomes a model failure.
- **For a depth record, the vocabulary applies per sub-check.** The depth count of 0 to 3 is derived at report time from the three sub-verdicts and is never stored as a hand-entered number, so it cannot disagree with its own components.

### 4.3 Evidence span storage

A span is stored in the verdict record, in the form the detector record's `evidence` block mandates:

| Field | Content |
| :--- | :--- |
| `output_digest` | sha256 of the exact scored artifact, so a span can be re-located in the bytes that were scored rather than in a later revision of them |
| `quote` | the verbatim text, stored in full, not as offsets alone |
| `char_start`, `char_end` | character offsets into the artifact identified by `output_digest`, counted in Unicode scalar values; the unit is named because byte and scalar offsets disagree on the first non-ASCII heading |
| `section_anchor` | the nearest heading anchor, where the artifact has headings, so a reader can find the span without arithmetic |
| `proof` | for mechanical detectors only, the mechanical proof in place of `quote` and offsets |

**Why the quote is stored and not re-extracted.** Outputs live in arm branches and run directories whose retention this design does not control; whether any given output will still exist when a verdict is disputed is **unverified**. A verdict whose evidence has been pruned is an assertion, and the whole point of the quote requirement is that a false positive be checkable in seconds, indefinitely. The cost is storing text the repository may also hold, which is cheap and bounded by `max_spans`.

### 4.4 The treat-as-negative rule, restated as a record invariant

Nothing in the registry interprets prose. The registry can and does enforce one semantic invariant at the boundary it owns: a generation cannot contain a model detector whose `quote_required` is `false`. That append is refused. Everything subtler (whether a quote actually supports the verdict) is measurement, and belongs to the reliability record.

## 5. The reliability sample, and how standing is earned

A detector is trusted because its error rates against owner labels were measured, per detector, on labeled outputs. The reliability record is where that measurement lives, in the same registry as the detector it qualifies, so that a generation cannot cite a detector without the registry also holding the evidence for its standing.

### 5.1 Where the labels come from

In the order the program will actually have them:

1. **Shape B per-comment marks.** The owner marks each comment addressed or not, per arm, as part of a stage one review he is already doing. Cheapest ground truth in the program, and the first sample.
2. **Shape A hand counts.** The per-arm counts computed by hand from owner marks during induction on discovery items.
3. **Holdout calibration marks.** A sample of holdout outputs the owner marks after scoring, used to check whether a generation's error rates survived contact with items it was not built on. A detector that fails here is retired, not repaired ([§9.1](#91-retirement)).

Labels themselves live in the review-capture records, which are not this document's to specify. A reliability record therefore stores **pointers and counts**: `label_set_id`, `labeled_by`, `labeled_at`, and the list of labeled outputs as (`item_id`, `run_id`, `output_digest`), so any cell of the confusion matrix can be traced to the outputs that produced it. It stores no ranking and no reason lines.

### 5.2 The reliability record

One record per detector, per checker pin, per label set. A new checker pin or a new label set is a new reliability record, never an edit to an old one, because the old one's numbers describe an instrument that no longer exists.

| Field | Content |
| :--- | :--- |
| `reliability_id`, `detector_id`, `detector_digest` | identity, and the exact detector content measured |
| `checker_pin` | the pin under which the measured verdicts were produced, copied in full |
| `subcheck` | `null` for a mention detector; `mechanism`, `consequence` or `if-wrong` for a depth sub-check |
| `label_set` | `label_set_id`, `labeled_by`, `labeled_at`, `label_source` (Shape B marks, Shape A hand count, or holdout calibration) |
| `labeled_outputs` | the list of (`item_id`, `run_id`, `output_digest`) triples, with its length as `n_labeled` |
| `confusion` | `tp`, `fp`, `fn`, `tn` against the labels, where the addressed family (`addressed`, `addressed-by-rejection`, `addressed-by-delegation`) is a positive detector verdict and `not-addressed` plus `no-evidence` are negative. `not-run` verdicts are excluded from all four cells and counted separately as `n_not_run` |
| `rates` | `false_positive_rate` as `fp / (fp + tn)`, `false_negative_rate` as `fn / (fn + tp)`, each stored as an exact numerator and denominator pair as well as a decimal, so a rate with a denominator of 3 cannot masquerade as one with a denominator of 300 |
| `agreement` | raw agreement, plus `interval` from a cluster bootstrap resampling items, not outputs, because outputs on one item are correlated. Kappa is not stored as the headline, for the reason the sibling document gives: at this sample size it is unstable and collapses when one category dominates |
| `prevalence` | `fires` (positive verdicts), `n_scored`, and `non_discriminating: true` where the detector returns one verdict for every labeled output |
| `computed_at`, `computed_by`, `record_digest` | provenance |

Note what the confusion matrix requires of the labels: a label is "the owner judged this output addressed this consideration", and the matrix compares the detector to that judgment. It does not compare the detector to truth, and the field is named `labeled_by` rather than anything grander so that the record never claims more than it holds.

### 5.3 The floor, the minimum, and drop-not-downweight

The floor's values are owned by [design-seat-benchmark](design-seat-benchmark.md) [OQ-DB4](design-seat-benchmark.md#OQ-DB4), which is still open at the time of writing; its recorded leaning is a minimum of 20 owner-labeled outputs per detector with neither error rate above 20 percent. This document does not reopen that question. What it settles is where the values live and what they do:

- **The floor is a field of the generation record**, not a constant in code and not a fact about a detector: `reliability_floor: { min_labeled: 20, max_false_positive_rate, max_false_negative_rate }`. When [OQ-DB4](design-seat-benchmark.md#OQ-DB4) is ruled, generations frozen after the ruling carry the ruled values, and generations frozen before it keep the values they were frozen under. Both print in their reports.
- **The minimum is evaluated before the rates.** A detector with 6 labeled outputs and no errors has an unknown error rate, not a good one. Below `min_labeled` its standing is `unvalidated` whatever its rates say, and the reliability record still holds its counts so a reader can see how far short it fell.
- **Standing is computed at generation freeze, from records already in the registry.** `scored` (at or above the minimum, both rates at or below the ceiling, discriminating), `diagnostic-only` (measured and below the floor), `unvalidated` (below the minimum, or no reliability record under this checker pin), `non-discriminating` (one verdict for every output, whatever the agreement). The generation record stores the resulting standing per detector, so it is frozen with everything else and cannot be quietly recomputed under a kinder floor later.
- **Below the floor means dropped from the noticing rate, never down-weighted.** Dropped detectors are still run and still printed as diagnostic rows labeled with their standing. There is no weight field anywhere in this design to put a gentler answer in ([§4.1](#41-fields)).
- **Both denominators are printed, and the generation record is what makes that possible.** Because the generation stores the full detector list with standing per detector, a report can always print the key size from the key record, the scored denominator from the count of `scored` detectors on that key, and the dropped detector ids with their standings. A report that prints only the scored denominator has hidden the shrinkage, and the record gives it no excuse: the three numbers are one lookup apart.

### 5.4 Mechanical detectors in the same record

A mechanical detector does not interpret, so it needs no label sample and no floor. It is not exempt from the registry. Its record carries `check_name` and `check_version`, its standing in a generation is `scored` only if a determinism note is recorded (the same check on the same artifact returns the same verdict; the build plan's P3b test, that a mechanical detector never flips on a semantically equivalent rewrite, is the evidence), and a change to the check's code is a new `check_version` and therefore a new detector identity. Whether a code version can be obtained mechanically from the checker's implementation, or must be declared by hand, is **unverified** against code this document did not read; the field exists either way, and a hand-declared version that nobody bumps is a known hole, named in [§13](#13-holes-closed-by-name).

### 5.5 Test-retest, recorded in the same registry

Test-retest asks a different question from reliability: given the same generation and the same discovery outputs scored twice, how often does the verdict change? It is recorded as its own record kind in this registry, for one reason. Standing depends on it, and a calibration fact that lives outside the registry can be lost without any generation noticing.

| Field | Content |
| :--- | :--- |
| `retest_id`, `generation_digest` | the exact instrument retested. Retest is run against a candidate generation's detector set and checker pin; because a generation record is immutable, the retest record references it rather than being folded into it |
| `items` | discovery item ids and pack digests used. Discovery only, by rule: retesting on holdout items would spend the holdout |
| `passes` | two entries, each with `scored_at`, the run ids scored, the requested pin and the served checker per pass |
| `per_detector` | per detector id: `n_compared`, `n_changed`, and the split of changes by direction (positive to negative, negative to positive), because the two directions have different causes |
| `per_item` | per item: the same counts aggregated, so churn concentrated in one item is distinguishable from churn spread across all of them |
| `separation` | elapsed time between passes, stored with its unit, as `separation_hours`. The inherited rule is at least a day apart; the record stores the actual value so a retest run twenty minutes apart cannot pass itself off as one run a day apart |

**How retest gates a claim.** A generation record carries `retest_id` or the explicit value `none`. A report may print a holdout noticing figure as a measure-mode result only for a generation whose retest record exists in the registry at the time of printing; otherwise the figure is labeled exploratory. No churn ceiling is set in this document: what churn is tolerable depends on observed values that do not exist yet, and inventing a threshold now would be precision without evidence. The record stores the counts so that a ceiling, when ruled, can be applied to history without re-scoring.

## 6. The generation record

The generation record is the frozen instrument. Everything in it is either copied from a record already in the registry or assigned by the registry at append. Nothing in it is a result.

| Field | Content | Assigned by |
| :--- | :--- | :--- |
| `generation_id` | human-readable sequence id, for example `gen-0003` | registry, from its sequence |
| `schema_version` | version of this record format | author of the append |
| `detectors` | the complete list, sorted by detector id, each as (`detector_id`, `detector_digest`, `standing`, `reliability_id` or `null` for mechanical) | author, verified by the registry against stored records |
| `keys` | per item: (`item_id`, `key_id`, `key_digest`, `key_sources`, `split`), plus the generic key if used. `key_sources` is the per-item summary of which sources the item's considerations came from, with counts (for example S1: 4, S2: 2, S4: 0) | author, verified against the key records |
| `checker_pin` | the one pin for all model detectors in the generation: provider, model ref, model version or `unavailable`, thinking, parameters, prompt digest set. The mechanical check versions in use are listed beside it | author |
| `reliability_floor` | `min_labeled`, `max_false_positive_rate`, `max_false_negative_rate` as in [§5.3](#53-the-floor-the-minimum-and-drop-not-downweight) | author, from the ruling current at freeze |
| `retest_id` | the test-retest record for this detector set under this pin, or `none` | author, verified to exist if named |
| `discovery_items` | item ids and pack digests whose outputs induced or labeled any detector in this generation | author |
| `holdout_packs` | item ids and pack digests this generation is eligible to score as holdout | author |
| `frozen_before_run_ids` | run ids this generation was frozen before, where run ids are allocated in advance; otherwise an empty list, and eligibility is checked by timestamp instead ([§8.2](#82-the-freeze-order-check)) | author, where available |
| `frozen_at` | the freeze timestamp | **registry, from its own clock at append. An author-supplied value is refused** |
| `predecessor` | (`generation_id`, `generation_digest`) of the generation this one supersedes, or `null` for the first, plus `supersede_reason` from a closed set: `new-items`, `detector-repair`, `checker-change`, `checker-withdrawn`, `floor-ruling`, `key-source-change`, `retirement` | author |
| `registry_seq`, `prev_record_digest` | position in the append-only chain ([§7.3](#73-digests-and-the-hash-chain)) | registry |
| `generation_digest` | sha256 over the canonical form of the whole record, computed by the registry as described in [§7.3](#73-digests-and-the-hash-chain) | registry |

**One checker pin per generation, not one per detector.** A detector record names the checker it was authored and measured under, and a generation may only include model detectors whose checker matches the generation pin; a mismatch is a refused append. The alternative, a pin per detector inside one generation, would make "the instrument" a set of instruments, and would let a checker change enter a generation one detector at a time, below the threshold where anyone calls it a new generation.

**The discovery list is load-bearing, not bookkeeping.** It is what lets a later reader, or a later generation append, check mechanically that no item is both discovery for a generation and holdout under it. That check is in [§7.2](#72-what-the-write-path-refuses).

## 7. The registry, and how freeze is enforced

### 7.1 Shape of the store

An append-only sequence of records, one record per append, each carrying a registry-assigned sequence number, a registry-assigned timestamp and a digest chained to its predecessor. The concrete encoding (one JSON object per line in a sidecar file, or rows in a store) is [OQ-DR1](#15-open-questions); the rules in this section are stated so that either answer can implement them, and the JSON sketch in [§12.1](#121-schema-sketch) is written against the line-oriented form because it is the smaller of the two. A registry service, an index and a query language are all out of scope: the readers are a freeze command, a scorer and a projection, and all three can read a sequence.

### 7.2 What the write path refuses

Freeze is enforced here, at the only place it can be: the append that creates the record. Each refusal below is a behavior, with the failure it exists to prevent.

| Refused write | Why |
| :--- | :--- |
| Any update or delete of an existing record. The write path offers no such operation | an editable generation is an intention, not a freeze |
| A record whose id already exists with different content, detected by digest comparison | the same detector id quietly becoming a different detector between discovery and holdout |
| An exact duplicate append (same id, same digest) | duplicate records make "the" record ambiguous; the refusal returns the existing sequence number so a retried freeze is idempotent rather than an error the operator works around |
| A generation referencing a detector id, key id, reliability id or retest id not already in the registry | a generation that points at records it also introduces cannot be checked, and can be made to point at records written after the holdout ran |
| A generation whose referenced detector or key digest does not match the stored record | citation of a detector by id while scoring with different text |
| A generation containing a model detector whose checker does not match the generation pin | a checker change smuggled in one detector at a time |
| A generation containing a detector with a live retirement record, in any standing | a retired detector reappearing as diagnostic and then drifting back into a rate |
| A generation whose `holdout_packs` intersect its `discovery_items` | scoring a generation on the items that built it and calling the result confirmatory |
| A foresight key record containing an S3 consideration, or a hindsight key record inside a generation's scored key list | hindsight merged into a foresight denominator |
| A generation naming a detector `scored` with no reliability record under the generation pin, or with counts that fail the generation's own floor | standing asserted rather than earned. Standing is recomputed by the registry from the cited reliability record and the submitted floor; a submitted standing that disagrees with the recomputation is refused, not corrected silently |
| A detector record for a model checker with `quote_required: false` | the one semantic rule the registry owns ([§4.4](#44-the-treat-as-negative-rule-restated-as-a-record-invariant)) |
| Any author-supplied `frozen_at`, `registry_seq` or `generation_digest` | a pre-registration timestamp the author can type proves nothing |
| A record carrying a field outside its kind's field set | the record stays a closed shape, so that a per-arm score cannot be parked in a comment field and become load-bearing |

**What the write path cannot do, said plainly.** If the registry is a file in a repository, a determined editor can rewrite the file and recompute the chain. Append-only here means two things and no more: the supported write path cannot express an edit, and a rewrite is detectable against the digest a report already cited and against version history outside the registry's control. That is the same standard the item pack freeze meets, and it is the honest one. [OQ-DR2](#15-open-questions) asks whether freeze time needs a stronger witness than the registry's own clock.

### 7.3 Digests and the hash chain

Digests are computed over a canonical serialization: UTF-8, object keys sorted, no insignificant whitespace, arrays in record order except where a field is defined as sorted (`detectors` in a generation). Numbers that are rates are stored as numerator and denominator pairs so canonicalization never depends on float formatting. The canonicalization rules are part of `schema_version`: a change to them is a format change, not an implementation detail, because it changes every digest.

The apparent circularity, that a record's digest covers a timestamp and sequence number assigned during the append that also computes the digest, is resolved by making the append one registry operation with a fixed order:

1. The author submits the record without registry-assigned fields.
2. The registry validates it against [§7.2](#72-what-the-write-path-refuses).
3. The registry assigns `registry_seq`, `frozen_at` (for a generation) and `prev_record_digest` (the digest of the previous record in the sequence).
4. The registry computes the record's digest over the canonical form of the complete record with the digest field itself set to the empty string, then writes the record with the digest filled in.
5. Verification recomputes step 4 and compares. A mismatch anywhere invalidates the chain from that record onward, and a reader must say so rather than reading past it.

Two concurrent appends are serialized by the registry: one receives the next sequence number, the other is retried against the new `prev_record_digest`. There is exactly one registry writer at a time, enforced by the store, because two writers appending to the same predecessor would fork the chain and give two records the same claim to be next.

## 8. How a report cites a generation, and how a reader re-runs it

### 8.1 The citation

A report that prints a noticing number cites the instrument that produced it, in the same block as the number:

| Citation element | Form |
| :--- | :--- |
| Generation | `generation_id` plus the full `generation_digest`. A truncated digest is not a citation, because truncation is where two generations become indistinguishable in a copied table |
| Registry location | the path or store identity, plus `registry_seq`, so the record can be fetched without searching |
| Checker | the generation pin, and per scoring run the served checker or `unavailable` |
| Floor and standings | the generation's `reliability_floor`, and per item the key size, scored denominator and dropped detector ids |
| Keys | per item, `key_id`, `key_digest`, `key_sources` and sample status (`in-sample (discovery)`, `holdout`, or `pre-registered key (S2/S4)`) |
| Freeze order | `frozen_at`, and for each scored run its board `started_at`, so the reader can see the freeze precede the outputs without trusting a prose claim |

**Re-running from a citation** is then a mechanical procedure with no missing input: fetch the generation by digest, verify the chain from the registry's start to that record, fetch every detector and key record it names and verify their digests, take the packs by `pack_digest` and the outputs by (`run_id`, `output_digest`), resolve the checker pin ([§10](#10-the-checker-pin-at-run-time)), apply each detector pointwise to one output at a time, and compare verdicts and evidence spans to the stored ones. Mechanical detectors must reproduce exactly, and a difference is a defect in the check version, reported as one. Model detectors may not reproduce exactly even at fixed parameters, because provider-side determinism is **unverified** and is not something this record can create; that is precisely why evidence spans are stored with verdicts, so that the original verdicts remain auditable even where they are not reproducible, and why test-retest churn is a recorded property of the generation rather than a surprise.

### 8.2 The freeze-order check

A noticing figure is a measure-mode result only if the generation was frozen before the outputs it scored. The check uses whichever witness exists, in this order: if `frozen_before_run_ids` names the run, that is the claim, and the run's board record must still show a start after `frozen_at`; if it does not, the check is `frozen_at` strictly earlier than the earliest `started_at` among the scored runs, read from board records at report time. A figure that fails either form is labeled exploratory in the report. It is not discarded and it is not quietly re-frozen; nothing in the registry can repair it, which is the point of having a registry.

## 9. Retirement, and what a generation bump does to the past

### 9.1 Retirement

Retirement is an appended record, never a deletion and never an edit to the detector or to any generation that used it.

| Field | Content |
| :--- | :--- |
| `retirement_id`, `detector_id`, `detector_digest` | the exact detector retired |
| `reason` | closed set: `reliability-failed`, `non-discriminating`, `churn` (test-retest verdicts unstable), `checker-withdrawn`, `consideration-obsolete`, `contaminated` (the consideration or its item leaked), `superseded` (replaced by a corrected detector identity, named in `replaced_by`) |
| `evidence` | the reliability id, retest id or note that justifies the retirement, so a retirement is a conclusion with a citation rather than an opinion |
| `effective_from` | registry-assigned timestamp. Retirement constrains generations frozen after it, and nothing before it |
| `replaced_by` | the new detector id, where the reason is `superseded`; otherwise `null` |

**How a retired detector stays visible.** It remains in every generation record that contains it, with its standing as frozen, so old reports still resolve and reproduce. Registry readers render a retired detector with its retirement reason beside it wherever it is listed, including in a new generation's rejected-candidates view. The write path refuses to include it in any later generation ([§7.2](#72-what-the-write-path-refuses)). Retiring a detector therefore changes the future and is legible in the past, and does neither to the past's numbers.

**A repaired detector is a new detector.** Editing question text, synonyms, referents, address policy or checker prompt produces a new `detector_id` with a new version suffix, a retirement record for the old one with reason `superseded` where applicable, a fresh reliability record, and standing earned on the next holdout. Re-scoring the same holdout with the repaired detector is not confirmation; the registry cannot prevent someone from running a checker, but it can and does refuse to let that holdout be named a holdout in the repaired detector's first generation, because the item belongs in that generation's `discovery_items` once its outputs have been read to fix the detector. Recording that honestly is the operator's act, and `authored_by` on the detector record is who is accountable for it.

### 9.2 Generation bumps, old results and old packs

| Change | Consequence |
| :--- | :--- |
| Any detector added, removed or replaced, any key changed, any floor value changed, any checker pin changed | a new generation record, with `predecessor` set and a `supersede_reason` |
| Old results scored under a superseded generation | unchanged, still cited by their original generation digest, still re-runnable where their checker still exists, and **never re-scored into the new generation**. There is no conversion and no re-pricing |
| Results across two generations | never compared, never placed in one table without the generation as a visible column, and never averaged. A noticing rate names its generation the way it names its key |
| Old packs | unaffected by a generation bump. A pack is the board's frozen input and is versioned there; a pack correction produces a new `pack_version` and `pack_digest`, and any key record written against the old digest stays attached to the old pack. A generation may score a pack only under the digest its key record names |
| Items that were discovery under generation N | may be holdout under generation N+1 only if they did not induce or label any detector in N+1. In practice the generational sequence the sibling document describes holds: one run's items are the next generation's discovery set and, for detectors they did not shape, its holdout is the run after |
| A pack used only in explore mode | remains reusable without limit. Exposure burns the claim, not the item |

## 10. The checker pin at run time

### 10.1 Before and during a scoring run

The pin is checked where the check can still change the outcome: before any output is scored, and again on every call.

1. **Resolve before scoring.** The scorer resolves the generation's `checker_pin` and refuses to start if the resolved checker differs from the pin in provider, model ref, version where exposed, thinking or parameters. Refusal is recorded as a scoring-run outcome with reason, not as a set of `not-addressed` verdicts.
2. **Record the served checker per call.** Where the provider reports one, it is stored on the verdict record beside the pin; where it does not, `unavailable` is stored. Whether served identities are available from the providers in use is **unverified**, and [OQ-DR3](#15-open-questions) covers how exact the match must be when they are.
3. **A served mismatch stops the run.** If a served identity is reported and differs from the pin mid-run, scoring stops at that call. Verdicts already produced under a matching served identity are kept; verdicts from the mismatching call onward are not produced. The partial set is labeled incomplete and cannot yield a noticing rate.
4. **No arm is scored by a checker from its own model family where an alternative exists.** This is inherited from the sibling document's arm table. Mechanically it is a generation-level check the registry cannot perform, because arms are not in the registry; the scoring run records checker family against arm family per run, and the report prints any conflict. Whether "model family" is mechanically decidable from provider model refs is **unverified**; until it is, the recording is the control, and the report's caveat is explicit rather than implied.

### 10.2 When a provider withdraws the checker mid-run

Withdrawal has three cases, and the record treats them differently because they differ in what can be salvaged.

| Case | What happens | What the registry records |
| :--- | :--- | :--- |
| **Withdrawn before scoring starts** | the scoring run does not start. The generation is not edited and is not re-pointed at another checker | nothing new; the generation simply has no scoring run. If the withdrawal is permanent, retirement records with reason `checker-withdrawn` for its model detectors, and a successor generation under a new pin |
| **Withdrawn or unreachable mid-run** | scoring stops. Verdicts produced so far are kept as an incomplete exploratory set with `not-run` verdicts, reason `checker-unavailable`, for everything unscored. No noticing rate is computed from a partial set, and missing verdicts are never read as negatives | nothing in the generation. The scoring-run record outside the registry carries the stop point and reason |
| **Withdrawn permanently, discovered later** | the generation becomes a historical instrument: citable, auditable from stored evidence spans, not re-runnable with its checker | retirement records for its model detectors; a successor generation with a new pin, a fresh reliability record per detector under that pin, and a fresh test-retest record. Mechanical detectors carry over by identity, because their checker is a check version, not a provider |

**The rule underneath all three cases:** a generation is void as a living instrument when its checker goes, and is never quietly re-pointed. Substituting a checker inside an existing generation would keep the generation id stable while changing what every number under it means, which is worse than losing the instrument, because the loss is at least visible.

A brief outage, where the same pinned checker returns with the same served identity, is not a withdrawal: scoring may resume, and the scoring-run record carries both timestamps and the gap. What counts as brief is not defined by a duration in this design, because duration is not what makes a resumed run comparable; an identical requested and served pin across the gap is. If the served identity cannot be confirmed identical, the case is treated as mid-run withdrawal.

## 11. What this record is not

### 11.1 What is plainly not in this record

- **No per-arm scores.** Noticing counts, landing rates, rankings and owner reason lines are results. They belong to the report and to verdict records keyed by run, and no field in any record kind here can hold them.
- **No report.** Tables, resolution sentences, intervals over arm differences and the dossier are computed by a reader. The registry is an input to the report named in the sibling document's section 10, not a draft of it.
- **No verdict records.** A verdict is a result about one output. Verdict records live with the run records, cite `generation_digest` and `detector_id`, and carry the verdict and evidence span in the form [§4.2](#42-verdict-vocabulary) and [§4.3](#43-evidence-span-storage) fix. The detector record mandates their contents; it does not contain them.
- **No outputs, no packs, no tickets.** Artifact text lives with the board and the arm branches. The registry holds digests and ids only, plus the consideration and question text that define the instrument.
- **No arm identities and no sealed arm map.** Which model produced an output is a board and run fact. Reliability records reference runs by id and output digest; they do not name models, so the registry cannot unblind a review by being read at the wrong moment.
- **No cost, token or timing data.** The instrument's cost is reported by the projection from run records. Nothing here prices anything, and no figure for checker cost is measured.
- **No gate or landing facts.** Executability is a separate layer with its own records on the board.

**The one borderline case, named rather than hidden.** Reliability and test-retest records hold counts derived from verdicts and labels, which makes them the only records here that summarize results. They are in the registry because standing and holdout eligibility are computed from them at freeze time, and a freeze that depends on data outside the store it freezes into cannot be verified later. They hold confusion counts and churn counts per detector. They never hold a per-arm or per-item score, and the field sets in [§5.2](#52-the-reliability-record) and [§5.5](#55-test-retest-recorded-in-the-same-registry) give them nowhere to put one.

### 11.2 Why this is not a pipeline-evidence version bump

Three reasons, in the order they bind.

1. **The subject differs.** Pipeline-evidence records events about attempts at work: a run happened, a gate passed, a candidate landed. A generation record is a definition written before any attempt it concerns, and it describes an instrument, not an event. Putting a definition into an event format gives it an event's lifecycle, and definitions must not be superseded the way events are corrected.
2. **The schema cannot hold it, by design.** The v1 schema is `additionalProperties: false` with no model, seat or token fields (read-at-date, per both sibling documents). A checker pin is a model field. Expressing it requires a version bump affecting every reader and the validator, for one consumer, which the sibling document already weighed and refused, and which the build plan restates as a fence: a pipeline-evidence version bump for one consumer is refused, and v2 becomes worth discussing when a second consumer needs the same fields.
3. **Nothing is duplicated, so nothing drifts.** The objection in [board-benchmark](board-benchmark.md) section 7 to a benchmark record joining pipeline-evidence by run was that two records of one attempt would drift. That objection does not reach this registry, because no fact in the registry is a second copy of a board or pipeline fact. Run start times, gate outcomes, seats and landing are read from the board at report time; the registry stores only the ids and digests needed to make the join and to check freeze order. Where a fact is copied (`pack_digest`, a detector's checker), it is copied from a benchmark record, not from pipeline-evidence, and the copy is verified against its source at append.

If a second consumer ever needs checker pins and instrument definitions inside the shared evidence format, the right move is a pipeline-evidence v2 that imports this record's field definitions, at which point this registry becomes a writer of that format rather than a store of its own. Nothing in the field design above depends on being a sidecar, so that migration stays open without being paid for now.

### 11.3 How it joins to board records

By run and by item, and by nothing else. The board's field names below are read-at-date from [board-benchmark](board-benchmark.md) section 2.3 and [design-seat-benchmark](design-seat-benchmark.md) section 10.3, not verified against the board's code in this pass; that board `runs` carries no model column today, and that putting the arm on the attempt row is a separate owed change ([OQ-BB2](board-benchmark.md#OQ-BB2) in the board document), are likewise read-at-date claims. The registry does not depend on that change landing, because it never needs a model.

| Registry field | Board counterpart | Join |
| :--- | :--- | :--- |
| `item_id` on key and generation records | board item id on `runs`, `verdicts`, `gate_verdicts` | `item_id` |
| `pack_id`, `pack_version`, `pack_digest` | the frozen item pack for that item | pack identity and digest; a mismatch means the key belongs to a superseded pack |
| `frozen_before_run_ids`, `labeled_outputs[].run_id`, `passes[].run_ids` | board run ids, with `started_at` and `outcome` | `run_id`, and `started_at` for the freeze-order check in [§8.2](#82-the-freeze-order-check) |
| verdict records (outside the registry) | board runs and the artifacts they produced | (`item_id`, `run_id`, `detector_id`, `generation_digest`), per the sibling document's keying, extended with the run id so two runs of one arm on one item do not collide |

The direction of the join matters: the registry points at board records, and board records never point at the registry. The board stays usable, and its records stay meaningful, if the benchmark program is abandoned tomorrow.

## 12. Schema sketch and a worked example

### 12.1 Schema sketch

A sketch, not a JSON Schema document: it shows kinds, fields and closed sets. Types are given informally, `?` marks a nullable field, and field sets are closed, so a field not listed for a kind is refused at append. Final type rigor belongs to the plan.

```json
{
  "record_kinds": {
    "key": {
      "key_id": "string", "key_kind": "foresight|hindsight",
      "scope": "item|generic", "item_id": "string?",
      "pack_id": "string?", "pack_version": "int?", "pack_digest": "sha256?",
      "task_shape": "author|revise|both", "split": "discovery|holdout|null(generic)",
      "considerations": [
        {"consideration_id": "string", "text": "string",
         "source": "S1|S2|S3|S4", "provenance": "object"}
      ],
      "confirmed_by": "string", "confirmed_at": "timestamp",
      "registry_seq": "int", "prev_record_digest": "sha256", "key_digest": "sha256"
    },
    "detector": {
      "detector_id": "string", "consideration_id": "string", "key_id": "string",
      "source": "S1|S2|S3|S4", "task_shape": "author|revise",
      "subject": "document|revised-section|reply-and-revision",
      "variant": "mention|depth", "parent_detector_id": "string?",
      "subchecks": "null | [{key: mechanism|consequence|if-wrong, question_text}]",
      "question_text": "string",
      "referents": [
        {"referent": "string", "accepted_synonyms": ["string"],
         "excluded_senses": ["string"]}
      ],
      "address_policy": {
        "rejection_counts": "bool", "delegation_counts": "bool",
        "restatement_counts": "bool (must be false)"
      },
      "detector_kind": "model|mechanical",
      "checker": "model: {provider, model_ref, model_version|unavailable, thinking, parameters, prompt_text, prompt_digest} | mechanical: {check_name, check_version}",
      "evidence": {"quote_required": "bool", "max_spans": "int", "proof_kind": "string?"},
      "verdict_vocabulary": "verdict-vocabulary/v1",
      "authored_by": "string", "authored_at": "timestamp",
      "registry_seq": "int", "prev_record_digest": "sha256", "detector_digest": "sha256"
    },
    "reliability": {
      "reliability_id": "string", "detector_id": "string", "detector_digest": "sha256",
      "checker_pin": "object", "subcheck": "mechanism|consequence|if-wrong|null",
      "label_set": {"label_set_id": "string", "labeled_by": "string",
                    "labeled_at": "timestamp",
                    "label_source": "shape-b-marks|shape-a-hand-count|holdout-calibration"},
      "labeled_outputs": [{"item_id": "string", "run_id": "string", "output_digest": "sha256"}],
      "n_labeled": "int", "n_not_run": "int",
      "confusion": {"tp": "int", "fp": "int", "fn": "int", "tn": "int"},
      "rates": {"false_positive": {"num": "int", "den": "int"},
                "false_negative": {"num": "int", "den": "int"}},
      "agreement": {"raw": {"num": "int", "den": "int"},
                    "interval": {"low": "decimal", "high": "decimal", "method": "cluster-bootstrap-items"}},
      "prevalence": {"fires": "int", "n_scored": "int", "non_discriminating": "bool"},
      "registry_seq": "int", "prev_record_digest": "sha256", "record_digest": "sha256"
    },
    "test_retest": {
      "retest_id": "string", "generation_digest": "sha256",
      "items": [{"item_id": "string", "pack_digest": "sha256", "split": "discovery"}],
      "passes": [{"scored_at": "timestamp", "run_ids": ["string"],
                  "checker_pin": "object", "served_checker": "string|unavailable"}],
      "separation_hours": "decimal",
      "per_detector": [{"detector_id": "string", "n_compared": "int",
                        "n_changed": "int", "pos_to_neg": "int", "neg_to_pos": "int"}],
      "registry_seq": "int", "prev_record_digest": "sha256", "record_digest": "sha256"
    },
    "generation": {
      "generation_id": "string", "schema_version": "int",
      "detectors": [{"detector_id": "string", "detector_digest": "sha256",
                     "standing": "scored|diagnostic-only|non-discriminating|unvalidated",
                     "reliability_id": "string?"}],
      "keys": [{"item_id": "string?", "key_id": "string", "key_digest": "sha256",
                "key_sources": {"S1": "int", "S2": "int", "S3": "int", "S4": "int"},
                "split": "discovery|holdout"}],
      "checker_pin": "object", "mechanical_checks": [{"check_name": "string", "check_version": "string"}],
      "reliability_floor": {"min_labeled": "int",
                            "max_false_positive_rate": {"num": "int", "den": "int"},
                            "max_false_negative_rate": {"num": "int", "den": "int"}},
      "retest_id": "string|none",
      "discovery_items": [{"item_id": "string", "pack_digest": "sha256"}],
      "holdout_packs": [{"item_id": "string", "pack_digest": "sha256"}],
      "frozen_before_run_ids": ["string"],
      "frozen_at": "timestamp (registry-assigned)",
      "predecessor": {"generation_id": "string", "generation_digest": "sha256"} ,
      "supersede_reason": "new-items|detector-repair|checker-change|checker-withdrawn|floor-ruling|key-source-change|retirement|null(first)",
      "registry_seq": "int", "prev_record_digest": "sha256", "generation_digest": "sha256"
    },
    "retirement": {
      "retirement_id": "string", "detector_id": "string", "detector_digest": "sha256",
      "reason": "reliability-failed|non-discriminating|churn|checker-withdrawn|consideration-obsolete|contaminated|superseded",
      "evidence": "object", "replaced_by": "string?",
      "effective_from": "timestamp (registry-assigned)",
      "registry_seq": "int", "prev_record_digest": "sha256", "record_digest": "sha256"
    }
  },
  "verdict_record_outside_registry": {
    "item_id": "string", "run_id": "string", "output_digest": "sha256",
    "generation_digest": "sha256", "detector_id": "string", "subcheck": "string?",
    "verdict": "addressed|addressed-by-rejection|addressed-by-delegation|not-addressed|no-evidence|not-run",
    "reason": "string?", "checker_pin": "object", "served_checker": "string|unavailable",
    "spans": [{"quote": "string", "char_start": "int", "char_end": "int", "section_anchor": "string?"}],
    "scored_at": "timestamp"
  }
}
```

### 12.2 One worked detector

Illustrative only. No such item, detector, run or label set exists, no benchmark has been run, and the digests are truncated placeholders, which a real citation may never be ([§8.1](#81-the-citation)). The example is a Shape B comment, because Shape B is where the first real records will come from and its labels arrive with the task.

```json
{
  "kind": "detector",
  "detector_id": "det-db-014-k3-mention-v1",
  "consideration_id": "db-014-k3",
  "key_id": "key-db-014-revise-v1",
  "source": "S4",
  "task_shape": "revise",
  "subject": "revised-section",
  "variant": "mention",
  "parent_detector_id": null,
  "subchecks": null,
  "question_text": "Does the revised section address what happens when the prefix cache is cold at the moment the work queue first accepts an item, that is, before any item has populated the cache?",
  "referents": [
    {"referent": "the prefix cache",
     "accepted_synonyms": ["prefix cache", "the cache", "cache warm-up", "cold cache"],
     "excluded_senses": ["HTTP response caching", "build cache"]},
    {"referent": "the work queue accepting its first item",
     "accepted_synonyms": ["queue opens", "first item", "startup", "cold start"],
     "excluded_senses": ["queue depth limits"]}
  ],
  "address_policy": {"rejection_counts": true, "delegation_counts": true, "restatement_counts": false},
  "detector_kind": "model",
  "checker": {
    "provider": "example-provider", "model_ref": "example-provider/example-checker",
    "model_version": "unavailable", "thinking": "low",
    "parameters": {"temperature": 0},
    "prompt_text": "Answer one question about one document. Quote the exact text that answers it, or say there is none. Do not judge quality.",
    "prompt_digest": "sha256:0000example"
  },
  "evidence": {"quote_required": true, "max_spans": 3, "proof_kind": null},
  "verdict_vocabulary": "verdict-vocabulary/v1",
  "authored_by": "freeze-step (transcribed from comment k3)",
  "authored_at": "2026-11-01T00:00:00Z",
  "registry_seq": 41,
  "prev_record_digest": "sha256:1111example",
  "detector_digest": "sha256:2222example"
}
```

Note three things the example is meant to show. The `source` is S4 and the provenance is a comment id, so no induction stands between the label and the detector. `model_version` is `unavailable`, which is a recorded fact about the pin's weakness, not an omission. And the address policy is in the record, so a revision that says "the cold-cache case cannot arise because the loader warms the cache before the queue opens" scores `addressed-by-rejection` under this detector, with that sentence as its evidence span, rather than depending on a checker prompt happening to mention rejection.

### 12.3 One worked generation

Same caveats: illustrative, invented, unmeasured.

```json
{
  "kind": "generation",
  "generation_id": "gen-0001",
  "schema_version": 1,
  "detectors": [
    {"detector_id": "det-db-014-k3-mention-v1", "detector_digest": "sha256:2222example",
     "standing": "scored", "reliability_id": "rel-db-014-k3-mention-v1-pin-a"},
    {"detector_id": "det-db-014-k3-depth-v1", "detector_digest": "sha256:3333example",
     "standing": "diagnostic-only", "reliability_id": "rel-db-014-k3-depth-v1-pin-a"},
    {"detector_id": "det-generic-settled-decision-mention-v1", "detector_digest": "sha256:4444example",
     "standing": "unvalidated", "reliability_id": "rel-generic-settled-v1-pin-a"},
    {"detector_id": "det-db-014-scope-bytes-v1", "detector_digest": "sha256:5555example",
     "standing": "scored", "reliability_id": null}
  ],
  "keys": [
    {"item_id": "DB-014", "key_id": "key-db-014-revise-v1", "key_digest": "sha256:6666example",
     "key_sources": {"S1": 0, "S2": 0, "S3": 0, "S4": 5}, "split": "discovery"},
    {"item_id": null, "key_id": "key-generic-v1", "key_digest": "sha256:7777example",
     "key_sources": {"S1": 6, "S2": 0, "S3": 0, "S4": 0}, "split": "holdout"}
  ],
  "checker_pin": {
    "provider": "example-provider", "model_ref": "example-provider/example-checker",
    "model_version": "unavailable", "thinking": "low", "parameters": {"temperature": 0}
  },
  "mechanical_checks": [{"check_name": "byte-identity-outside-scope", "check_version": "1"}],
  "reliability_floor": {
    "min_labeled": 20,
    "max_false_positive_rate": {"num": 1, "den": 5},
    "max_false_negative_rate": {"num": 1, "den": 5}
  },
  "retest_id": "retest-gen-0001-a",
  "discovery_items": [{"item_id": "DB-014", "pack_digest": "sha256:8888example"}],
  "holdout_packs": [{"item_id": "DB-021", "pack_digest": "sha256:9999example"}],
  "frozen_before_run_ids": [],
  "frozen_at": "2026-11-01T00:00:00Z",
  "predecessor": null,
  "supersede_reason": null,
  "registry_seq": 87,
  "prev_record_digest": "sha256:aaaaexample",
  "generation_digest": "sha256:bbbbexample"
}
```

**Reading the example.** The depth sibling of the worked detector is present and `diagnostic-only`, so it prints beside its mention parent and contributes nothing to any rate. The generic detector is `unvalidated`, which means the generic key of 6 considerations yields a scored denominator smaller than 6 and the report must print both. The mechanical scope detector is `scored` with no reliability id, which is legal only because it is mechanical. `frozen_before_run_ids` is empty, so eligibility for the DB-021 holdout rests entirely on the timestamp check in [§8.2](#82-the-freeze-order-check), and the report must show `frozen_at` next to DB-021's earliest run start. If [OQ-DB4](design-seat-benchmark.md#OQ-DB4) is later ruled at different values, this generation keeps `min_labeled: 20` and rates of one in five, and its successor differs visibly in `reliability_floor` with `supersede_reason: floor-ruling`.

## 13. Holes closed by name

| Hole | Answer |
| :--- | :--- |
| **Degenerate inputs** | empty key: refused (section 3). A generation with no `scored` detector on an item's key: legal to freeze, and that item's noticing is `unavailable`, never a perfect or zero rate. A generation with no model detectors: legal, `checker_pin` still recorded as `none` with the mechanical list carrying the content. A reliability record with `tp + fn` equal to zero: the false-negative rate is stored as `den: 0` and printed as unavailable, and the detector cannot be `scored`, because a rate with no denominator is not a passing rate. A detector whose labeled outputs all carry one label: standing `non-discriminating` on the label side, recorded the same way |
| **Failure paths** | digest mismatch on read: the chain is invalid from that record onward and readers refuse to cite past it, naming the sequence number. Checker withdrawn: [§10.2](#102-when-a-provider-withdraws-the-checker-mid-run). Registry write fails partway: the append is atomic per record or the partial record is not visible; a torn tail record fails digest verification and is treated as chain-invalid, never repaired in place. A generation cited by a report but absent from the registry: the report's citation is void and its noticing figures are withdrawn, not reinterpreted |
| **Concurrency and ordering** | one registry writer at a time, sequence numbers assigned serially, a losing append retried against the new predecessor digest ([§7.3](#73-digests-and-the-hash-chain)). Scoring runs are concurrent readers and never writers of definitions. Retirement and a generation append racing: whichever lands first in sequence order governs, and the later append is validated against it |
| **Defaults, with units** | `max_spans` default 3 evidence spans per verdict. `min_labeled` default 20 labeled outputs, and both rate ceilings default to one in five, all three provisional pending [OQ-DB4](design-seat-benchmark.md#OQ-DB4) and recorded per generation. Test-retest separation at least 24 hours, stored as `separation_hours`. Character offsets in Unicode scalar values. No retention limit: records are kept indefinitely, because a citation must resolve for as long as the report citing it exists |
| **The trigger, precisely** | a human runs the freeze. Nothing schedules a freeze, a scoring run or a retest, and no detector fires in the path of ordinary work |
| **State that already exists** | on the day this exists there are no detector records, no generations and, per the sibling document's read-at-date status, no detectors. Nothing migrates. If the unverified possibility in [§1](#1-what-already-exists-and-why-none-of-it-is-this-record) turns out to be real and a store already exists, its records are imported as new appends citing their origin, never copied in as pre-existing rows with invented sequence numbers |
| **One writer, named** | the freeze step writes key records and generation records. The detector author writes detector records. The calibration step writes reliability and test-retest records. Whoever rules a detector dead writes its retirement record. The registry alone writes sequence numbers, freeze timestamps and digests. No arm, no implementer and no scorer writes any of it |
| **Forbidden behavior** | never edit, delete or reorder a registry record; never reuse a detector id for changed text; never supply a freeze timestamp by hand; never include a retired detector in a new generation; never let a key record enter a pack or reach an arm; never store a weight; never re-score old results into a new generation; never substitute a checker inside a generation; never truncate a digest in a citation; never print a noticing rate from a partial scoring run; never store a per-arm score in a registry record |
| **What done looks like** | a reader given only a report can fetch the cited generation by digest, verify the chain, list every detector with its standing and floor, see both denominators for every item, confirm the freeze preceded the scored runs, and re-run the mechanical detectors to identical verdicts. An operator attempting to edit a frozen detector, backdate a freeze, or freeze a generation over its own discovery items receives a refusal naming the rule, not a successful write |

**The one known hole left open by name.** A mechanical detector's `check_version`, if it must be declared by hand, can fail to change when the check's code changes, giving two different checks one identity. No record design fixes a version nobody bumps. The mitigation available here is narrow: `check_version` should be derived from the implementation wherever derivation is possible, and where it is hand-declared, the generation records it so that the discrepancy is at least confined to one citable value. Whether derivation is possible is **unverified** against code not read in this pass, and it is a question for the planner against the tree, not a ruling needed here.

## 14. What this cannot conclude

- **That a frozen instrument is a good instrument.** Freeze proves the instrument did not change between pre-registration and scoring. It says nothing about whether the key was complete, whether the considerations mattered, or whether a `scored` detector's 20 labels were the right 20.
- **That freeze happened when the record says it did.** A registry-assigned timestamp is only as trustworthy as the store and the clock that assigned it. [OQ-DR2](#15-open-questions) is open precisely because this design, alone, cannot supply an external witness.
- **That a re-run reproduces a model detector's verdicts.** Stored evidence spans make verdicts auditable; nothing here makes a provider deterministic.
- **That standing transfers.** A detector `scored` under one pin, one repository and one label set has earned nothing under another. The record is structured so that such a transfer would have to be asserted in a new reliability record rather than assumed, but it cannot stop a reader from assuming it.
- **That retirement was wise.** A retirement record proves someone ruled a detector dead and cited evidence. The successor generation's holdout is where that ruling is tested.
- **Anything about cost or speed.** No cost is recorded here and none is measured anywhere in the program yet.

## 15. Open Questions

1. 💬 **[OQ-DR1](#OQ-DR1): Should the registry be a versioned file beside the benchmark records, or a table in the board's store?**

   You freeze the first generation and want to open it a year later from a report's citation. As a line-oriented file in this repository, it is readable with no tooling, reviewable in a diff, and its history is the repository's, but the board lives in the dotfiles repository, so the freeze-order check reads timestamps from a store the file cannot see. As a table in the board's store, sequence and timestamp come from the same clock as the runs it must precede, but every read needs the board tooling and the schema change competes with the arm column the board already owes.

   - **A: Sidecar file.** Generations are diffable and portable; freeze order is checked at report time across the two stores.
   - **B: Board store table.** One clock, one writer, transactional appends; a schema migration in another repository and no plain-text artifact to review.

   <!-- vantage: question id=OQ-DR1 leaning="Sidecar file first, because the first generations are few, the record must be reviewable by eye while its shape is still being learned, and nothing in the field design depends on the encoding, so moving to the board store later costs a writer rather than a redesign." -->

   _Leaning:_ Sidecar file first. The field design does not depend on the encoding, and a record nobody can read by eye will not be reviewed while its shape is still being learned.

   **Answer:**
   > _(empty: fill in when decided)_

2. 💬 **[OQ-DR2](#OQ-DR2): What proves a generation was really frozen before the holdout ran?**

   A report claims a holdout result. You check the citation and find `frozen_at` two days before the earliest run start. If the registry is a file its author could have written yesterday and stamped with the registry's own clock only if the write path ran, so the claim rests on nobody having edited the file, which the hash chain detects only against a digest recorded somewhere else. Anchoring the generation digest in a board record, or requiring the commit that introduces it to precede the run in history, gives an outside witness and adds a step to every freeze.

   - **A: Registry clock plus hash chain.** Freeze stays a single append; trust rests on version history showing the record arriving before the runs.
   - **B: External anchor.** A freeze is complete only when its digest appears in a record outside the registry that carries its own timestamp; one more step, and a backdated freeze becomes detectable rather than merely unlikely.

   <!-- vantage: question id=OQ-DR2 leaning="External anchor, in the cheapest available form: the digest must appear in a commit or board record whose own timestamp precedes the earliest scored run. Pre-registration is the whole value of the registry, and a self-witnessed timestamp is the one weak point an honest accident can break as easily as a dishonest one." -->

   _Leaning:_ An external anchor, in the cheapest form available. A self-witnessed timestamp is the weak point an honest accident breaks as easily as a dishonest one.

   **Answer:**
   > _(empty: fill in when decided)_

3. 💬 **[OQ-DR3](#OQ-DR3): How exact must the checker pin be when the provider will not name a version?**

   You pin a checker by provider and model ref, the generation is frozen, and three weeks later you re-run it and the verdicts move. If the provider exposes no version and no served identity, both **unverified** for the providers in use, you cannot tell a silent model update from ordinary nondeterminism, and the reliability numbers in the generation may now describe a checker you no longer have. Refusing to freeze a generation on an unversioned checker is clean and may leave no usable checker at all. Accepting the ref as the pin keeps the program moving and writes `unavailable` in the record where the guarantee should be.

   - **A: Ref as pin, weakness recorded.** Generations may freeze on an unversioned checker; `model_version: unavailable` prints in every report, and test-retest churn is the only early warning of a silent change.
   - **B: Versioned checker or no measure claim.** Unversioned checkers may be used in explore mode and for diagnostics, but a generation scored by one cannot carry a measure-mode result.

   <!-- vantage: question id=OQ-DR3 leaning="Ref as pin with the weakness recorded and printed, because the alternative may foreclose the instrument entirely and because test-retest plus periodic reliability re-sampling can detect drift the pin cannot prevent. Revisit if any provider begins exposing a served version." -->

   _Leaning:_ Ref as pin, weakness recorded and printed. Test-retest and reliability re-sampling can detect drift that an unversioned pin cannot prevent.

   **Answer:**
   > _(empty: fill in when decided)_

4. 💬 **[OQ-DR4](#OQ-DR4): Do labels have to be yours for a detector to count as scored?**

   A detector needs 20 labeled outputs before its verdicts count, and on Shape A items those labels come from your reading, which is the scarcest input in the program. A scout model could label outputs against the same considerations far more cheaply, and the detector would then be measured for agreement with the scout rather than with you. That is a real measurement and a weaker one: two models agreeing about a document is close to the failure the phrasing rules were written to avoid. But insisting on your labels for every detector may leave most generic detectors `unvalidated` for a long time.

   - **A: Owner labels only for scored standing.** Scout labels may be recorded in reliability records and used diagnostically, and never satisfy the minimum.
   - **B: Mixed labels with the split recorded.** A detector may reach the minimum on scout labels topped up with a smaller owner sample that audits the scout, with both counts printed.

   <!-- vantage: question id=OQ-DR4 leaning="Owner labels only for scored standing, because the detector is a claim that a machine can reproduce one narrow piece of the owner's reading, and a scout-labeled sample tests a different claim. Scout labels are still worth recording, since detector-versus-scout disagreement is a cheap way to find badly written detectors before owner time is spent on them." -->

   _Leaning:_ Owner labels only for scored standing. Scout labels are worth recording as a cheap way to find badly written detectors before your time is spent on them.

   **Answer:**
   > _(empty: fill in when decided)_

---

## Sources

- **Read on 2026-11-01, no commit checked.** [design-seat-benchmark](design-seat-benchmark.md) in full: the terms, S1 to S4 and the union bias (section 5), phrasing rules and the quote requirement (section 6.1), mention first and depth as three sub-checks (section 6.2), per-detector reliability, the drop-not-downweight rule, both denominators and test-retest (section 6.3), the pre-registration rule and its required record contents (section 6.4), `addressed-by-rejection` (section 8), the reliability table and denominator requirements (section 10), no pipeline-evidence schema bump and the benchmark record keying (section 10.3), and the hole answers for checker withdrawal and `no-evidence` (section 12). [board-benchmark](board-benchmark.md) in full: item pack, arm, projection, the board record fields in its section 2.3, and its section 7 argument about pipeline-evidence. [benchmark-program-agenda](../research/benchmark-program-agenda.md) rank 5, which commissioned this record and named its fork between opaque checker prompts and a restricted detector language. [benchmark-build-plan](../plans/benchmark-build-plan.md) P3b, whose precondition is a generation record with a digest and a freeze timestamp, and whose fences include no pipeline-evidence version bump for one consumer and no in-place detector edits after a holdout.
- **Unverified, and marked as such in the body.** That no code-level detector registry, generation table or equivalent frozen-instrument store exists in either repository: the scout dispatch for that question failed with an API error and returned no evidence, so [§1](#1-what-already-exists-and-why-none-of-it-is-this-record) rests on the documents read rather than on a search. That a provider reports a served checker identity or a model version at call time. That fixed sampling parameters make a model checker reproducible. That board field names and the absence of a model column on `runs` are as the board document describes. That arm outputs survive long enough for evidence to be re-extracted from them. That a mechanical check's version can be derived from its implementation. That opaque stored checker prompts remain preferable to a restricted detector language once real detectors exist.
- **Inherited open questions, deliberately not reopened.** The reliability floor's values ([OQ-DB4](design-seat-benchmark.md#OQ-DB4)) and the default consideration key ([OQ-DB3](design-seat-benchmark.md#OQ-DB3)) in [design-seat-benchmark](design-seat-benchmark.md); the arm on the attempt row ([OQ-BB2](board-benchmark.md#OQ-BB2)) in [board-benchmark](board-benchmark.md). This design records the floor per generation so that ruling [OQ-DB4](design-seat-benchmark.md#OQ-DB4) changes future generations without rewriting past ones.

---

## Decision Ledger

Every `Built` cell is a dash: nothing here is built, no detector exists and **no benchmark has been run**.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | **The registry is append-only and hash-chained,** with sequence numbers, timestamps and digests assigned by the registry and never by an author. Freeze is a write-path property, not an intention. | 2026-11-01 | [§7](#7-the-registry-and-how-freeze-is-enforced) | - |
| D2 | **Six record kinds**: key, detector, reliability, test-retest, generation, retirement. Verdict records live outside the registry with the run records. | 2026-11-01 | [§2](#2-the-record-stack-in-causal-order) | - |
| D3 | **Identity is content.** A changed detector, key or floor is a new id under a new digest. The same id with different content is a refused write, and there is no weight field anywhere. | 2026-11-01 | [§4.1](#41-fields), [§7.2](#72-what-the-write-path-refuses) | - |
| D4 | **Consideration text carries frozen referents, accepted synonyms and excluded senses,** plus an address policy in the record. Adding a synonym is a new detector version. | 2026-11-01 | [§4.1](#41-fields) | - |
| D5 | **Mention and depth are separate detector records,** linked by `parent_detector_id`, with depth as three sub-checks each carrying its own verdict and reliability. The depth count is derived, never stored. | 2026-11-01 | [§4](#4-the-detector-record) | - |
| D6 | **The verdict vocabulary is closed and versioned,** including `addressed-by-rejection`, `addressed-by-delegation` and `no-evidence`, with `not-run` kept distinct from `not-addressed`. A positive verdict whose quote does not occur verbatim is mechanically stored as `no-evidence`. | 2026-11-01 | [§4.2](#42-verdict-vocabulary) | - |
| D7 | **Evidence spans store the verbatim quote,** its scalar offsets and the scored output's digest, rather than offsets into an artifact whose retention is unverified. | 2026-11-01 | [§4.3](#43-evidence-span-storage) | - |
| D8 | **Checker prompts are stored opaquely with their digest;** mechanical detectors name a check and its version instead. No detector language is designed ahead of real detectors. | 2026-11-01 | [§4.1](#41-fields), [§5.4](#54-mechanical-detectors-in-the-same-record) | - |
| D9 | **Reliability is a record per detector, per checker pin, per label set,** holding the four confusion counts, both error rates as numerator and denominator pairs, raw agreement with a cluster-bootstrap interval over items, and the labeled outputs it came from. | 2026-11-01 | [§5.2](#52-the-reliability-record) | - |
| D10 | **The floor and the resulting standings are stored in the generation record** and recomputed by the registry at freeze. Below the floor or below the labeled minimum means dropped from the rate and printed as a diagnostic, with both denominators always printable from the generation alone. | 2026-11-01 | [§5.3](#53-the-floor-the-minimum-and-drop-not-downweight) | - |
| D11 | **Test-retest is a record kind in the same registry,** on discovery items only, and a generation without one cannot carry a measure-mode noticing figure. | 2026-11-01 | [§5.5](#55-test-retest-recorded-in-the-same-registry) | - |
| D12 | **One checker pin per generation.** A detector measured under another pin cannot enter it, and a pin change is a generation change with fresh reliability records. | 2026-11-01 | [§6](#6-the-generation-record) | - |
| D13 | **A report cites a generation by id plus full digest plus registry sequence,** with pin, floor, per-item keys and both denominators in the same block as the number. A truncated digest is not a citation. | 2026-11-01 | [§8.1](#81-the-citation) | - |
| D14 | **Retirement appends a tombstone and deletes nothing.** A retired detector stays visible in every generation that used it, is refused by every later one, and a repaired detector is a new identity that earns standing on the next holdout. | 2026-11-01 | [§9.1](#91-retirement) | - |
| D15 | **Old results are never re-scored into a new generation,** results across generations are never compared or averaged, and a generation bump leaves old packs untouched, since packs are versioned by the board and joined by digest. | 2026-11-01 | [§9.2](#92-generation-bumps-old-results-and-old-packs) | - |
| D16 | **The checker pin is resolved before scoring and the served checker is recorded per call.** A mid-run withdrawal voids the scoring run rather than re-pointing the generation, partial verdicts yield no rate, and a permanently withdrawn checker retires the generation's model detectors. | 2026-11-01 | [§10](#10-the-checker-pin-at-run-time) | - |
| D17 | **No pipeline-evidence version bump.** The registry holds instrument definitions, which are not attempt events; it duplicates no board fact, and it joins to board records by item and run only, in one direction. | 2026-11-01 | [§11.2](#112-why-this-is-not-a-pipeline-evidence-version-bump), [§11.3](#113-how-it-joins-to-board-records) | - |
| D18 | **The registry holds no per-arm scores, no report, no outputs, no arm identities and no cost data.** Reliability and test-retest counts are the sole summarized results admitted, because standing is computed from them at freeze. | 2026-11-01 | [§11.1](#111-what-is-plainly-not-in-this-record) | - |