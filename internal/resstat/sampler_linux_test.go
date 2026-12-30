//go:build linux

package resstat

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func makeProcStatLine(pid int, comm string, utime, stime uint64, rss int64) string {
	// Fields 3..24 (22 fields after ") "):
	// 3:state 4:ppid 5:pgrp 6:session 7:tty 8:tpgid 9:flags 10..13:flt 14:utime 15:stime 16:cutime 17:cstime 18:prio 19:nice 20:threads 21:itreal 22:starttime 23:vsize 24:rss
	return fmt.Sprintf("%d (%s) R 1 1 1 0 -1 0 0 0 0 0 %d %d 0 0 20 0 1 0 100 0 %d 0 0 0 0 0",
		pid, comm, utime, stime, rss)
}

func approxEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func TestSamplerHostJailAgentAndTick0Baseline(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	cgRoot := filepath.Join(root, "cgroup")
	drmRoot := filepath.Join(root, "drm")

	now := time.Unix(1700000000, 0)
	// Tick 0:
	// Host: busy = 100+0+50 = 150, idle = 850, total = 1000. NumCPU = 4.
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 50 850 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal:       1048576 kB\nMemFree:        100000 kB\nMemAvailable:   262144 kB\n")

	// Agent PIDs: two "pi" processes (one with spaces/parens in stat comm) and one non-agent "bash".
	writeFile(t, filepath.Join(procRoot, "101", "comm"), "pi\n")
	writeFile(t, filepath.Join(procRoot, "101", "stat"), makeProcStatLine(101, "pi", 10, 5, 100))
	writeFile(t, filepath.Join(procRoot, "101", "cmdline"), "secret-arg\x00")
	writeFile(t, filepath.Join(procRoot, "101", "environ"), "SECRET=1\x00")
	_ = os.Chmod(filepath.Join(procRoot, "101", "cmdline"), 0o000)
	_ = os.Chmod(filepath.Join(procRoot, "101", "environ"), 0o000)

	writeFile(t, filepath.Join(procRoot, "102", "comm"), "pi\n")
	writeFile(t, filepath.Join(procRoot, "102", "stat"), makeProcStatLine(102, "pi (worker)", 20, 10, 200))

	writeFile(t, filepath.Join(procRoot, "103", "comm"), "bash\n")
	writeFile(t, filepath.Join(procRoot, "103", "stat"), makeProcStatLine(103, "bash", 50, 50, 300))

	// Jail cgroup: yolo-jail-1 at depth 2.
	jailDir := filepath.Join(cgRoot, "user.slice", "yolo-jail-1")
	writeFile(t, filepath.Join(jailDir, "cpu.stat"), "usage_usec 1000000\nnr_periods 10\n")
	writeFile(t, filepath.Join(jailDir, "memory.current"), "104857600\n")
	writeFile(t, filepath.Join(jailDir, "cgroup.procs"), "101\n102\n")

	// DRM GPU.
	writeFile(t, filepath.Join(drmRoot, "card0", "device", "gpu_busy_percent"), "35\n")
	writeFile(t, filepath.Join(drmRoot, "card0", "device", "mem_info_vram_used"), "1000000\n")
	writeFile(t, filepath.Join(drmRoot, "card1", "device", "gpu_busy_percent"), "60\n")
	writeFile(t, filepath.Join(drmRoot, "card1", "device", "mem_info_vram_used"), "2000000\n")

	nvidiaCalled := false
	s := NewSampler(Options{
		ProcRoot:   procRoot,
		CgroupRoot: cgRoot,
		DRMRoot:    drmRoot,
		NvidiaSMI:  "/usr/bin/nvidia-smi",
		RunCommand: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			nvidiaCalled = true
			return nil, nil
		},
		Now:      func() time.Time { return now },
		NumCPU:   4,
		PageSize: 4096,
	})

	// Tick 0: seeds baseline and returns nil.
	samples0, err := s.Sample(ctx)
	if err != nil {
		t.Fatalf("tick 0 Sample: %v", err)
	}
	if len(samples0) != 0 {
		t.Fatalf("tick 0 returned %d samples, want 0", len(samples0))
	}

	// Advance 10 seconds to Tick 1.
	now = now.Add(10 * time.Second)
	// Host: +100 busy, +400 total => (100/400) * 4 * 100 = 100.0% (1 full core).
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  200 0 50 1150 0 0 0 0 0 0\n")
	// PID 101: +50 jiffies => (50/400) * 4 * 100 = 50.0%
	writeFile(t, filepath.Join(procRoot, "101", "stat"), makeProcStatLine(101, "pi", 45, 20, 150))
	// PID 102: +50 jiffies => (50/400) * 4 * 100 = 50.0%
	writeFile(t, filepath.Join(procRoot, "102", "stat"), makeProcStatLine(102, "pi (worker)", 55, 25, 250))
	// Jail: +15_000_000 usec over 10_000_000 wall usec => 150.0%
	writeFile(t, filepath.Join(jailDir, "cpu.stat"), "usage_usec 16000000\n")

	samples1, err := s.Sample(ctx)
	if err != nil {
		t.Fatalf("tick 1 Sample: %v", err)
	}
	if nvidiaCalled {
		t.Error("nvidia-smi should not be called when DRM sysfs succeeded")
	}

	byKey := map[string]Sample{}
	for _, sm := range samples1 {
		byKey[sm.Scope+":"+sm.ScopeID] = sm
	}

	host, ok := byKey["host:host"]
	if !ok {
		t.Fatalf("missing host sample in %+v", samples1)
	}
	if !approxEqual(host.CPUPct, 100.0, 0.01) {
		t.Errorf("host CPUPct = %v, want 100.0", host.CPUPct)
	}
	wantMem := int64(1048576-262144) * 1024
	if host.MemRSSBytes != wantMem {
		t.Errorf("host MemRSSBytes = %d, want %d", host.MemRSSBytes, wantMem)
	}
	if host.ActiveProcs != 3 {
		t.Errorf("host ActiveProcs = %d, want 3", host.ActiveProcs)
	}
	if host.GPUUtilPct == nil || *host.GPUUtilPct != 60.0 {
		t.Errorf("host GPUUtilPct = %v, want 60.0", host.GPUUtilPct)
	}
	if host.GPUMemBytes == nil || *host.GPUMemBytes != 3000000 {
		t.Errorf("host GPUMemBytes = %v, want 3000000", host.GPUMemBytes)
	}

	jail, ok := byKey["jail:user.slice/yolo-jail-1"]
	if !ok {
		t.Fatalf("missing jail sample in %+v", samples1)
	}
	if !approxEqual(jail.CPUPct, 150.0, 0.01) || jail.MemRSSBytes != 104857600 || jail.ActiveProcs != 2 {
		t.Errorf("unexpected jail sample: %+v", jail)
	}

	agent, ok := byKey["agent:pi"]
	if !ok {
		t.Fatalf("missing agent:pi sample in %+v", samples1)
	}
	if !approxEqual(agent.CPUPct, 100.0, 0.01) || agent.MemRSSBytes != (150+250)*4096 || agent.ActiveProcs != 2 {
		t.Errorf("unexpected agent sample: %+v", agent)
	}
}

