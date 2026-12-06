package spend

import "time"

// TraceEvent contains operational metadata only, never transcript/event payloads.
// Source paths and offsets belong in private local logs, not public projections.
// A start without its finish locates interrupted or slow work. Durations use milliseconds.
type TraceEvent struct {
	Event, Phase, Path string
	Cursor, Size       int64
	DurationMS         int64
	Stats              *ScanStats
	State              *UpdateState
	Err                error
}

func trace(opts AdvanceOptions, event TraceEvent) {
	if opts.OnTrace == nil {
		return
	}
	// Diagnostic observers cannot change accounting outcomes or panic the writer.
	defer func() { _ = recover() }()
	opts.OnTrace(event)
}

func tracePhase(opts AdvanceOptions, phase string) func() {
	begin := time.Now()
	trace(opts, TraceEvent{Event: "phase.started", Phase: phase})
	return func() {
		trace(opts, TraceEvent{Event: "phase.finished", Phase: phase, DurationMS: time.Since(begin).Milliseconds()})
	}
}
