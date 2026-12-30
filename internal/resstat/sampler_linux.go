//go:build linux

package resstat

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxCgroupDepth = 4
	maxCgroupDirs  = 256
	nvidiaTimeout  = 2 * time.Second
)

var knownAgentComms = map[string]struct{}{
	"pi":       {},
	"claude":   {},
	"codex":    {},
	"opencode": {},
	"gemini":   {},
	"copilot":  {},
}

type procCPUBaseline struct {
	jiffies   uint64
	starttime uint64
}

type cgroupBaseline struct {
	usageUsec uint64
	at        time.Time
}

// Sampler samples host, cgroup v2 jail, and agent process CPU/RAM/GPU metrics on Linux.
type Sampler struct {
	procRoot   string
	cgroupRoot string
	drmRoot    string
	nvidiaSMI  string
	runCmd     GPUCommandRunner
	now        func() time.Time
	numCPU     int
	pageSize   int

	mu            sync.Mutex
	seeded        bool
	hasHostCPU    bool
	prevHostBusy  uint64
	prevHostTotal uint64
	prevCgroups   map[string]cgroupBaseline
	prevPIDs      map[int]procCPUBaseline
}

// NewSampler constructs a read-only Linux resource sampler.
func NewSampler(opts Options) *Sampler {
	procRoot := opts.ProcRoot
	if procRoot == "" {
		procRoot = "/proc"
	}
	cgroupRoot := opts.CgroupRoot
	if cgroupRoot == "" {
		cgroupRoot = "/sys/fs/cgroup"
	}
	drmRoot := opts.DRMRoot
	if drmRoot == "" {
		drmRoot = "/sys/class/drm"
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	numCPU := opts.NumCPU
	if numCPU <= 0 {
		numCPU = countHostCPUs(filepath.Join(procRoot, "stat"))
		if numCPU <= 0 {
			numCPU = runtime.NumCPU()
		}
		if numCPU <= 0 {
			numCPU = 1
		}
	}
	pageSize := opts.PageSize
	if pageSize <= 0 {
		pageSize = os.Getpagesize()
		if pageSize <= 0 {
			pageSize = 4096
		}
	}
	nvidiaSMI := opts.NvidiaSMI
	if nvidiaSMI == "" && !opts.DisableNvidiaSMI {
		if path, err := exec.LookPath("nvidia-smi"); err == nil {
			nvidiaSMI = path
		}
	}
	runCmd := opts.RunCommand
	if runCmd == nil {
		runCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		}
	}
	return &Sampler{
		procRoot:    procRoot,
		cgroupRoot:  cgroupRoot,
		drmRoot:     drmRoot,
		nvidiaSMI:   nvidiaSMI,
		runCmd:      runCmd,
		now:         now,
		numCPU:      numCPU,
		pageSize:    pageSize,
		prevCgroups: make(map[string]cgroupBaseline),
		prevPIDs:    make(map[int]procCPUBaseline),
	}
}

