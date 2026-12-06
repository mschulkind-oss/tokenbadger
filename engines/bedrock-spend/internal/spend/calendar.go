package spend

import "time"

// localMidnight resolves a calendar date like Python zoneinfo's fold=0:
// choose the earlier instant in a fold and use the pre-transition offset for
// a nonexistent midnight. Go time.Date alone normalizes some midnight gaps
// backwards into the previous date (e.g. Sao Paulo 2018-11-04).
func localMidnight(date time.Time, zone *time.Location) time.Time {
	wall := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	offsets := map[int]bool{}
	for h := -48; h <= 48; h += 6 {
		_, offset := wall.Add(time.Duration(h) * time.Hour).In(zone).Zone()
		offsets[offset] = true
	}
	var exact, forward time.Time
	var forwardDelta time.Duration
	for offset := range offsets {
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		local := candidate.In(zone)
		localWall := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), local.Nanosecond(), time.UTC)
		delta := localWall.Sub(wall)
		if delta == 0 && (exact.IsZero() || candidate.Before(exact)) {
			exact = candidate
		}
		if delta > 0 && (forward.IsZero() || delta < forwardDelta) {
			forward = candidate
			forwardDelta = delta
		}
	}
	if !exact.IsZero() {
		return exact.In(zone)
	}
	if !forward.IsZero() {
		return forward.In(zone)
	}
	return time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, zone)
}
