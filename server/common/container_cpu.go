package common

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Container-aware CPU sampler. The package-default `cpu.Percent(0, false)`
// from gopsutil reads /proc/stat which is host-wide — when new-api runs in a
// container alongside noisy neighbours (docker build, security scanners,
// sibling containers), host-wide CPU spikes get attributed to new-api by the
// admission control middleware, producing false-positive 503s.
//
// This sampler reads the container's OWN cgroup CPU accounting instead, so
// the reported percentage is what new-api actually uses, normalised to either
// its CPU quota (if `cpus:` is set in compose) or the host's logical CPU
// count (if uncapped).
//
// Supports both cgroup v2 (the modern default, Docker 20+, kernel 5+) and
// cgroup v1. Returns 0 + ok=false when the cgroup paths are unreadable
// (e.g. on macOS dev box) so callers can fall back to the host-wide
// gopsutil reading without behaviour change.

type cpuSample struct {
	cpuUsageNs uint64
	wallNs     int64
}

var (
	cpuSampleMu   sync.Mutex
	lastCPUSample cpuSample
)

// GetContainerCPUPercent returns the container's CPU usage as a percentage
// of its allocated CPU (quota if set, else host logical CPU count).
//
// On the first call, returns 0 + ok=true (no delta available yet); the
// monitor loop is expected to call this every few seconds so subsequent
// calls produce meaningful values.
//
// Returns ok=false when neither cgroup v2 nor v1 paths are readable.
func GetContainerCPUPercent() (percent float64, ok bool) {
	cpuUsageNs, found := readCgroupCPUUsageNs()
	if !found {
		return 0, false
	}

	now := time.Now().UnixNano()

	cpuSampleMu.Lock()
	prev := lastCPUSample
	lastCPUSample = cpuSample{cpuUsageNs: cpuUsageNs, wallNs: now}
	cpuSampleMu.Unlock()

	// First call after process start — no delta yet.
	if prev.wallNs == 0 {
		return 0, true
	}

	wallDelta := now - prev.wallNs
	if wallDelta <= 0 {
		return 0, true
	}

	if cpuUsageNs < prev.cpuUsageNs {
		// Clock reset / cgroup remount — treat as fresh sample.
		return 0, true
	}
	cpuDelta, ok := SafeUint64ToInt64(cpuUsageNs - prev.cpuUsageNs)
	if !ok {
		return 0, false
	}

	effectiveCPUs := readEffectiveCPUCount()
	if effectiveCPUs <= 0 {
		return 0, false
	}

	// Raw container CPU% (relative to a single core): (cpu_delta / wall_delta) * 100
	// Normalise by effective CPUs so 100% means "all of new-api's allocated cores
	// are saturated", not "one core saturated on a multi-core machine".
	percent = float64(cpuDelta) / float64(wallDelta) * 100.0 / float64(effectiveCPUs)
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		// Clamp: transient over-100 can happen with short sample intervals + jitter.
		percent = 100
	}
	return percent, true
}

// readCgroupCPUUsageNs returns the container's cumulative CPU usage in
// nanoseconds, trying cgroup v2 first (modern default), then v1.
func readCgroupCPUUsageNs() (uint64, bool) {
	// cgroup v2: /sys/fs/cgroup/cpu.stat contains lines like "usage_usec 12345".
	if data, err := os.ReadFile("/sys/fs/cgroup/cpu.stat"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "usage_usec ") {
				v, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "usage_usec ")), 10, 64)
				if err == nil {
					return v * 1000, true // µs → ns
				}
			}
		}
	}

	// cgroup v1: /sys/fs/cgroup/cpu/cpuacct.usage holds nanoseconds directly.
	if data, err := os.ReadFile("/sys/fs/cgroup/cpu/cpuacct.usage"); err == nil {
		v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err == nil {
			return v, true
		}
	}

	// Some kernels mount cgroup v1 under /sys/fs/cgroup/cpuacct/cpuacct.usage
	if data, err := os.ReadFile("/sys/fs/cgroup/cpuacct/cpuacct.usage"); err == nil {
		v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		if err == nil {
			return v, true
		}
	}

	return 0, false
}

// readEffectiveCPUCount returns how many CPUs the container is allowed to use.
// If a CPU quota is configured (docker compose `cpus: N` or k8s limits),
// returns that; otherwise returns the host logical CPU count from runtime.NumCPU().
//
// This matters because docker can pin a container to e.g. 2 cores on a
// 16-core host — without normalisation we'd report 12.5% when actually
// saturated, masking real overload.
func readEffectiveCPUCount() float64 {
	// cgroup v2: /sys/fs/cgroup/cpu.max contains "QUOTA PERIOD" (e.g. "200000 100000")
	// or "max PERIOD" when unlimited.
	if data, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		parts := strings.Fields(strings.TrimSpace(string(data)))
		if len(parts) == 2 && parts[0] != "max" {
			quota, qErr := strconv.ParseFloat(parts[0], 64)
			period, pErr := strconv.ParseFloat(parts[1], 64)
			if qErr == nil && pErr == nil && period > 0 && quota > 0 {
				return quota / period
			}
		}
	}

	// cgroup v1: separate quota + period files.
	if quotaBytes, err := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_quota_us"); err == nil {
		if periodBytes, err := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_period_us"); err == nil {
			quota, qErr := strconv.ParseFloat(strings.TrimSpace(string(quotaBytes)), 64)
			period, pErr := strconv.ParseFloat(strings.TrimSpace(string(periodBytes)), 64)
			// quota == -1 means "unlimited" in cgroup v1.
			if qErr == nil && pErr == nil && period > 0 && quota > 0 {
				return quota / period
			}
		}
	}

	// No quota set — container can use the whole host.
	return float64(runtime.NumCPU())
}