// Sample reads /proc, cgroup v2, and GPU sysfs/CLI to produce host, jail, and agent samples.
// The first call seeds CPU baselines and returns nil, nil to avoid cold-start spikes.
func (s *Sampler) Sample(ctx context.Context) ([]Sample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	atMS := now.UnixMilli()

	hostBusy, hostTotal, hostCPUOK := readHostStat(filepath.Join(s.procRoot, "stat"))
	hadHostCPU := s.hasHostCPU
	var deltaHostTotal uint64
	var hostCPUPct float64
	if hostCPUOK && hadHostCPU {
		if hostTotal > s.prevHostTotal && hostBusy >= s.prevHostBusy {
			deltaHostTotal = hostTotal - s.prevHostTotal
			deltaBusy := hostBusy - s.prevHostBusy
			hostCPUPct = float64(deltaBusy) / float64(deltaHostTotal) * float64(s.numCPU) * 100.0
		}
	}

	cgroups := s.scanCgroups()
	procs, totalProcs := s.scanProcs()

	if !s.seeded {
		if hostCPUOK {
			s.prevHostBusy = hostBusy
			s.prevHostTotal = hostTotal
			s.hasHostCPU = true
		}
		for name, cg := range cgroups {
			if cg.hasCPU {
				s.prevCgroups[name] = cgroupBaseline{usageUsec: cg.usageUsec, at: now}
			}
		}
		for pid, p := range procs {
			s.prevPIDs[pid] = procCPUBaseline{jiffies: p.jiffies, starttime: p.starttime}
		}
		s.seeded = true
		return nil, nil
	}

	var out []Sample

	// Host sample.
	if hostCPUOK {
		if hadHostCPU {
			memUsedBytes := readHostMemUsedBytes(filepath.Join(s.procRoot, "meminfo"))
			gpuUtil, gpuMem := s.probeHostGPU(ctx)
			out = append(out, Sample{
				AtMS:        atMS,
				Scope:       ScopeHost,
				ScopeID:     "host",
				CPUPct:      hostCPUPct,
				MemRSSBytes: memUsedBytes,
				GPUUtilPct:  gpuUtil,
				GPUMemBytes: gpuMem,
				ActiveProcs: int64(totalProcs),
			})
		}
		s.prevHostBusy = hostBusy
		s.prevHostTotal = hostTotal
		s.hasHostCPU = true
	}

	// Jail samples (evict vanished cgroups).
	nextCgroups := make(map[string]cgroupBaseline, len(cgroups))
	for name, cg := range cgroups {
		if !cg.hasCPU {
			continue
		}
		nextCgroups[name] = cgroupBaseline{usageUsec: cg.usageUsec, at: now}
		prev, ok := s.prevCgroups[name]
		if !ok {
			continue
		}
		var cpuPct float64
		wallUsec := now.Sub(prev.at).Microseconds()
		if wallUsec > 0 && cg.usageUsec >= prev.usageUsec {
			deltaUsec := cg.usageUsec - prev.usageUsec
			cpuPct = float64(deltaUsec) / float64(wallUsec) * 100.0
		}
		out = append(out, Sample{
			AtMS:        atMS,
			Scope:       ScopeJail,
			ScopeID:     name,
			CPUPct:      cpuPct,
			MemRSSBytes: cg.memBytes,
			ActiveProcs: cg.activeProcs,
		})
	}
	s.prevCgroups = nextCgroups

	// Agent samples (evict vanished PIDs).
	type agentAgg struct {
		cpuPct      float64
		memRSSBytes int64
		activeProcs int64
	}
	agents := make(map[string]*agentAgg)
	nextPIDs := make(map[int]procCPUBaseline, len(procs))
	for pid, p := range procs {
		nextPIDs[pid] = procCPUBaseline{jiffies: p.jiffies, starttime: p.starttime}
		if !hadHostCPU {
			continue
		}
		prev, ok := s.prevPIDs[pid]
		if !ok || prev.starttime != p.starttime {
			continue
		}
		var cpuPct float64
		if deltaHostTotal > 0 && p.jiffies >= prev.jiffies {
			deltaJiffies := p.jiffies - prev.jiffies
			cpuPct = float64(deltaJiffies) / float64(deltaHostTotal) * float64(s.numCPU) * 100.0
		}
		agg := agents[p.comm]
		if agg == nil {
			agg = &agentAgg{}
			agents[p.comm] = agg
		}
		agg.cpuPct += cpuPct
		agg.memRSSBytes += p.rssPages * int64(s.pageSize)
		agg.activeProcs++
	}
	s.prevPIDs = nextPIDs

	for agent, agg := range agents {
		out = append(out, Sample{
			AtMS:        atMS,
			Scope:       ScopeAgent,
			ScopeID:     agent,
			CPUPct:      agg.cpuPct,
			MemRSSBytes: agg.memRSSBytes,
			ActiveProcs: agg.activeProcs,
		})
	}

	return out, nil
}

func readHostStat(path string) (busy, total uint64, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, false
	}
	line, _, _ := bytes.Cut(data, []byte{'\n'})
	fields := strings.Fields(string(line))
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	// Fields after "cpu": user, nice, system, idle, iowait, irq, softirq, steal
	// (guest and guest_nice are already included in user and nice on Linux).
	limit := min(len(fields), 9)
	var vals [8]uint64
	for i := 1; i < limit; i++ {
		v, err := strconv.ParseUint(fields[i], 10, 64)
		if err != nil {
			return 0, 0, false
		}
		vals[i-1] = v
		total += v
	}
	idle := vals[3] + vals[4]
	if total >= idle {
		busy = total - idle
	}
	return busy, total, true
}

