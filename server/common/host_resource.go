package common

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// HostResourceStats is a non-sensitive snapshot of process, cgroup, and host
// memory pressure. All fields are optional; readers must tolerate zeros.
type HostResourceStats struct {
	Readable              bool     `json:"readable"`
	ProcessRSSBytes       uint64   `json:"process_rss_bytes"`
	ProcessSwapBytes      uint64   `json:"process_swap_bytes"`
	CgroupCurrentBytes    uint64   `json:"cgroup_current_bytes,omitempty"`
	CgroupPeakBytes       uint64   `json:"cgroup_peak_bytes,omitempty"`
	CgroupMaxBytes        uint64   `json:"cgroup_max_bytes,omitempty"`
	CgroupMaxUnlimited    bool     `json:"cgroup_max_unlimited,omitempty"`
	HostMemAvailableBytes uint64   `json:"host_mem_available_bytes,omitempty"`
	HostSwapUsedBytes     uint64   `json:"host_swap_used_bytes,omitempty"`
	HostSwapTotalBytes    uint64   `json:"host_swap_total_bytes,omitempty"`
	MemoryPSIAvg10        *float64 `json:"memory_psi_avg10,omitempty"`
	MemoryPSIAvg60        *float64 `json:"memory_psi_avg60,omitempty"`
	IOPSIAvg10            *float64 `json:"io_psi_avg10,omitempty"`
	IOPSIAvg60            *float64 `json:"io_psi_avg60,omitempty"`
}

type hostResourcePaths struct {
	selfStatus     string
	selfCgroup     string
	meminfo        string
	memoryPressure string
	ioPressure     string
	sysfsRoot      string
}

var defaultHostResourcePaths = hostResourcePaths{
	selfStatus:     "/proc/self/status",
	selfCgroup:     "/proc/self/cgroup",
	meminfo:        "/proc/meminfo",
	memoryPressure: "/proc/pressure/memory",
	ioPressure:     "/proc/pressure/io",
	sysfsRoot:      "/sys/fs/cgroup",
}

// CollectHostResourceStats reads Linux proc/sysfs when present. On macOS or
// any unreadable layout it returns Readable=false without failing the caller.
func CollectHostResourceStats() HostResourceStats {
	return collectHostResourceStats(defaultHostResourcePaths)
}

func collectHostResourceStats(paths hostResourcePaths) HostResourceStats {
	var stats HostResourceStats
	if rss, swap, ok := readProcStatusMemory(paths.selfStatus); ok {
		stats.ProcessRSSBytes = rss
		stats.ProcessSwapBytes = swap
		stats.Readable = true
	}
	if available, swapTotal, swapFree, ok := readMeminfo(paths.meminfo); ok {
		stats.HostMemAvailableBytes = available
		stats.HostSwapTotalBytes = swapTotal
		if swapTotal >= swapFree {
			stats.HostSwapUsedBytes = swapTotal - swapFree
		}
		stats.Readable = true
	}
	if current, peak, maxBytes, unlimited, ok := readCgroupMemory(paths.selfCgroup, paths.sysfsRoot); ok {
		stats.CgroupCurrentBytes = current
		stats.CgroupPeakBytes = peak
		stats.CgroupMaxUnlimited = unlimited
		if !unlimited {
			stats.CgroupMaxBytes = maxBytes
		}
		stats.Readable = true
	}
	if avg10, avg60, ok := readPSIAverages(paths.memoryPressure); ok {
		stats.MemoryPSIAvg10 = &avg10
		stats.MemoryPSIAvg60 = &avg60
		stats.Readable = true
	}
	if avg10, avg60, ok := readPSIAverages(paths.ioPressure); ok {
		stats.IOPSIAvg10 = &avg10
		stats.IOPSIAvg60 = &avg60
		stats.Readable = true
	}
	return stats
}

