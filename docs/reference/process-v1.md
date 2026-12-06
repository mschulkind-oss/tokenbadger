---
title: "Process resource API v1"
date: 2026-11-16
status: accepted
stage: CURRENT
next: "Maintain wire regression coverage; revisit the sample interval if the cost of serve changes"
tags: [interface, diagnostics, process]
summary: "Read-only CPU, memory and storage I/O figures that the serve process reports about itself."
---

# Process resource API v1

`GET /api/process` returns version `process-v1` JSON behind the same Host/Origin/GET
guards as the other read-only routes. It describes only the `serve` process itself:
what it costs to run. It contains no paths, command lines, environment, prompts or
session data; every value is a number, the process ID or a timestamp. Source
freshness and agent state are not reported here.

A request reads the recorder's stored samples and takes none of its own. The
recorder takes one sample at startup and one every 30 seconds, and keeps the latest
120 (one hour). The same sample is added to each `serve.heartbeat` line in the
diagnostics log (see the README diagnostics section).

## Terms

- **RSS** is the resident set size: the physical memory the process holds.
- **CPU percent** is CPU seconds (user plus system) divided by wall-clock seconds.
  100 means one full core; a value above 100 means more than one core.
- **I/O bytes** are storage bytes as the kernel reports them for this process
  (`read_bytes` and `write_bytes` in `/proc/self/io`). They exclude reads served
  from the page cache, so a busy process can show little read I/O.
- **Unknown** is `null`. A value that cannot be read, or a rate that cannot be
  computed, is never reported as zero.

## Response shape

| Field | Meaning |
| :--- | :--- |
| `version` | `process-v1` |
| `generatedAt` | UTC time of this answer |
| `pid` | Process ID of `serve` |
| `startedAt` | UTC time the recorder started with the process |
| `intervalSeconds` | The sampling interval, 30 |
| `current` | The latest sample, or null before the first |
| `rates.interval` | Rates between the latest two samples; null until there are two |
| `rates.window` | Rates between the oldest and latest retained samples; null until there are two |
| `lifetime.cpuPercent` | Average CPU percent since start; null during the first second of uptime |
| `samples` | The retained samples, oldest first |

`current` fields:

| Field | Meaning |
| :--- | :--- |
| `at`, `uptimeSeconds` | Sample time and seconds since start |
| `cpuUserSeconds`, `cpuSystemSeconds` | Cumulative CPU time since start |
| `rssBytes`, `maxRssBytes` | Current and peak RSS |
| `readBytes`, `writeBytes` | Cumulative storage I/O since start |
| `goroutines` | Live Go goroutines |
| `heapBytes` | Bytes in live and not-yet-swept heap objects |
| `openFds` | Open file descriptors |

`rates.interval` and `rates.window` fields: `windowSeconds`, `cpuPercent`,
`readBytesPerSecond`, `writeBytesPerSecond`. A rate is `null` when either sample
lacks the counter or the counter went backwards.

Each `samples` entry has `at`, `rssBytes`, and, against the preceding sample,
`cpuPercent`, `readBytes` and `writeBytes` (byte deltas). The first entry's deltas
are `null`.

## Heartbeat object

`serve.heartbeat` events carry a `process` object with `cpuUserSeconds`,
`cpuSystemSeconds`, `cpuPercent` (over the preceding interval), `rssBytes`,
`readBytes` and `writeBytes` (interval deltas), `goroutines` and `openFds`. Unknown
values are `null`.

## Limits

The figures come from the Linux kernel and the Go runtime. On other platforms every
field is `null`. When the route is wired without a recorder it answers
`{"version":"process-v1","status":"disabled"}`. `serve --demo` reports the real
process, since these figures are not about agents.
