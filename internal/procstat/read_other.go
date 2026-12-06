//go:build !linux

package procstat

import "time"

// SystemReader reports every field as unknown on platforms without /proc.
type SystemReader struct{}

func (SystemReader) Read(now time.Time) Sample { return Sample{At: now} }