// countHostCPUs counts per-CPU lines (cpu0, cpu1, ...) in /proc/stat so the
// CPU percentage multiplier matches the system-wide CPU set summed in the
// aggregate "cpu" line rather than the process's CPU affinity mask.
func countHostCPUs(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		rest := line[3:]
		if len(rest) == 0 || rest[0] < '0' || rest[0] > '9' {
			continue
		}
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			count++
		}
	}
	return count
}

func readHostMemUsedBytes(path string) int64 {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	var totalKB, availKB int64
	var hasTotal, hasAvail bool
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			if v, ok := parseMeminfoKB(line); ok {
				totalKB = v
				hasTotal = true
			}
		} else if strings.HasPrefix(line, "MemAvailable:") {
			if v, ok := parseMeminfoKB(line); ok {
				availKB = v
				hasAvail = true
			}
		}
		if hasTotal && hasAvail {
			break
		}
	}
	if !hasTotal || !hasAvail || totalKB < availKB {
		return 0
	}
	return (totalKB - availKB) * 1024
}

func parseMeminfoKB(line string) (int64, bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, false
	}
	v, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

type cgroupReading struct {
	usageUsec   uint64
	hasCPU      bool
	memBytes    int64
	activeProcs int64
}

func isJailCgroupName(name string) bool {
	if strings.HasPrefix(name, "yolo-jail") ||
		strings.HasPrefix(name, "libpod-") ||
		strings.HasPrefix(name, "docker-") ||
		strings.HasPrefix(name, "containerd-") {
		return true
	}
	return strings.HasSuffix(name, ".scope") && (strings.Contains(name, "yolo") || strings.Contains(name, "podman"))
}

func (s *Sampler) scanCgroups() map[string]cgroupReading {
	out := make(map[string]cgroupReading)
	type dirItem struct {
		path  string
		depth int
	}
	queue := []dirItem{{path: s.cgroupRoot, depth: 0}}
	visited := 0

	for len(queue) > 0 && visited < maxCgroupDirs {
		cur := queue[0]
		queue = queue[1:]
		visited++

		if cur.depth > 0 {
			name := filepath.Base(cur.path)
			if isJailCgroupName(name) {
				if r, ok := readCgroupDir(cur.path); ok {
					key, err := filepath.Rel(s.cgroupRoot, cur.path)
					if err != nil || key == "" || key == "." {
						key = name
					}
					out[filepath.ToSlash(key)] = r
				}
			}
		}
		if cur.depth >= maxCgroupDepth {
			continue
		}
		entries, err := os.ReadDir(cur.path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			// Never follow symlinks (ReadDir entry.IsDir() is false for symlinks).
			queue = append(queue, dirItem{
				path:  filepath.Join(cur.path, entry.Name()),
				depth: cur.depth + 1,
			})
		}
	}
	return out
}

func readCgroupDir(dir string) (cgroupReading, bool) {
	var r cgroupReading
	if cpuData, err := os.ReadFile(filepath.Join(dir, "cpu.stat")); err == nil {
		for _, line := range strings.Split(string(cpuData), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "usage_usec" {
				if v, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					r.usageUsec = v
					r.hasCPU = true
				}
				break
			}
		}
	}
	if !r.hasCPU {
		return cgroupReading{}, false
	}
	if memData, err := os.ReadFile(filepath.Join(dir, "memory.current")); err == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(string(memData)), 10, 64); err == nil && v >= 0 {
			r.memBytes = v
		}
	}
	if pidsData, err := os.ReadFile(filepath.Join(dir, "pids.current")); err == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(string(pidsData)), 10, 64); err == nil && v >= 0 {
			r.activeProcs = v
		}
	} else if procsData, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil {
		for _, line := range strings.Split(string(procsData), "\n") {
			if strings.TrimSpace(line) != "" {
				r.activeProcs++
			}
		}
	}
	return r, true
}

