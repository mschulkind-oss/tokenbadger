---
title: "Mining what actually bit: hindsight keys validate the foresight key, they do not rank arms"
author: "designer seat"
date: 2026-11-01
status: in-review
stage: DESIGN
next: "Rule [OQ-HK1](#OQ-HK1) (the aging window before an item may be mined), [OQ-HK2](#OQ-HK2) (who adjudicates foreseeability) and [OQ-HK3](#OQ-HK3) (whether evidence outside the declared surface can make a consideration foreseeable). [OQ-HK4](#OQ-HK4), [OQ-HK5](#OQ-HK5) and [OQ-HK6](#OQ-HK6) can wait for the first mined item."
tags: [design, benchmark, design-seat, hindsight, consideration-key, noticing, leakage, evaluation]
summary: "Hindsight keys mined from landed implementations, fixes and incidents cannot rank arms fairly. Their defensible use is validating whether foresight keys under-sample, and tracking shared blind spots over time, under provenance, foreseeability and permanent exclusion rules."
vantage:
  status-chip: true
---

# Mining what actually bit: hindsight keys validate the foresight key, they do not rank arms

**Status:** 2026-11-01. Nothing built. **No benchmark has been run, no hindsight key has been mined, and no dollar figure anywhere in this document is measured.** Claims about neighboring documents were read on 2026-11-01 at the paths cited, with no commit checked. A wider scout survey of the tree was dispatched twice and returned nothing usable, so any claim that no other mechanism exists beyond the documents named in [§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient) is marked as an assumption where it appears.

> **In short.** A hindsight key is the only key that can contain a consideration every arm and every foresight reader missed, because it is derived from what later bit. That same property disqualifies it from ranking arms. Its defensible use is narrower and more valuable: it audits the foresight key, and over time it measures the field's shared blind spots.