func TestSamplerCounterResetClampAndEviction(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	cgRoot := filepath.Join(root, "cgroup")

	now := time.Unix(1700000000, 0)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 50 850 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")
	writeFile(t, filepath.Join(procRoot, "201", "comm"), "claude\n")
	writeFile(t, filepath.Join(procRoot, "201", "stat"), makeProcStatLine(201, "claude", 500, 100, 50))

	jailDir := filepath.Join(cgRoot, "libpod-abc")
	writeFile(t, filepath.Join(jailDir, "cpu.stat"), "usage_usec 5000000\n")
	writeFile(t, filepath.Join(jailDir, "memory.current"), "2048\n")
	writeFile(t, filepath.Join(jailDir, "cgroup.procs"), "201\n")

	s := NewSampler(Options{
		ProcRoot:         procRoot,
		CgroupRoot:       cgRoot,
		DRMRoot:          filepath.Join(root, "drm-empty"),
		DisableNvidiaSMI: true,
		Now:              func() time.Time { return now },
		NumCPU:           2,
		PageSize:         4096,
	})

	if _, err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}

	// Simulate counter resets (smaller values on tick 1).
	now = now.Add(5 * time.Second)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  50 0 10 100 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "201", "stat"), makeProcStatLine(201, "claude", 10, 5, 50))
	writeFile(t, filepath.Join(jailDir, "cpu.stat"), "usage_usec 1000\n")

	samples, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sm := range samples {
		if sm.CPUPct != 0 {
			t.Errorf("%s:%s CPUPct = %v, want 0 after counter reset", sm.Scope, sm.ScopeID, sm.CPUPct)
		}
	}

	// Vanish PID 201 and cgroup libpod-abc; verify eviction on tick 2.
	_ = os.RemoveAll(filepath.Join(procRoot, "201"))
	_ = os.RemoveAll(jailDir)
	now = now.Add(5 * time.Second)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 10 200 0 0 0 0 0 0\n")

	samples2, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples2) != 1 || samples2[0].Scope != ScopeHost {
		t.Fatalf("expected only host sample after eviction, got %+v", samples2)
	}
	if len(s.prevPIDs) != 0 || len(s.prevCgroups) != 0 {
		t.Errorf("expected prev maps to be empty after eviction, got pids=%d cgroups=%d", len(s.prevPIDs), len(s.prevCgroups))
	}
}