type procReading struct {
	comm      string
	jiffies   uint64
	starttime uint64
	rssPages  int64
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (s *Sampler) scanProcs() (map[int]procReading, int) {
	entries, err := os.ReadDir(s.procRoot)
	if err != nil {
		return nil, 0
	}
	out := make(map[int]procReading)
	totalProcs := 0
	for _, entry := range entries {
		name := entry.Name()
		if !isDigits(name) {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		totalProcs++
		pid, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		// Never read /proc/[pid]/cmdline or /proc/[pid]/environ.
		commData, err := os.ReadFile(filepath.Join(s.procRoot, name, "comm"))
		if err != nil {
			continue
		}
		comm := strings.TrimSpace(string(commData))
		if _, ok := knownAgentComms[comm]; !ok {
			continue
		}
		statData, err := os.ReadFile(filepath.Join(s.procRoot, name, "stat"))
		if err != nil {
			continue
		}
		jiffies, starttime, rssPages, ok := parseProcStat(string(statData))
		if !ok {
			continue
		}
		out[pid] = procReading{
			comm:      comm,
			jiffies:   jiffies,
			starttime: starttime,
			rssPages:  rssPages,
		}
	}
	return out, totalProcs
}

func parseProcStat(statStr string) (jiffies uint64, starttime uint64, rssPages int64, ok bool) {
	rparen := strings.LastIndexByte(statStr, ')')
	if rparen < 0 || rparen+1 >= len(statStr) {
		return 0, 0, 0, false
	}
	fields := strings.Fields(statStr[rparen+1:])
	// After ") ", field 0 is state (proc stat field 3), so:
	// utime (field 14) = index 11, stime (field 15) = index 12,
	// starttime (field 22) = index 19, rss (field 24) = index 21.
	if len(fields) <= 21 {
		return 0, 0, 0, false
	}
	utime, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	stime, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	starttime, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	rss, err := strconv.ParseInt(fields[21], 10, 64)
	if err != nil || rss < 0 {
		return 0, 0, 0, false
	}
	return utime + stime, starttime, rss, true
}

func (s *Sampler) probeHostGPU(ctx context.Context) (*float64, *int64) {
	if util, mem, ok := probeDRMGPU(s.drmRoot); ok {
		return util, mem
	}
	if s.nvidiaSMI == "" {
		return nil, nil
	}
	cmdCtx, cancel := context.WithTimeout(ctx, nvidiaTimeout)
	defer cancel()
	out, err := s.runCmd(cmdCtx, s.nvidiaSMI, "--query-gpu=utilization.gpu,memory.used", "--format=csv,noheader,nounits")
	if err != nil {
		return nil, nil
	}
	return parseNvidiaSMIOutput(string(out))
}

func probeDRMGPU(drmRoot string) (*float64, *int64, bool) {
	matches, err := filepath.Glob(filepath.Join(drmRoot, "card*", "device", "gpu_busy_percent"))
	if err != nil || len(matches) == 0 {
		return nil, nil, false
	}
	var hasUtil bool
	var maxUtil float64
	var hasMem bool
	var totalMem int64
	for _, busyPath := range matches {
		data, err := os.ReadFile(busyPath)
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
		if err != nil || v < 0 {
			continue
		}
		if !hasUtil || v > maxUtil {
			maxUtil = v
			hasUtil = true
		}
		vramPath := filepath.Join(filepath.Dir(busyPath), "mem_info_vram_used")
		if vramData, err := os.ReadFile(vramPath); err == nil {
			if m, err := strconv.ParseInt(strings.TrimSpace(string(vramData)), 10, 64); err == nil && m >= 0 {
				totalMem += m
				hasMem = true
			}
		}
	}
	if !hasUtil {
		return nil, nil, false
	}
	var memPtr *int64
	if hasMem {
		memPtr = &totalMem
	}
	return &maxUtil, memPtr, true
}

func parseNvidiaSMIOutput(raw string) (*float64, *int64) {
	var hasUtil bool
	var maxUtil float64
	var hasMem bool
	var totalMem int64
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) != 2 {
			continue
		}
		u, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil || u < 0 {
			continue
		}
		if !hasUtil || u > maxUtil {
			maxUtil = u
			hasUtil = true
		}
		mMiB, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err == nil && mMiB >= 0 {
			totalMem += mMiB * 1024 * 1024
			hasMem = true
		}
	}
	if !hasUtil {
		return nil, nil
	}
	var memPtr *int64
	if hasMem {
		memPtr = &totalMem
	}
	return &maxUtil, memPtr
}
