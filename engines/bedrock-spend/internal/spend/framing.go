package spend

import (
	"bufio"
	"context"
	"io"
)

// readFrame retains at most limit bytes. A batch boundary is not a file tail.
// Oversized records are discarded in committed chunks, never persisted as text.
func readFrame(ctx context.Context, r *bufio.Reader, limit int64, discard bool) (line []byte, length int64, complete, oversized bool, err error) {
	oversized = discard
	for {
		if err = ctx.Err(); err != nil {
			return
		}
		part, readErr := r.ReadSlice('\n')
		length += int64(len(part))
		if length > limit {
			oversized = true
			line = nil
		}
		if !oversized {
			line = append(line, part...)
		}
		if len(part) > 0 && part[len(part)-1] == '\n' {
			complete = true
			return
		}
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if readErr != nil && readErr != io.EOF {
			err = readErr
		}
		return
	}
}
func parseLimits(j parseJob) (bytes int64, lines int, frame int64) {
	bytes = j.Limits.MaxBytes
	lines = j.Limits.MaxLines
	if bytes <= 0 {
		bytes = 1 << 62
	}
	if lines <= 0 {
		lines = int(^uint(0) >> 1)
	}
	frame = min(bytes, int64(1<<20))
	if j.Source.Agent == "claude-metadata" || j.Source.Agent == "cloud-usage-metadata" || j.Source.Agent == "cloud-usage-v2" {
		frame = min(bytes, int64(metadataLineLimit+1))
	}
	return
}
