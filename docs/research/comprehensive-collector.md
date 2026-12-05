---
title: "Accessible accounting stores"
status: accepted
date: 2026-10-03
summary: "Implementation evidence from the two read-only audits and live collection."
---

# Accessible accounting stores

## Evidence

The supplied audits found 213 music workflow primary records: 188 version-2
heads with companion journals and 25 legacy full-state records. Workflow agents
carry cumulative usage; their history entries do not carry request usage or
request timing. Child session persistence defaults to disabled. Looking only at
ordinary Pi messages therefore materially undercounts workflow activity.

Version-2 journals replace array cells. The head commits a byte prefix, generation,
sequence and SHA-256 chain; bytes beyond that prefix are not committed evidence.
Run and summary totals repeat child totals and must not be added to agent totals.
Normalized subagent transcripts repeat raw assistant messages, including response
identity and client-derived timing.

The audits identified mounted filesystem aliases, nested child sessions, repo-local
Pi stores, mixed legacy/new workflow formats, unsupported Gemini stores and two
unreadable host Claude directories. Accessible mounted stores are not equivalent
to all installations or lifetime usage. Workflow retention and temporary-store
cleanup remove evidence.

## Implementation discoveries

Live reconstruction found repeated logical call identities within a single run
with differing cumulative counters. These entries remain separate, nonadditive
views with warnings, rather than choosing an arbitrary total. Stable agent keys
use run identity and final array index; call keys separately expose the ambiguity.

A first whole-corpus collection exceeded a 240-second bound. Reusing unchanged
normalized files made subsequent full collections practical. Changed large files
still require full parsing; this implementation does not assume append-only files.

See the [implementation plan](../plans/comprehensive-collector.md) and
[verification](../qa/comprehensive-collector.md).