func readProcStatusMemory(path string) (rssBytes, swapBytes uint64, ok bool) {
	file, err := os.Open(path) // #nosec G304 -- path is an internal fixed proc path or a test-only fixture supplied to an unexported reader.
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var rssKB, swapKB uint64
	var sawRSS, sawSwap bool
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			rssKB, sawRSS = parseKBField(line)
		case strings.HasPrefix(line, "VmSwap:"):
			swapKB, sawSwap = parseKBField(line)
		}
	}
	if err := scanner.Err(); err != nil || !sawRSS {
		return 0, 0, false
	}
	_ = sawSwap
	return rssKB * 1024, swapKB * 1024, true
}

func parseKBField(line string) (uint64, bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, false
	}
	value, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func readMeminfo(path string) (available, swapTotal, swapFree uint64, ok bool) {
	file, err := os.Open(path) // #nosec G304 -- path is an internal fixed proc path or a test-only fixture supplied to an unexported reader.
	if err != nil {
		return 0, 0, 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var sawAvailable bool
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "MemAvailable:"):
			available, sawAvailable = parseKBField(line)
		case strings.HasPrefix(line, "SwapTotal:"):
			swapTotal, _ = parseKBField(line)
		case strings.HasPrefix(line, "SwapFree:"):
			swapFree, _ = parseKBField(line)
		}
	}
	if err := scanner.Err(); err != nil || !sawAvailable {
		return 0, 0, 0, false
	}
	return available * 1024, swapTotal * 1024, swapFree * 1024, true
}

func readCgroupMemory(cgroupPath, sysfsRoot string) (current, peak, maxBytes uint64, unlimited, ok bool) {
	relative, found := cgroupV2Path(cgroupPath)
	if !found {
		return 0, 0, 0, false, false
	}
	dir := strings.TrimSuffix(sysfsRoot, "/") + relative
	current, okCurrent := readCgroupUint(dir + "/memory.current")
	if !okCurrent {
		return 0, 0, 0, false, false
	}
	peak, _ = readCgroupUint(dir + "/memory.peak")
	maxRaw, err := os.ReadFile(dir + "/memory.max") // #nosec G304 -- dir is derived from the kernel-owned cgroup v2 membership file under the fixed cgroup root.
	if err == nil {
		trimmed := strings.TrimSpace(string(maxRaw))
		if trimmed == "max" {
			unlimited = true
		} else if parsed, parseErr := strconv.ParseUint(trimmed, 10, 64); parseErr == nil {
			maxBytes = parsed
		}
	}
	return current, peak, maxBytes, unlimited, true
}

func cgroupV2Path(path string) (string, bool) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is the fixed process cgroup file or a test-only fixture supplied to an unexported reader.
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) == 3 && parts[0] == "0" && parts[1] == "" {
			rel := parts[2]
			if !strings.HasPrefix(rel, "/") {
				rel = "/" + rel
			}
			return rel, true
		}
	}
	return "", false
}

func readCgroupUint(path string) (uint64, bool) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is a fixed cgroup metric assembled from kernel-owned membership data or a test fixture.
	if err != nil {
		return 0, false
	}
	trimmed := strings.TrimSpace(string(data))
	value, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func readPSIAverages(path string) (avg10, avg60 float64, ok bool) {
	file, err := os.Open(path) // #nosec G304 -- path is an internal fixed PSI path or a test-only fixture supplied to an unexported reader.
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "full ") {
			continue
		}
		avg10, ok10 := psiField(line, "avg10=")
		avg60, ok60 := psiField(line, "avg60=")
		if ok10 && ok60 {
			return avg10, avg60, true
		}
	}
	return 0, 0, false
}

func psiField(line, prefix string) (float64, bool) {
	for _, field := range strings.Fields(line) {
		if strings.HasPrefix(field, prefix) {
			value, err := strconv.ParseFloat(strings.TrimPrefix(field, prefix), 64)
			if err != nil {
				return 0, false
			}
			return value, true
		}
	}
	return 0, false
}