func TestSamplerBoundedCgroupWalk(t *testing.T) {
	ctx := context.Background()

	t.Run("depth limit 4", func(t *testing.T) {
		root := t.TempDir()
		procRoot := filepath.Join(root, "proc")
		cgRoot := filepath.Join(root, "cgroup")

		now := time.Unix(1700000000, 0)
		writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 50 850 0 0 0 0 0 0\n")
		writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")

		// Depth 4 should be visited, depth 5 should NOT.
		depth4 := filepath.Join(cgRoot, "a", "b", "c", "yolo-jail-depth4")
		writeFile(t, filepath.Join(depth4, "cpu.stat"), "usage_usec 1000\n")
		depth5 := filepath.Join(depth4, "yolo-jail-depth5")
		writeFile(t, filepath.Join(depth5, "cpu.stat"), "usage_usec 1000\n")

		s := NewSampler(Options{
			ProcRoot:         procRoot,
			CgroupRoot:       cgRoot,
			DRMRoot:          filepath.Join(root, "drm-empty"),
			DisableNvidiaSMI: true,
			Now:              func() time.Time { return now },
		})
		if _, err := s.Sample(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		writeFile(t, filepath.Join(procRoot, "stat"), "cpu  150 0 50 900 0 0 0 0 0 0\n")
		writeFile(t, filepath.Join(depth4, "cpu.stat"), "usage_usec 501000\n")
		writeFile(t, filepath.Join(depth5, "cpu.stat"), "usage_usec 501000\n")

		samples, err := s.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var foundD4, foundD5 bool
		for _, sm := range samples {
			if sm.Scope == ScopeJail && sm.ScopeID == "a/b/c/yolo-jail-depth4" {
				foundD4 = true
			}
			if sm.Scope == ScopeJail && sm.ScopeID == "a/b/c/yolo-jail-depth4/yolo-jail-depth5" {
				foundD5 = true
			}
		}
		if !foundD4 {
			t.Error("expected depth-4 jail cgroup to be sampled")
		}
		if foundD5 {
			t.Error("depth-5 jail cgroup should not be visited")
		}
	})

	t.Run("dir cap 256", func(t *testing.T) {
		root := t.TempDir()
		procRoot := filepath.Join(root, "proc")
		cgRoot := filepath.Join(root, "cgroup")

		now := time.Unix(1700000000, 0)
		writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 50 850 0 0 0 0 0 0\n")
		writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")

		for i := 0; i < 270; i++ {
			d := filepath.Join(cgRoot, fmt.Sprintf("yolo-jail-%03d", i))
			writeFile(t, filepath.Join(d, "cpu.stat"), "usage_usec 1000\n")
		}

		s := NewSampler(Options{
			ProcRoot:         procRoot,
			CgroupRoot:       cgRoot,
			DRMRoot:          filepath.Join(root, "drm-empty"),
			DisableNvidiaSMI: true,
			Now:              func() time.Time { return now },
		})
		if _, err := s.Sample(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
		writeFile(t, filepath.Join(procRoot, "stat"), "cpu  150 0 50 900 0 0 0 0 0 0\n")
		for i := 0; i < 270; i++ {
			d := filepath.Join(cgRoot, fmt.Sprintf("yolo-jail-%03d", i))
			writeFile(t, filepath.Join(d, "cpu.stat"), "usage_usec 501000\n")
		}

		samples, err := s.Sample(ctx)
		if err != nil {
			t.Fatal(err)
		}
		jails := 0
		for _, sm := range samples {
			if sm.Scope == ScopeJail {
				jails++
			}
		}
		if jails > maxCgroupDirs-1 {
			t.Errorf("jails = %d, exceeded maxCgroupDirs-1 (%d)", jails, maxCgroupDirs-1)
		}
		if jails == 0 {
			t.Error("expected some jail cgroups to be sampled before hitting cap")
		}
	})
}

func TestSamplerNvidiaSMIFallbackAndTimeout(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	now := time.Unix(1700000000, 0)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 50 850 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")

	s := NewSampler(Options{
		ProcRoot:   procRoot,
		CgroupRoot: filepath.Join(root, "cg-empty"),
		DRMRoot:    filepath.Join(root, "drm-empty"),
		NvidiaSMI:  "/usr/bin/nvidia-smi",
		RunCommand: func(cmdCtx context.Context, name string, args ...string) ([]byte, error) {
			deadline, ok := cmdCtx.Deadline()
			if !ok {
				return nil, errors.New("missing 2s deadline")
			}
			if rem := time.Until(deadline); rem <= 0 || rem > 2*time.Second+100*time.Millisecond {
				return nil, fmt.Errorf("unexpected deadline remaining: %v", rem)
			}
			if !strings.Contains(strings.Join(args, " "), "utilization.gpu,memory.used") {
				return nil, fmt.Errorf("unexpected args: %v", args)
			}
			return []byte("25, 512\n75.5, 1024\n"), nil
		},
		Now: func() time.Time { return now },
	})

	if _, err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  150 0 50 900 0 0 0 0 0 0\n")

	samples, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 || samples[0].Scope != ScopeHost {
		t.Fatalf("unexpected samples: %+v", samples)
	}
	if samples[0].GPUUtilPct == nil || *samples[0].GPUUtilPct != 75.5 {
		t.Errorf("GPUUtilPct = %v, want 75.5", samples[0].GPUUtilPct)
	}
	wantMem := int64(512+1024) * 1024 * 1024
	if samples[0].GPUMemBytes == nil || *samples[0].GPUMemBytes != wantMem {
		t.Errorf("GPUMemBytes = %v, want %d", samples[0].GPUMemBytes, wantMem)
	}
}

func TestNewSamplerCountsHostCPUsFromProcStat(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	cgRoot := filepath.Join(root, "cgroup")
	drmRoot := filepath.Join(root, "drm")

	var stat strings.Builder
	stat.WriteString("cpu  100 0 50 850 0 0 0 0 0 0\n")
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&stat, "cpu%d 10 0 5 85 0 0 0 0 0 0\n", i)
	}
	stat.WriteString("intr 12345\n")
	writeFile(t, filepath.Join(procRoot, "stat"), stat.String())
	writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1024 kB\nMemAvailable: 512 kB\n")

	now := time.Unix(1700000000, 0)
	s := NewSampler(Options{
		ProcRoot:         procRoot,
		CgroupRoot:       cgRoot,
		DRMRoot:          drmRoot,
		DisableNvidiaSMI: true,
		Now:              func() time.Time { return now },
		PageSize:         4096,
	})
	if s.numCPU != 16 {
		t.Fatalf("s.numCPU = %d, want 16 from /proc/stat", s.numCPU)
	}

	if _, err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	// deltaBusy = 100, deltaTotal = 1000 -> 10% of 16 CPUs = 160.0%.
	var stat2 strings.Builder
	stat2.WriteString("cpu  200 0 50 1750 0 0 0 0 0 0\n")
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&stat2, "cpu%d 20 0 5 175 0 0 0 0 0 0\n", i)
	}
	writeFile(t, filepath.Join(procRoot, "stat"), stat2.String())

	samples, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(samples) != 1 || samples[0].Scope != ScopeHost {
		t.Fatalf("unexpected samples: %+v", samples)
	}
	if !approxEqual(samples[0].CPUPct, 160.0, 0.01) {
		t.Fatalf("Host CPUPct = %v, want 160.0", samples[0].CPUPct)
	}
}

