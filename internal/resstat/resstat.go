// Package resstat provides read-only host, cgroup v2 jail, and agent process resource sampling.
package resstat

import (
	"context"
	"time"
)

const (
	ScopeHost  = "host"
	ScopeJail  = "jail"
	ScopeAgent = "agent"
)

// Sample is one point-in-time CPU, memory, and optional GPU observation.
type Sample struct {
	AtMS        int64    `json:"at_ms"`
	Scope       string   `json:"scope"`
	ScopeID     string   `json:"scope_id"`
	CPUPct      float64  `json:"cpu_pct"`
	MemRSSBytes int64    `json:"mem_rss_bytes"`
	GPUUtilPct  *float64 `json:"gpu_util_pct,omitempty"`
	GPUMemBytes *int64   `json:"gpu_mem_bytes,omitempty"`
	ActiveProcs int64    `json:"active_procs"`
}

// GPUCommandRunner executes an optional external GPU probe command.
type GPUCommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Options configures filesystem roots and probes for a Sampler.
type Options struct {
	ProcRoot         string
	CgroupRoot       string
	DRMRoot          string
	NvidiaSMI        string
	DisableNvidiaSMI bool
	RunCommand       GPUCommandRunner
	Now              func() time.Time
	NumCPU           int
	PageSize         int
}