**Why it matters.** The union key (S1 in [design-seat-benchmark section 5](design-seat-benchmark.md#5-where-considerations-come-from)) cannot contain a consideration no model noticed, and the pre-run key (S2) is bounded by one reader's foresight. Both denominators are therefore silent about the class of miss that matters most: the consideration nobody in the field saw, which is the one most likely to bite six months later. Only the record of what actually happened can name that class. Without an archaeology discipline, that record will still be read, informally, and its judgments will leak into rankings with none of the fairness controls this document specifies.

**The shape.** One archaeology pass per completed item: an excavator reads the landed implementation, follow-on commits, review comments on the eventual change, bug reports and post-incident documents, and derives candidate considerations, each carrying provenance and a confession of hindsight. A separate adjudicator classifies each as visible at design time or visible only in retrospect, using a mechanical base-commit presence test plus judgment. The frozen hindsight key is reported in its own column, feeds a key-validation finding and a blind-spot registry, and permanently burns the pack for any run whose arms could reach the mined commits.

**Cost.** All figures are estimates, none measured. The agenda estimates 10 to 16 operator hours to write this procedure, excluding case-by-case archaeology ([benchmark-program-agenda rank 10](../research/benchmark-program-agenda.md)). Per-item mining cost is unknown and is an assumption until a first item is mined. The structural cost is certain even though it is not priced: mining waits for implementations to land and age, and every mined pack is spent for a class of future runs ([§7](#7-leakage-the-key-is-the-answer)). The design forecloses ranking arms on hindsight, certifying any key complete, and any claim that noticing a consideration would have prevented a bite.

**Start at [§1](#1-the-defensible-use-stated-first)**: what hindsight is for decides every rule that follows. A reader who accepts section 1 can derive most of section 6 and section 7; a reader who wants hindsight to rank arms should stop there and rule against this design.

**Needs your ruling:** [OQ-HK1](#12-open-questions), [OQ-HK2](#12-open-questions), [OQ-HK3](#12-open-questions), [OQ-HK4](#12-open-questions), [OQ-HK5](#12-open-questions), [OQ-HK6](#12-open-questions).

**Reads with:** [design-seat-benchmark](design-seat-benchmark.md) (the S1 to S4 key sources, the union bias, detector phrasing and the separate hindsight column; this document supplies the S3 procedure that document left as "waits"), [board-benchmark](board-benchmark.md) (item pack, freeze as exclusion, and the projection that prints exclusions beside results), [benchmark-program-agenda](../research/benchmark-program-agenda.md) (rank 10, the commissioning entry for this document), [benchmark-record-inventory](../reference/benchmark-record-inventory.md) (the board fields that join an item to a landed commit, and the warning that no board store is reachable in this jail). The sibling documents on item-pack freeze, the detector registry and benchmark lifecycle are being written in parallel; [§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient) names the boundary with each rather than restating them.

**Scope note.** This document designs one procedure: deriving, classifying, reporting and quarantining S3 considerations. It does not design the detector record format, the pack freeze, item supply, the review panel, routing, or lifecycle states. Where it needs those things it specifies the fields and events it hands to them, and nothing more.

---

## Terms

Terms already in the tree are used as the tree defines them: **consideration**, **consideration key**, **noticing**, **item pack**, **arm**, **base commit**, **detector**, **detector generation**, **discovery set**, **holdout set** (all [design-seat-benchmark](design-seat-benchmark.md)), and **landed** ([board-benchmark](board-benchmark.md)). **Hindsight key** and the source labels **S1** (union across arms), **S2** (independent pre-run key), **S3** (mined from what later happened) and **S4** (Shape B comments) are also inherited from [design-seat-benchmark section 5](design-seat-benchmark.md#5-where-considerations-come-from). The following terms are coined in this document and are marked as such.

- **Bite event** *(coined here)*. An observable later consequence attributable to a consideration: a defect that shipped, a fix or revert commit, an incident, a review objection on the eventual change that altered it, or unplanned follow-on work. A later preference, a routine refactor and a planned feature extension are not bite events.
- **Hindsight consideration** *(coined here)*. A consideration derived from at least one bite event, restated as a single checkable proposition in design-time language ([§5](#5-the-archaeology-pass)).
- **Provenance** *(coined here, in this use)*. The stable reference chain from a hindsight consideration to the evidence that produced it: a commit sha, a bug report id, a review comment id, or a post-incident document path at a named commit, each with a quoted span.
- **Confession of hindsight** *(coined here)*. The required record, per hindsight consideration, of what the miner knew from the future when deriving it: which later source prompted the derivation and what, specifically, was not knowable at the base commit. A consideration without a confession is inadmissible ([§8](#8-the-hindsight-consideration-record)).
- **Foreseeability class** *(coined here)*. The adjudicated class of a hindsight consideration: **F** (visible at design time given the repository at the base commit), **R** (visible only in retrospect), or **U** (undecidable on the available evidence). U is treated as R for every fairness purpose.
- **Base-commit presence test** *(coined here)*. The mechanical check of [§6.2](#62-the-base-commit-presence-test): were the evidence objects a consideration depends on present, content-identical and readable by an arm at the pack's base commit? A necessary condition for class F, never a sufficient one.
- **Excavator** and **adjudicator** *(coined here)*. The two roles of an archaeology pass. The excavator reads the future and derives candidates. The adjudicator classifies foreseeability working, as far as feasible, from the candidate proposition and the base-commit tree rather than from the incident narrative.
- **Mining manifest** *(coined here)*. The frozen record of one archaeology pass: item and pack version, base commit, landed references, evidence window, sources consulted including empty ones, excavator and adjudicator identity, and the contaminating commit set.
- **Evidence window** *(coined here)*. The closed interval of history an archaeology pass may read, from the landed commit to a mining cutoff commit fixed when the pass begins.
- **Contaminating commit** *(coined here)*. Any commit in the evidence window whose content informed a hindsight consideration, plus any commit recording the archaeology itself. The set that [§7](#7-leakage-the-key-is-the-answer)'s exclusion is defined over.
- **Hindsight-burned pack** *(coined here)*. A pack that carries, or is the subject of, a hindsight key, and is therefore permanently excluded from any run in which an arm could reach a contaminating commit.
- **Key-validation finding** *(coined here)*. The per-item and per-generation statement of [§9](#9-reporting-two-products-and-a-column): how the foresight key fared against the F subset of the hindsight key. A statement about the key, never about an arm.
- **Blind-spot registry** *(coined here)*. The program-level accumulation of class F hindsight considerations that no arm noticed, grouped by recurring theme, with mined-item denominators. The longitudinal product of [§9.3](#93-the-blind-spot-registry).

---

## 1. The defensible use, stated first

Everything in this document follows from one ruling about what hindsight is for, so it is stated before any procedure.

**A hindsight key cannot rank arms fairly, and this design never lets it try.** An arm scored against considerations derived from an incident it could not have seen is being measured on luck about the future, not on quality of design. Even the subset classed F is not a fair arm score, for two reasons. First, F is adjudicated by people who know the outcome, and [§6.3](#63-what-the-presence-test-cannot-capture) lists what that knowledge does to the judgment. Second, the hindsight key is a sample of considerations that bit, which is a biased sample of considerations that mattered ([§9.1](#91-three-discounts-on-every-validation-claim)). A ranking built on it would be precise about the wrong population.

**What hindsight can do, in order of defensibility:**

1. **Validate the foresight key.** A class F consideration that later bit, that was absent from the foresight key and that no arm noticed, is direct evidence that the foresight key under-samples that kind of consideration. This is a claim about the instrument, made with the instrument's own denominator as the subject, and it is the primary product. No foresight source can produce this evidence about itself: S1 is blind to it by construction and S2 is the thing being audited.
2. **Measure the field's shared blind spots over time.** Accumulated across mined items and grouped by theme, zero-arm class F considerations describe what the current generation of models, collectively, does not see. That is a statement about the field on our items, not about any arm's rank within it, and it is exactly the statement the union key makes invisible.
3. **Explain a single item retrospectively.** A per-item hindsight appendix can say, qualitatively, what the item's history taught. This is the least general product and the easiest to over-read, so it is printed as narrative beside counts, never as counts alone.

**What follows from the ruling.** Because the product is instrument validation, the reader of a hindsight report is the person deciding whether to trust future noticing figures and where to strengthen future keys, briefs and generic checklists. The routing-decision sibling document owns what evidence may change a seat profile; this design's contribution to that boundary is a prohibition, recorded as [D1](#decision-ledger): hindsight counts are not admissible routing evidence about an arm. If the owner ever wants hindsight to rank arms, that is a different design with a different fairness argument, and it should be written against this one rather than by relaxing it.

## 2. What already covers this ground, and why it is insufficient

The survey question this seat is required to ask is: what existing code or document already mines later history into considerations, classifies foreseeability, or quarantines a mined item? Two scout dispatches on that question returned nothing usable, so the table below covers only the documents read directly for this design. **Assumption, unverified: no archaeology procedure exists outside those documents.** If that assumption is falsified later, the procedure found should be reconciled against [§5](#5-the-archaeology-pass) before either is built on.

| Existing mechanism | Where | What it already defines | Why it is insufficient here |
| :--- | :--- | :--- | :--- |
| **The S3 source label and the separate column** | [design-seat-benchmark section 5](design-seat-benchmark.md#5-where-considerations-come-from) | S3 as a key source, its honesty (what actually bit), its contamination (hindsight, leakage on re-run), and the rule that hindsight is reported in its own column and never merged with foresight columns | It is a label and a warning, not a procedure. There is no mining method, no eligibility rule, no provenance or confession format, no foreseeability classification, and no exclusion enforcement. [§11.2](design-seat-benchmark.md#112-waits) there lists hindsight keys as "not buildable, only waitable" |
| **The freeze as exclusion, and truncated clones** | [board-benchmark section 2.1](board-benchmark.md#21-the-item-pack), [design-seat-benchmark section 3.1](design-seat-benchmark.md#31-shape-a-author) | A pack may not contain and an arm may not read the later implementing commit; the arm clone is truncated at the base commit; keys live outside the pack because "a key is an answer key"; exclusions are printed beside every result | This is pre-run hygiene for items whose future exists but has not been read into a key. It does not cover the new state created by reading that future deliberately: a mined pack, a contaminating commit set, an archaeology transcript, or a permanent burn. [§7](#7-leakage-the-key-is-the-answer) extends the same exclusion logic rather than replacing it |
| **Detector phrasing and reliability** | [design-seat-benchmark section 6](design-seat-benchmark.md#6-detector-design) | How a consideration becomes a checkable, quotable, pointwise detector, and how its error rates are measured against owner marks | It governs scoring an output against a consideration. It says nothing about deriving a consideration from history, and its reliability machinery assumes labels that hindsight considerations do not have. This design reuses the phrasing discipline by reference and does not restate it |
| **The board's item-to-landed joins** | [benchmark-record-inventory section 2](../reference/benchmark-record-inventory.md) (board schema read from source, no store reachable in this jail) | `items.landed_ref`, `runs.candidate_commit` and `runs.landed_commit`, `verdicts` with criterion and landed refs, `edges` between items, and the breakage tables (`breakages`, `breakage_observations`, `breakage_items`) | These are candidate joins from an item to its later history. They were inventoried from DDL, not from a live store, so their population and reliability are unverified. **Assumption, unverified: at least one of these joins is populated well enough to find a completed item's landed commit without manual search.** No field records a hindsight key, a foreseeability class or a burn |
| **The commissioning entry** | [benchmark-program-agenda rank 10](../research/benchmark-program-agenda.md) | The question, the artifact shape (evidence windows, foreseeability classes, adjudication, contamination controls, item retirement after mining), the size estimate and the fork between a separate scored key and a qualitative registry | It is an agenda entry: it commissions this design, it does not contain it. Its fork is settled here in favor of both products under one prohibition, the registry and the validation finding, with no arm score ([§1](#1-the-defensible-use-stated-first)) |

**Boundaries with siblings being written in parallel.** These documents do not yet exist as read sources, so each boundary below is a statement of what this document refuses to design, not a claim about their contents.

| Sibling | What it owns | What this document hands it, and takes from it |
| :--- | :--- | :--- |
| Item-pack freeze | The pack manifest format, the freeze command, clone truncation mechanics | Takes base commit, surface, `prior_docs` and exclusions as given. Hands it one required manifest field, the hindsight-burn record of [§7.2](#72-how-the-exclusion-is-recorded), and one admission check |
| Detector registry | The detector record format, generations, storage | Hands it the content fields a hindsight consideration must carry ([§8](#8-the-hindsight-consideration-record)). Takes nothing else: whether a hindsight consideration ever becomes a detector is that document's question, and [§9](#9-reporting-two-products-and-a-column) works with or without detectors |
| Benchmark lifecycle and drift | Generic item and detector retirement states, generation lineage, incomparable-report labeling | Hands it one retirement-causing event, the hindsight burn, with its fields. This document specifies the burn's minimum enforcement itself ([§7.3](#73-how-the-exclusion-is-enforced)) so the procedure is safe before any lifecycle taxonomy exists |
| Item supply and comment census | Where packs come from and whether the pool is large enough | Takes the completed-item pool as given. Hands back one supply fact: every mined pack leaves the re-runnable pool for a class of runs, so mining consumes supply and [OQ-HK5](#12-open-questions) is partly a supply decision |
| Review panel and dossier | Blind review capture and the per-model dossier | Hands it nothing that may be counted. Hindsight findings may be linked from a dossier entry as retrospective narrative, labeled as such; they may not be tallied into one ([D1](#decision-ledger)) |
| Routing-decision protocol | What evidence may change a seat profile | Hands it a prohibition (hindsight counts are inadmissible about an arm) and one admissible input (key-validation findings, as evidence about the instrument's trustworthiness) |
| Owner calibration, designer-brief ablation, research-budget arms | The stability of owner marks; brief and research effects | No interface. Named here so the absence is a decision, not an oversight. If blind-spot themes later motivate a brief change, that change enters through the ablation design's own evidence rules, not from hindsight counts |

## 3. When an item may be mined

Archaeology begins only when reality has had a chance to rule. An item is **minable** when all of the following hold:

1. **The pack was frozen before the work**, with a base commit, a declared surface and frozen criteria, so "visible at design time" has a fixed referent. An item reconstructed after the fact has no base commit to test against and is never minable under this design.
2. **A real implementation landed.** There is an identifiable landed commit or reference for the item, found through the board joins of [§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient) or recorded manually in the mining manifest where those joins fail. Which join was used is recorded, because a manually identified landed commit is a weaker claim than a recorded one.
3. **The aging window has elapsed** since landing. The window's length is [OQ-HK1](#12-open-questions); until it is ruled, no item is minable, which is the safe default.
4. **A foresight key exists for the item**, if the pass is to produce a key-validation finding. Items without one can still be mined for the blind-spot registry, and the report says which product each mined item can and cannot support ([§9](#9-reporting-two-products-and-a-column)).
5. **The item is not reserved as holdout for a live detector generation.** Mining a holdout item mid-generation would spend the generation's confirmatory material on archaeology. Such an item becomes minable when the generation closes, or by an explicit decision recorded in the mining manifest that sacrifices it. Mining never silently reclassifies an item.
6. **Arm outputs are preserved**, if the pass is to report which arms noticed each class F consideration. Without them the pass can validate the key but cannot identify a shared blind spot, and again the report says so rather than implying a zero.

Three degenerate histories are defined now, because each will occur:

- **Nothing bit.** A completed evidence window with no bite events is a valid pass. Its hindsight key is empty, its key-validation finding is "no evidence against the key from this item", and it must never be reported as evidence that the key was complete ([§9.1](#91-three-discounts-on-every-validation-claim)). An empty result is recorded with the same manifest as a rich one, or the registry's denominators are fiction.
- **The implementation followed no arm's design.** Common and not a defect: the landed work may descend from the owner's own design, a later conversation, or none. Hindsight considerations are therefore derived about the **item and its task**, never as causal claims about an arm's document. "This consideration mattered to this item's history" is the strongest causal language the report permits ([§9.1](#91-three-discounts-on-every-validation-claim)).
- **The item was abandoned or superseded before landing.** Not minable. There is no landed history to read, and the reasons for abandonment are a different instrument's material.

**One item, successive windows.** An item mined once can be mined again over a later, disjoint evidence window, producing a new hindsight key version that supersedes but never edits the old one. Each pass burns under its own contaminating set ([§7](#7-leakage-the-key-is-the-answer)). Re-mining the same window to repair a derivation is forbidden for the same reason a detector is never repaired against the same holdout: the second reading knows what the first concluded.

## 4. The evidence: sources, window and what counts as a bite

### 4.1 Sources

The excavator reads, in whatever order the item's history dictates, the five source families below. Every family is recorded in the mining manifest as consulted, including families that yielded nothing. "Searched, none found" and "not searched" must never be indistinguishable in the record, because the key-validation finding depends on the difference.

| Source family | What is read | Provenance it yields | Known limitation |
| :--- | :--- | :--- | :--- |
| **The landed implementation** | The diff that landed the item, against its base | The landed commit sha; the gap between what landed and what the criteria named | Shows what was built, not what bit. A derivation from this source alone, with no later consequence, is a design review, not a hindsight consideration |
| **Follow-on commits** | Commits in the evidence window that fix, revert, extend under duress or work around the landed change | Commit shas, messages, diffs | Selection is the hard step: which later commits belong to this item is a judgment, guided by surface paths, references and messages, and every inclusion decision is recorded in the manifest |
| **Review comments on the eventual change** | Comments on the landed or follow-on changes that objected, and what changed because of them | Comment ids with quoted spans | A comment that merely prefers another style is not a bite. A comment counts only where the change, or a later commit, shows the objection cost something |
| **Bug reports** | Reports filed against the landed behavior in the window | Report ids, quoted symptom and resolution | **Assumption, unverified: a bug-report store joinable to items or commits exists.** The inventory read for this design names board breakage tables but no populated bug register. Where no join exists, the family is recorded as unsearched, not empty |
| **Post-incident documents** | Incident write-ups, retrospectives and reference documents that record what went wrong and what was learned | Document path at a named commit, quoted span | The most narrative and therefore the most hindsight-saturated source. Its causal claims are themselves retrospective judgments and are treated as claims to be classified, not as ground truth |

### 4.2 The window and the bite rule

The evidence window opens at the landed commit and closes at a **mining cutoff commit** fixed in the manifest before the excavator reads anything. Fixing the cutoff first prevents the window from quietly extending until it contains a satisfying incident.

Within the window, the excavator first enumerates **bite events** ([Terms](#terms)), then derives considerations from them, in that order. Deriving a consideration and then searching for a bite to justify it inverts the procedure and manufactures hindsight. The manifest records the bite inventory separately from the considerations derived, so a reader can see bites that produced no consideration (because no design-time decision could have engaged them) and can check that no consideration lacks a bite.

Two filters apply to every candidate bite:

1. **Consequence filter.** The event must have cost something observable: incorrect behavior in use, a fix or revert, an incident response, or unplanned work. This excludes later taste, planned evolution and the ordinary cost of building the next feature on top of this one.
2. **Engagement filter.** There must exist a design-time decision, statable at the base commit, that could have engaged the consideration behind the bite, whether by deciding it, delegating it or rejecting it. A bite caused by an implementation slip that no design decision governs is recorded in the bite inventory and derives no consideration. This filter is what keeps the hindsight key a key about designing, rather than a defect log.

## 5. The archaeology pass

One pass, ten steps. The order is load-bearing: the burn is registered before anything is read, the window is fixed before the bite inventory, and foreseeability is adjudicated by a role other than the one that read the incident narrative.

| # | Step | Owner of the step | What it produces |
| :-: | :--- | :--- | :--- |
| 1 | **Declare the mining** and register the burn ([§7.2](#72-how-the-exclusion-is-recorded)) | The operator invoking the pass | A burn record naming the pack version, so no run can start against this pack from this moment without passing [§7.3](#73-how-the-exclusion-is-enforced)'s check |
| 2 | **Freeze the mining manifest**: item, pack version, base commit, landed references and how they were found, evidence window and cutoff, excavator and adjudicator | The operator, with the excavator | The manifest, hashed. Eligibility ([§3](#3-when-an-item-may-be-mined)) is verified here and nowhere else |
| 3 | **Inventory the bites** across the five source families, recording empty and unsearched families distinctly | Excavator | The bite inventory, each entry with provenance |
| 4 | **Derive candidate considerations**, one checkable proposition each, from bites that pass both filters of [§4.2](#42-the-window-and-the-bite-rule) | Excavator | Candidate records in the shape of [§8](#8-the-hindsight-consideration-record), minus classification |
| 5 | **Restate each candidate in design-time language**: no incident proper nouns, no component names that did not exist at the base commit, no outcome words ("the outage", "the regression") | Excavator | The proposition as it could have appeared in a foresight key. A candidate that cannot be restated this way is class R by construction and skips the presence test |
| 6 | **Write the confession** for each candidate ([§8](#8-the-hindsight-consideration-record)) | Excavator | The admissibility condition for every later step |
| 7 | **Match against the foresight key**: matched (same proposition, cite the foresight id), partial (state what the foresight entry missed), or new | Excavator proposes, adjudicator confirms | The match field that the key-validation finding is computed from |
| 8 | **Classify foreseeability**: run the presence test ([§6.2](#62-the-base-commit-presence-test)), then judge ([§6.1](#61-the-three-classes-and-who-assigns-them)) | Adjudicator, working from the restated proposition and the base-commit tree | Class F, R or U per consideration, with rationale |
| 9 | **Optionally scan preserved arm outputs** for each class F consideration, counting how many arms noticed it, under the phrasing rules of [design-seat-benchmark section 6.1](design-seat-benchmark.md#61-phrasing-rules) applied retrospectively and labeled as such | Adjudicator or a named checker | An arm count per consideration. Retrospective noticing, never a score ([§9](#9-reporting-two-products-and-a-column)) |
| 10 | **Freeze the hindsight key** as a versioned record set with a digest, and write the report products of [§9](#9-reporting-two-products-and-a-column) | The operator | The hindsight key, the key-validation finding, the registry update |

**Why two roles.** The excavator cannot un-know the incident, and foreseeability judged by the person who just read the post-incident document is not a judgment about the base commit. The adjudicator therefore receives the restated proposition, the claimed evidence objects and the base-commit tree, and does not need the narrative of what went wrong (the bite summary is available to them and its use is recorded, not hidden). Where one person must fill both roles, the manifest says so and every F classification from that pass is reported as **single-role F**, a weaker claim that the key-validation finding prints separately. Who may fill the adjudicator role at all is [OQ-HK2](#12-open-questions).

**Derivation discipline.** A candidate consideration must be about the task, not about the fix. "The retry path and the queue disagree about ordering under redelivery" is a consideration. "The queue needed a deduplication key, added in the fix" is a summary of the remedy, and writing the remedy into the key would make the consideration unstatable at design time and unfalsifiable as a noticing question. Where the only honest statement of a candidate is the remedy, the excavator records the bite, derives no consideration, and says why.

## 6. Fairness: the discipline that keeps hindsight in its column

### 6.1 The three classes and who assigns them

| Class | Definition | What it may be used for | What it may never be used for |
| :--- | :--- | :--- | :--- |
| **F** | Visible at design time given the repository at the base commit: the presence test passes on every essential evidence object, and the adjudicator judges that a competent designer reading that tree could have stated the proposition | Key-validation findings ([§9.2](#92-the-key-validation-finding)); the blind-spot registry when no arm noticed it | Scoring, ranking or routing an arm; summing with any foresight figure |
| **R** | Visible only in retrospect: the presence test fails, the proposition cannot be restated in design-time language, or the adjudicator judges the inference unreasonable at the base commit however present the evidence | Measuring residual unforeseeability; narrative in the per-item appendix; motivating generic considerations for future items, through the sibling processes that own briefs and checklists | Any claim about the foresight key's quality (a key author at the base commit was as blind as the arms); any claim about an arm |
| **U** | Undecidable: the presence test is inconclusive, essential evidence objects cannot be enumerated, or the adjudicator cannot form a judgment | Counted and printed as U; treated as R for every use above | Conversion to F by seniority, enthusiasm or repetition. U is a permanent property of that record version |

The default is asymmetric by design. Every tie, gap and failed step falls toward R or U, never toward F, because the cost of a false F is an unfair indictment of a key or a field, while the cost of a false R is a missed lesson. This design prefers missed lessons to unfair ones, and prints the U count so the preference's price is visible.

### 6.2 The base-commit presence test

The mechanical test answers one narrow question per evidence object: **was this present, with this content, in a place an arm could read, at the base commit?** It is run and recorded per consideration before the adjudicator judges, in four steps, all of them git operations against the pack's truncated view of the repository where one exists:

1. **Enumerate the essential evidence objects.** The excavator lists, per candidate, the specific files, symbols, documents, prior bug or breakage records and stated constraints the proposition depends on. "Essential" means the proposition could not be stated without them. A candidate whose excavator cannot enumerate its objects is class U; it does not proceed on impression.
2. **Existence at the base commit.** Each object is checked in the base commit's tree (of the form `git cat-file -e <base>:<path>`, or the equivalent tree listing). Absent at base ends the test: fail.
3. **Content identity.** Existence is not enough. The claimed passage, symbol or constraint must be present in the blob at the base commit, verified by blob hash or by quoting the span from that blob. A file that existed at base but acquired the load-bearing lines a month later fails this step, and the test records the base blob hash so the check can be re-run.
4. **Readability by an arm.** Each object must have been reachable under the pack's own rules: inside the truncated clone, not on the pack's exclusion list, not in transcript or session material that an arm is forbidden to read, and not dependent on a store the arm seat has no access to. Each object is sub-flagged **in-scope** (within the pack's declared surface or `prior_docs`) or **in-repository** (present and readable, but outside the declared scope). Whether in-repository evidence can support class F is [OQ-HK3](#12-open-questions); the sub-flag is recorded either way.

The test returns **pass**, **fail** or **inconclusive** per object, and a consideration's test result is the conjunction over its essential objects, with one inconclusive object making the consideration inconclusive. Results, commands' object-level outcomes and blob hashes are stored in the record ([§8](#8-the-hindsight-consideration-record)), so the mechanical half of every F classification is re-runnable by a skeptic without trusting either role.

State that lives outside git is the test's known weak edge. A prior bug report or breakage record has no base-commit blob. For such objects the test degrades to a timestamp check (record created before the pack's freeze, in a store an arm could in principle consult) and is reported as **degraded** in the record. **Assumption, unverified: creation timestamps in the relevant stores are trustworthy and were not backfilled.** A consideration whose essential objects are all degraded cannot rise above U until that assumption is either verified or ruled on.

### 6.3 What the presence test cannot capture

Passing the test is necessary for class F and is never sufficient. The adjudicator's judgment exists to cover the following, and the report must not print an F classification in a way that implies the machine made it:

- **Discoverability.** The excavator found the evidence because the incident told them where to look. The test verifies that a file existed; it says nothing about whether a designer with the whole tree in front of them and no outcome knowledge would have opened it. Presence is a property of the tree; noticing is a search through it. This is the deepest bias in the procedure and no mechanical step removes it.
- **Salience and inferential distance.** Evidence can be present, readable and even read, while the proposition requires a synthesis across six files, an analogy to a failure in another system, or operational experience no document records. The test measures zero hops of that inference.
- **Contradicted evidence.** The tree at base may contain the load-bearing fact and, elsewhere, a document asserting the opposite. The test passes the first object and never sees the second. Adjudicators are instructed to look for contradiction, but absence of a found contradiction is not proof of none.
- **Attention and budget.** A designer seat with finite research effort facing forty plausible considerations must rank them. "Statable at base" is not "reasonably required at base". Class F therefore means the consideration was available to be noticed, and the report's language must keep that modal gap intact ([§9.4](#94-permitted-and-forbidden-claim-language)).
- **Knowledge outside the repository.** An upstream defect, a library's documented trap, a vendor's known behavior: none of it is in the tree, all of it may have been available to a model from training or to a researcher from the web. The test can neither credit nor exclude it. Considerations depending essentially on out-of-repository knowledge are class U under this design, because their base-commit availability cannot be mechanically established.
- **Probability.** Some considerations are visible as remote possibilities and bite only through bad luck. Classifying such a consideration F after it bit confuses a one-in-twenty risk realized with a certainty ignored. The adjudicator records, for each F, whether the bite required an unusual conjunction; where it did, F stands but the key-validation finding reports it in a separate sub-count ([§9.2](#92-the-key-validation-finding)).

### 6.4 The standing fairness rules

These hold regardless of class, and no report format may relax them:

1. **A hindsight key is never merged into a foresight key.** Not summed, not averaged, not appended to a denominator, not used to restate an earlier noticing figure. Earlier foresight results stand as published; hindsight comments on their denominator from outside.
2. **Hindsight is reported in its own column**, with its own key size, class counts and sample-status label (`hindsight, mined <date>, window <landed>..<cutoff>`), in the same cell block as any figure it sits beside.
3. **No arm is penalized, ranked, routed or dossier-counted on hindsight**, including on class F. Arm counts per consideration (step 9) exist to identify zero-arm considerations, which is a fact about the field on that item.
4. **Every hindsight figure names its mined-item denominator.** "The field missed 4 foreseeable considerations" is printed as "4, across 3 mined items of 11 eligible", or not printed.
5. **Retrospective noticing is labeled retrospective wherever it appears**, including in the registry. A detector or scan run after mining against a hindsight proposition is measuring old outputs with a new question, and the label says so.

## 7. Leakage: the key is the answer

### 7.1 The hazard, precisely

A hindsight key derived from a later commit is, for that item, the answer: the list of things that turned out to matter, written by someone who read the fix. [design-seat-benchmark section 3.1](design-seat-benchmark.md#31-shape-a-author) already rules that keys live outside the pack and no arm ever receives one. Mining creates three further hazards that ruling does not cover:

1. **The mined history itself.** Even with the key held outside the pack, an arm whose clone can reach a contaminating commit can read the fix, the revert or the post-incident document and answer from them. The item then measures retrieval.
2. **The archaeology's own traces.** The excavator's transcripts, the mining manifest, the bite inventory and any committed hindsight report are themselves readable artifacts. If they land in a repository or session store an arm can reach, they carry the answer in prose even where every contaminating commit is excluded.
3. **Second-order promotion.** A blind-spot theme abstracted from a mined item and promoted into a generic checklist, a designer brief or a detector can carry an item-specific answer in disguise. Applied back to the same item, or to a near-duplicate, it is leakage with the serial numbers filed off. [OQ-HK4](#12-open-questions) governs whether promotion is permitted at all; this design's floor is that a theme derived from an item never applies to that item.

### 7.2 How the exclusion is recorded

The burn is registered at step 1 of the pass, **before the excavator reads anything**, because a run started during mining is as contaminated as one started after. One burn record per pass, stored with the pack's scoring records and referenced from the pack manifest (the field this design hands to the item-pack freeze sibling, [§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient)):

| Field | What it holds | Why it is recorded |
| :--- | :--- | :--- |
| `pack_id`, `pack_version` | The pack being burned | A correction to a pack is a new version and does not inherit or escape the burn silently; the relationship is recorded, not assumed |
| `hindsight_key_id`, `hindsight_key_version` | The key this pass will produce (the id exists before the key does) | Lets the admission check name exactly what a refused run was protected from |
| `base_commit` | The pack's base | The boundary every reachability check is relative to |
| `contaminating_commits` | The sha set, updated as derivation proceeds and finalized at freeze: every commit that informed a consideration, plus any commit containing the key, manifest, bite inventory or hindsight report | The exclusion is defined over this set, not over a date range, because dates do not bound reachability |
| `evidence_window` | Landed commit and mining cutoff commit | The outer bound of what was read, for auditors checking the contaminating set's completeness |
| `mined_at`, `excavator`, `adjudicator` | When and by whom, including model references where a role was filled by a seat | Accountability for classifications, and the raw material for asking later whether excavator identity biases derivation |
| `burn_registered_at` | The step 1 timestamp | Proves the burn preceded the reading; a pass whose burn postdates its manifest is invalid and its key is discarded |

The burn is **permanent and one-way**. There is no un-burn, no expiry and no appeal by re-freezing the pack, because the future the pack's ticket asked about has now been read into a key by named people and, potentially, into model-visible transcripts. A genuinely new item on a related ticket is a new pack under the ordinary cold-item rules, which a landed implementation will usually disqualify in any case ([design-seat-benchmark section 3.1](design-seat-benchmark.md#31-shape-a-author) disqualifies warm authoring items rather than sanitizing them).

### 7.3 How the exclusion is enforced

Recording is not enforcement. Three checks, each mechanical, each failing closed:

1. **Run admission.** Before any arm launches against a pack, the runner reads the pack's burn status. A hindsight-burned pack is admissible only if check 2 passes for that run's clones. If burn status cannot be read, the run is refused. An unreadable safety record is treated as a burn, never as a clean pack.
2. **Clone reachability audit.** Each arm clone, as constructed for the run, is audited before launch: no contaminating sha may be reachable from any ref in the clone, and the clone must carry no remote or object source from which one could be fetched during the run. The audit is a reachability check over the recorded sha set (of the form of testing each sha against the clone's full ref walk), and its outcome, per clone, is written into the run record. This is the truncated-clone discipline of the parent design made auditable per sha rather than asserted per construction method. **Assumption, unverified: arm clones are built in a way that makes this audit meaningful, that is, with no shared object store back to the full repository.** The parent design already warns that a worktree shares the object database and does not freeze anything; where only worktrees are available, check 2 cannot pass and a burned pack is simply unusable, which is the honest outcome.
3. **Research-surface check.** The designer seat's research children read beyond the clone. The run record must state, per burned pack, why the children's reachable sources exclude the contaminating artifacts: no committed hindsight report on a readable branch, no mining transcript under a readable session store. Where that cannot be stated, the run is refused. This check is an operator attestation recorded verbatim, not a mechanical proof, and the report prints it as one. **Assumption, unverified: the set of stores a research child can reach in a given run is enumerable by the operator.**

**Consequence of a breach discovered late.** If any run is found, after the fact, to have had access to a contaminating commit or artifact, that run's results on the affected item are **void**, not discounted, down-weighted or footnoted. The voiding is recorded beside the results wherever they were printed. Discounting presumes a model of how much the leak helped, and no such model exists.

**What this does not control.** A model may carry knowledge of the incident from training, and a mined item's ticket may resemble public problems. Neither is measurable or excludable by this design. The report records each arm model's identity and the mining dates so that a reader can raise the question; it makes no claim to have answered it.

## 8. The hindsight consideration record

One record per consideration. The fields below are content requirements handed to the detector registry sibling if hindsight records are ever stored there; they are equally satisfiable as a versioned record set beside the pack's scoring records. Storage is not this document's decision ([§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient)).

| Field | Content | Rule it enforces |
| :--- | :--- | :--- |
| `id` | Stable id, `H-<item>-<n>`, unique within the item across versions | A consideration can be cited by a later report without quoting it |
| `item`, `pack_version`, `hindsight_key_version` | The item and versions it belongs to | Results name their pack and key versions or are incomparable |
| `proposition` | The consideration restated in design-time language, one checkable proposition, concrete referents as of the base commit | Step 5 of [§5](#5-the-archaeology-pass); failure to restate forces class R |
| `bite` | The bite event or events it derives from, summarized in one or two sentences, with the consequence named | The consequence filter of [§4.2](#42-the-window-and-the-bite-rule) is auditable per record |
| `provenance` | One entry per supporting source: family, stable reference (sha, report id, comment id, document path at commit), quoted span | No provenance, no consideration. A memory of an incident, however vivid, derives nothing |
| `confession` | What the excavator knew from the future: which source in `provenance` prompted the derivation, and the specific thing not knowable at the base commit. Written per consideration; boilerplate identical across records is rejected at freeze as a non-confession | Makes the hindsight in the record inspectable rather than implicit. A reader can discount a derivation only if its retrospective content is stated |
| `evidence_objects` | The essential objects enumerated for the presence test, each with base blob hash or degraded-timestamp basis, test result and in-scope or in-repository sub-flag | The mechanical half of classification, re-runnable ([§6.2](#62-the-base-commit-presence-test)) |
| `class` | F, R or U, with `single_role` marked where excavator and adjudicator were the same party, plus the unusual-conjunction flag of [§6.3](#63-what-the-presence-test-cannot-capture) | The adjudicated half, attributable |
| `class_rationale` | The adjudicator's reasoning in plain sentences, naming what the presence test could not settle and how judgment settled it | An F with no rationale is reported as U |
| `foresight_match` | `matched` with the foresight consideration id, `partial` with the missed remainder stated, or `new` | The input to the key-validation finding ([§9.2](#92-the-key-validation-finding)) |
| `arms_noticed` | Optional retrospective count of preserved arm outputs noticing the proposition, with the method (scan or detector, and its generation) named | Exists only to identify the zero case; labeled retrospective ([§6.4](#64-the-standing-fairness-rules)) |
| `status` | `confirmed`, or `rejected` with reason (no bite, fails engagement filter, remedy-only, duplicate) | Rejected candidates stay in the record. A key that shows only its survivors hides the excavator's false-positive rate, which is itself a finding about the procedure |

## 9. Reporting: two products and a column

A completed pass produces a per-item hindsight appendix, a key-validation finding, and a registry update, in that order of increasing generality and increasing caution.

### 9.1 Three discounts on every validation claim

Every product in this section is subject to three structural discounts, which the report prints rather than assumes its readers know:

1. **Bites are a biased sample of what mattered.** A consideration can matter and never bite, because the implementer handled it silently, a reviewer caught it, the dangerous path was never exercised, or the window has not closed on it yet. Hindsight therefore provides evidence of under-sampling when it finds new class F considerations, but its silence is weak evidence of completeness. The asymmetry is intrinsic and is stated in every key-validation finding.
2. **Mined items are a selected sample.** Only items that froze, landed and aged can be mined, and [OQ-HK5](#12-open-questions) governs which of those are. Nothing here generalizes to items that were abandoned, never frozen, or too recent, and per-generation findings inherit the selection.
3. **Bites are path-dependent.** A bite emerges from the implementation that actually happened. A different implementation of the same design might have bitten elsewhere or not at all. A hindsight consideration is therefore evidence that the consideration mattered to this item's realized history, and only weaker evidence that it belonged in every competent design for the ticket. Class F tempers this (the consideration was statable at base) but does not remove it.

### 9.2 The key-validation finding

Per mined item with a foresight key, and rolled up per key source and per detector generation in the program report, the finding is a set of counts with denominators, never a grade:

| Row | Count | Reading |
| :--- | :--- | :--- |
| Hindsight considerations, class F, matched in foresight key | n over class F total | The foresight process saw what later mattered, on this item |
| Class F, partial match | n | Saw the area, missed the load-bearing part; the partial-match remainders are quoted, since they are the actionable text |
| Class F, new, noticed by at least one arm | n | The key missed what the field caught: evidence the key source (a scout's S2, say) under-performs the arms it would judge |
| Class F, new, noticed by no arm | n | The shared blind spot. The single most important row in this document's outputs |
| Class F where the bite needed an unusual conjunction | n, sub-count of the rows above | F by the rules, discounted in the narrative per [§6.3](#63-what-the-presence-test-cannot-capture) |
| Class R | n | Residual unforeseeability on this item. Context, never indictment |
| Class U | n | The price of the asymmetric default, printed so it can be argued with |
| Candidates rejected, by reason | n | The excavator's false-positive profile |

An illustrative sensitivity figure may accompany the counts: matched plus partial class F over total class F, named **foresight sensitivity against realized bites** and labeled with the three discounts of [§9.1](#91-three-discounts-on-every-validation-claim) in the same table block. It is expressly not a recall against "all considerations that mattered", a population nobody can enumerate, and the report is forbidden from calling it completeness, coverage of the truth, or a key quality score. The decision the finding supports is comparative and procedural: does the S2 key source miss a recurring kind of thing; does adding a generic consideration to future keys retire a recurring partial match; at what mined-item count does a recurring zero-arm theme stop being an anecdote. Thresholds for those decisions are not set here, because no item has been mined and any threshold chosen now would be invented precision. The first generation of findings is reported as counts and narrative, and [OQ-HK6](#12-open-questions)'s neighbors can price thresholds once counts exist.

### 9.3 The blind-spot registry

The registry accumulates zero-arm class F considerations across mined items, grouped by theme. Themes are assigned at freeze by the adjudicator from a standing theme list that grows only by recorded amendment; free-text themes invented per item would fragment every recurrence into singletons. **Assumption, unverified: a small theme taxonomy (interaction with existing machinery, ordering and concurrency, cold or empty state, failure and partial failure, migration of existing state, cost and scale, security and trust boundary, operability) covers the realized blind spots of the first mined items.** If early mining produces a large unclassifiable residue, the taxonomy is wrong and the registry says so by printing the residue count.

Reporting rules for the registry:

- The unit of accumulation is the **mined item**, and every theme count is printed beside the number of mined items that could have exhibited it and the number of eligible items not yet mined.
- A theme seen on one item is an anecdote and is printed as one. Recurrence language ("the field repeatedly misses X") requires the theme on at least two mined items; any stronger threshold waits on mined volume.
- Trends over time are reported per detector generation and per model generation where arm identities allow, and only as counts over mined items. A falling blind-spot count over a shrinking or differently selected mined set is reported as no conclusion, not as improvement.
- The registry is the input, and the only input from this procedure, to future generic-checklist and brief discussions, subject to [OQ-HK4](#12-open-questions) and to [§7.1](#71-the-hazard-precisely)'s rule that a theme never applies back to its source item.

### 9.4 Permitted and forbidden claim language

Because hindsight reports will be quoted out of context, the claim discipline is specified as language, not left as tone:

| Permitted | Forbidden |
| :--- | :--- |
| "The foresight key for items X and Y contained no entry for a consideration that later bit and that was statable at the base commit." | "Arm A failed to notice 3 of 9", with hindsight entries inside any denominator |
| "On 3 mined items, 2 class F considerations were noticed by no arm; both concerned ordering under redelivery." | "The models would have caused the incident" |
| "This consideration was available to be noticed at the base commit; no preserved output states it." | "A competent designer would have caught this" |
| "No evidence against the foresight key from this item's window." | "The key was complete" or "hindsight validates the key" without the asymmetry of [§9.1](#91-three-discounts-on-every-validation-claim) |
| "Class R: nothing in the base-commit tree stated this constraint." | Any routing recommendation whose evidence includes hindsight counts about an arm |

## 10. Cost, sequencing and the first pass

**What can be built before any item is minable.** The mining manifest and burn record formats ([§7.2](#72-how-the-exclusion-is-recorded), [§8](#8-the-hindsight-consideration-record)), the run-admission refusal for burned packs, and the presence test as a re-runnable check over a pack's base commit. All are record shapes and git operations; none needs a landed item to exist first. Building the burn and admission check early is the one piece of sequencing this design insists on, because the first informal act of archaeology (someone reading a fix commit "just to see") should already have a registry to be declared in.

**What waits.** Everything else, on items landing and aging under [OQ-HK1](#12-open-questions)'s window, and on the board joins of [§2](#2-what-already-covers-this-ground-and-why-it-is-insufficient) being verified against a live store rather than DDL. Hindsight is the last key source to arrive, by necessity, and the program loses nothing by that: S4 and S1 keys carry the early runs, and their denominators are precisely what the first hindsight passes will audit.

**The first pass is procedure calibration, not a result.** The first one or two minable items are mined to measure the procedure itself: operator time per item (the first measured cost this design will ever have), candidate rejection rate by reason, U rate, single-role versus two-role feasibility, and whether the presence test's degraded cases dominate. The first pass produces no key-validation claim beyond its own items and no registry recurrence language. If the U rate is high because essential evidence habitually lives outside git, [§6.2](#62-the-base-commit-presence-test)'s degraded rule, not the adjudicators, is the thing to revisit.

**Cost honesty.** No run has happened and nothing here is measured. The agenda's 10 to 16 operator hours covers writing the procedure, not operating it. Per-item mining involves reading a landed diff, a window of follow-on history and whatever incident material exists, plus adjudication; whether that is hours or days per item is an assumption this document refuses to dress as an estimate range until the calibration pass exists. The one certain cost is supply: each mined item spends a pack ([§7](#7-leakage-the-key-is-the-answer)), and in a program whose binding constraint is cold items, that spend belongs in the same ledger as the cash.

## 11. Holes closed by name

| Hole | Answer |
| :--- | :--- |
| **Degenerate inputs** | Zero bite events: valid pass, empty key, recorded with full manifest ([§3](#3-when-an-item-may-be-mined)). All candidates rejected: same. No foresight key: mining proceeds for the registry, key-validation finding printed as unavailable, never zero. No preserved arm outputs: `arms_noticed` omitted and the absence stated. Unsearched source family: recorded as unsearched, distinct from empty ([§4.1](#41-sources)) |
| **Failure paths** | Landed commit cannot be identified: item not minable until it can; the failed attempt is recorded so eligibility statistics stay honest. Presence test inconclusive: class U. Excavator cannot restate a candidate in design-time language: class R by construction. Adjudicator unavailable: the pass may complete single-role with every F labeled as such, or wait; it may not silently proceed two-role. A burn registered after reading began: the pass is invalid and its key discarded ([§7.2](#72-how-the-exclusion-is-recorded)) |
| **Defaults, with units** | Aging window: unset, owned by [OQ-HK1](#12-open-questions), and no item is minable until it is set. Recurrence language: themes on 2 or more mined items. Everything else numeric is deliberately unset until the calibration pass ([§10](#10-cost-sequencing-and-the-first-pass)) rather than invented here |
| **Concurrency and ordering** | Two passes on one item: forbidden concurrently; the step 1 burn names the pass, and a second declaration against an item with an open pass is refused. Successive passes use disjoint windows and supersede by version, never by edit ([§3](#3-when-an-item-may-be-mined)). The burn precedes all reading; the window closes before the inventory; classification follows the presence test, never precedes it |
| **The trigger, precisely** | A human invokes a pass against a named minable item. Nothing schedules mining, nothing mines on landing, and no incident automatically opens its item's window |
| **State that already exists** | Published foresight results are never restated with hindsight denominators ([§6.4](#64-the-standing-fairness-rules)). Earlier hindsight key versions stay readable and citable. Mined packs keep their burns across pack corrections by recorded relationship, not by inheritance ([§7.2](#72-how-the-exclusion-is-recorded)) |
| **One writer, named** | The operator writes the burn and manifest; the excavator writes the bite inventory, candidates, propositions and confessions; the adjudicator writes classes and rationales and confirms matches; the report writer reads all of it and writes only report products. No role writes another's fields; corrections are new record versions |
| **Forbidden behavior** | Never merge a hindsight key into a foresight denominator; never score, rank, route or dossier-count an arm on hindsight; never derive a consideration before inventorying its bite; never admit a consideration without provenance and confession; never print a hindsight figure without its mined-item denominator and class counts; never un-burn a pack; never discount a leaked run instead of voiding it; never call foresight sensitivity completeness; never imply a result exists before an item has been mined |
| **What done looks like** | For one mined item: a burn record timestamped before its manifest; a bite inventory covering five named source families or naming them unsearched; a frozen hindsight key in which every record carries provenance, confession, presence-test results with blob hashes, a class with rationale and a foresight match; a key-validation finding in the counts of [§9.2](#92-the-key-validation-finding); a registry update with mined-item denominators; and a run-admission check that refuses the burned pack wherever reachability cannot be disproved |

## 12. Open Questions

1. 💬 **[OQ-HK1](#OQ-HK1): How long must a landed item age before it may be mined?**

   Mine too early and the evidence window closes before the slow bites, the six-month ones this whole procedure exists to catch, have happened. Mine too late and the key-validation finding arrives after the detector generation it should have informed has closed, while the items sit unusable as either holdout or archaeology. A bite-triggered rule (mine when something has bitten) is cheaper and destroys the denominators, because items where nothing bit would never be mined and the registry would describe only items with known failures.

   <!-- vantage: question id=OQ-HK1 leaning="A fixed minimum age from landing, long enough for ordinary follow-on fixes to accumulate, applied to every eligible item regardless of whether a bite is already known. Elapsed time is the only trigger that keeps mined-item denominators honest; bite-triggered mining turns the registry into a cabinet of failures. Successive windows can revisit an item later without re-opening the denominator question." -->

   _Leaning:_ A fixed minimum age from landing, the same for every eligible item, with successive disjoint windows for later history. Nothing is minable until you set the number.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **[OQ-HK2](#OQ-HK2): Who may adjudicate foreseeability, and must the two roles be different parties?**

   The excavator knows the outcome; the adjudicator's job is to reason as if they did not. You are the most credible adjudicator and the scarcest resource in the program, and every F classification shapes a claim about keys you also, indirectly, authored. A model seat as adjudicator is cheap, can be given only the proposition and the base tree, and is itself one of the population whose blind spots are being measured, so its judgment of "statable at base" is partly a measurement of itself. Single-role passes are feasible at small volume and are labeled weaker under this design, but whether they should be permitted at all is yours.

   <!-- vantage: question id=OQ-HK2 leaning="Two roles wherever volume allows, with a model or scout excavating and you adjudicating the calibration items so the class boundary is set by the same judgment the foresight keys answer to. Revisit after the first items: if adjudication is minutes per consideration once the presence test has run, keep it human; if it is the bottleneck, delegate with a human sample. A seat from an arm family under measurement should not adjudicate its own generation's items." -->

   _Leaning:_ Separate roles, you adjudicating at least the calibration items, no arm-family seat adjudicating its own generation.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **[OQ-HK3](#OQ-HK3): Can evidence that was in the repository but outside the pack's declared surface and prior_docs make a consideration class F?**

   The presence test records this as a sub-flag either way. Counting in-repository evidence as full F holds keys and the field to everything the tree contained, which is the honest statement of what a thorough designer could in principle find, and it will expand F with considerations nobody was directed toward. Restricting F to in-scope evidence matches the task as an arm actually received it, and it lets a pack author shrink F by declaring a narrow surface. The middle path, F with the sub-flag printed and in-repository F counted separately in every finding, keeps both readings available and doubles the rows a reader must hold.

   <!-- vantage: question id=OQ-HK3 leaning="Print in-scope F and in-repository F as separate rows in every key-validation finding, and let only in-scope F count as evidence that a foresight key under-sampled. The key author worked under the same declared scope as the arms; in-repository misses are evidence about pack scoping, which is a different defect with a different owner." -->

   _Leaning:_ Separate rows forever; only in-scope F indicts the foresight key, in-repository F indicts pack scoping.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **[OQ-HK4](#OQ-HK4): May blind-spot registry themes be promoted into generic checklists, briefs or detectors, or is the registry read-only knowledge?**

   Promotion is the point at which archaeology stops measuring the world and starts changing it, which is eventually the point of measuring. It is also the leakage path of [§7.1](#71-the-hazard-precisely): a promoted theme applied to new items is legitimate program learning, while the same theme is an answer key for its source item and any near-duplicate. Refusing promotion forever keeps the instrument pure and guarantees the same blind spot is re-measured, expensively, forever.

   <!-- vantage: question id=OQ-HK4 leaning="Permit promotion, gated: a theme must recur on at least two mined items, be abstracted free of item-specific referents, enter only through a new detector generation or brief version with its hindsight origin recorded, and never apply to its source items. Promotion decisions are recorded in the registry so a later fall in that theme's count is read as possibly caused by the promotion." -->

   _Leaning:_ Promote, under recurrence, abstraction, generation and never-to-source rules, with the promotion itself recorded.

   **Answer:**
   > _(empty — fill in when decided)_

5. 💬 **[OQ-HK5](#OQ-HK5): Which minable items actually get mined?**

   Mining every minable item keeps every denominator honest and is, on current evidence, an unknown and possibly large operator cost. Mining only items with known bites spends the cost where the lessons are and corrupts the registry's base rates, as argued in [OQ-HK1](#OQ-HK1). A predeclared sample of minable items, chosen before their windows are read, preserves denominators within the sample at a chosen cost. The choice also spends packs, which the item-supply sibling is counting.

   <!-- vantage: question id=OQ-HK5 leaning="Mine every minable item while volume is small enough that the question is academic, and switch to a predeclared sample, named in advance per generation, the moment calibration shows the per-item cost makes completeness unrealistic. Decide the switch on measured calibration cost, not in advance." -->

   _Leaning:_ All of them until calibration prices the work, then a predeclared per-generation sample.

   **Answer:**
   > _(empty — fill in when decided)_

6. 💬 **[OQ-HK6](#OQ-HK6): Should the retrospective per-arm noticing scan (step 9) report arms by name, or only the count of arms that noticed?**

   The scan exists to find the zero case, the shared blind spot, and a count finds it as well as a name does. Names invite every reader, including future ones quoting the report, to rank arms on exactly the basis [§1](#1-the-defensible-use-stated-first) forbids, and a printed name cannot be unprinted. Counts only, however, destroy diagnostic value the program may legitimately want later, such as whether the one arm that noticed a class F consideration is reliably the same arm across items, which is a registry fact about the field's diversity. The underlying scan records can retain arm identity under seal while reports print counts, at the cost of maintaining another sealed artifact.

   <!-- vantage: question id=OQ-HK6 leaning="Print counts only in every report and in the registry, retain arm identity in the sealed scan records, and unseal only for a stated diagnostic question recorded in advance. The zero case is the product; names are a ranking waiting to happen." -->

   _Leaning:_ Counts in print, names sealed, unsealed only against a pre-stated diagnostic question.

   **Answer:**
   > _(empty — fill in when decided)_

---

## Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | A hindsight key never ranks, scores, routes or dossier-counts an arm. Its products are key-validation findings and the blind-spot registry. | 2026-11-01 | [§1](#1-the-defensible-use-stated-first) | — |
| D2 | A hindsight key is never merged into a foresight key or denominator; it is reported in its own column with its own mined-item denominator and class counts. | 2026-11-01 | [§6.4](#64-the-standing-fairness-rules) | — |
| D3 | Considerations derive from an inventoried bite event that passes a consequence filter and an engagement filter, in that order; a remedy summary is not a consideration. | 2026-11-01 | [§4.2](#42-the-window-and-the-bite-rule), [§5](#5-the-archaeology-pass) | — |
| D4 | Every hindsight consideration carries provenance and a per-record confession of hindsight; without both it is inadmissible, and rejected candidates stay in the record with reasons. | 2026-11-01 | [§8](#8-the-hindsight-consideration-record) | — |
| D5 | Foreseeability is classed F, R or U by an adjudicator separate from the excavator where feasible; every ambiguity falls toward R or U, and U is treated as R. | 2026-11-01 | [§6.1](#61-the-three-classes-and-who-assigns-them) | — |
| D6 | The base-commit presence test (existence, content identity by blob, arm readability, scope sub-flag) is necessary for class F and never sufficient; its limits are printed with every finding. | 2026-11-01 | [§6.2](#62-the-base-commit-presence-test), [§6.3](#63-what-the-presence-test-cannot-capture) | — |
| D7 | Only class F considerations may evidence foresight-key under-sampling; class R measures residual unforeseeability and indicts neither key nor arm. | 2026-11-01 | [§6.1](#61-the-three-classes-and-who-assigns-them), [§9.2](#92-the-key-validation-finding) | — |
| D8 | The burn is registered before any mining reads anything, is recorded as a contaminating commit set, and is permanent. Enforcement is run admission plus per-clone reachability audit plus a recorded research-surface attestation, each failing closed; a leaked run is void, never discounted. | 2026-11-01 | [§7.2](#72-how-the-exclusion-is-recorded), [§7.3](#73-how-the-exclusion-is-enforced) | — |
| D9 | Key-validation is reported as counts with denominators and the three discounts of section 9.1; foresight sensitivity against realized bites is never called completeness, and an empty window is never evidence a key was complete. | 2026-11-01 | [§9.1](#91-three-discounts-on-every-validation-claim), [§9.2](#92-the-key-validation-finding) | — |
| D10 | The first mined items calibrate the procedure (measured per-item cost, rejection and U rates) and support no claim beyond themselves. | 2026-11-01 | [§10](#10-cost-sequencing-and-the-first-pass) | — |