func TestAuditP2S9_SamplerHostSeedCgroupKeyPidsAndStarttime(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	cgRoot := filepath.Join(root, "cgroup")
	drmRoot := filepath.Join(root, "drm-empty")

	// Start with missing /proc/stat on tick 0 so hasHostCPU stays false.
	writeFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 1024 kB\nMemAvailable: 512 kB\n")
	writeFile(t, filepath.Join(procRoot, "100", "comm"), "pi\n")
	// 22+ fields after ") ": field 11=utime, 12=stime, 19=starttime, 21=rss
	writeFile(t, filepath.Join(procRoot, "100", "stat"),
		"100 (pi) S 1 1 1 0 -1 0 0 0 0 0 100 0 0 0 20 0 1 0 555 0 10\n")

	// Two cgroups with same basename under different slices, plus pids.current.
	cg1 := filepath.Join(cgRoot, "slice-a", "yolo-jail-1")
	cg2 := filepath.Join(cgRoot, "slice-b", "yolo-jail-1")
	writeFile(t, filepath.Join(cg1, "cpu.stat"), "usage_usec 1000\n")
	writeFile(t, filepath.Join(cg1, "pids.current"), "7\n")
	writeFile(t, filepath.Join(cg1, "cgroup.procs"), "")
	writeFile(t, filepath.Join(cg2, "cpu.stat"), "usage_usec 2000\n")
	writeFile(t, filepath.Join(cg2, "pids.current"), "3\n")

	now := time.Unix(1700000000, 0)
	s := NewSampler(Options{
		ProcRoot:         procRoot,
		CgroupRoot:       cgRoot,
		DRMRoot:          drmRoot,
		DisableNvidiaSMI: true,
		NumCPU:           1,
		PageSize:         4096,
		Now:              func() time.Time { return now },
	})

	// Tick 0: seeds without host stat.
	if samples, err := s.Sample(ctx); err != nil || samples != nil {
		t.Fatalf("tick 0 = (%v, %v), want (nil, nil)", samples, err)
	}

	// Tick 1: /proc/stat appears for the first time -> must NOT emit 0% host or agent samples.
	now = now.Add(time.Second)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  100 0 0 900 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "100", "stat"),
		"100 (pi) S 1 1 1 0 -1 0 0 0 0 0 150 0 0 0 20 0 1 0 555 0 10\n")
	writeFile(t, filepath.Join(cg1, "cpu.stat"), "usage_usec 501000\n")
	writeFile(t, filepath.Join(cg2, "cpu.stat"), "usage_usec 252000\n")

	samples, err := s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var jailKeys = map[string]int64{}
	for _, sm := range samples {
		if sm.Scope == ScopeHost || sm.Scope == ScopeAgent {
			t.Fatalf("unexpected %s sample on first host stat tick: %+v", sm.Scope, sm)
		}
		if sm.Scope == ScopeJail {
			jailKeys[sm.ScopeID] = sm.ActiveProcs
		}
	}
	if jailKeys["slice-a/yolo-jail-1"] != 7 || jailKeys["slice-b/yolo-jail-1"] != 3 {
		t.Fatalf("jailKeys = %+v, want both relative paths with pids.current 7 and 3", jailKeys)
	}

	// Tick 2: PID 100 is reused with a DIFFERENT starttime (999 != 555) -> must skip agent delta.
	now = now.Add(time.Second)
	writeFile(t, filepath.Join(procRoot, "stat"), "cpu  200 0 0 1800 0 0 0 0 0 0\n")
	writeFile(t, filepath.Join(procRoot, "100", "stat"),
		"100 (pi) S 1 1 1 0 -1 0 0 0 0 0 999 0 0 0 20 0 1 0 999 0 10\n")

	samples, err = s.Sample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sawHost, sawAgent bool
	for _, sm := range samples {
		if sm.Scope == ScopeHost {
			sawHost = true
		}
		if sm.Scope == ScopeAgent {
			sawAgent = true
		}
	}
	if !sawHost {
		t.Fatal("expected host sample on tick 2")
	}
	if sawAgent {
		t.Fatal("expected no agent sample when PID 100 starttime changed (PID reuse)")
	}
}
