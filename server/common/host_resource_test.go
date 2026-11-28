package common

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectHostResourceStatsFromFixture(t *testing.T) {
	root := t.TempDir()
	proc := filepath.Join(root, "proc")
	self := filepath.Join(proc, "self")
	pressure := filepath.Join(proc, "pressure")
	cgroupDir := filepath.Join(root, "sys", "fs", "cgroup", "system.slice", "docker-test.scope")
	if err := os.MkdirAll(self, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pressure, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cgroupDir, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(self, "status"), "Name:\tnew-api\nVmRSS:\t  595532 kB\nVmSwap:\t    3084 kB\n")
	write(filepath.Join(self, "cgroup"), "0::/system.slice/docker-test.scope\n")
	write(filepath.Join(proc, "meminfo"), "MemAvailable:     648604 kB\nSwapTotal:       4194300 kB\nSwapFree:        2779592 kB\n")
	write(filepath.Join(pressure, "memory"), "some avg10=1.01 avg60=1.08 avg300=1.84 total=1\nfull avg10=0.07 avg60=0.37 avg300=1.25 total=1\n")
	write(filepath.Join(pressure, "io"), "some avg10=3.72 avg60=3.27 avg300=4.87 total=1\nfull avg10=2.20 avg60=1.86 avg300=3.31 total=1\n")
	write(filepath.Join(cgroupDir, "memory.current"), "439296000\n")
	write(filepath.Join(cgroupDir, "memory.peak"), "816435200\n")
	write(filepath.Join(cgroupDir, "memory.max"), "max\n")

	stats := collectHostResourceStats(hostResourcePaths{
		selfStatus:     filepath.Join(self, "status"),
		selfCgroup:     filepath.Join(self, "cgroup"),
		meminfo:        filepath.Join(proc, "meminfo"),
		memoryPressure: filepath.Join(pressure, "memory"),
		ioPressure:     filepath.Join(pressure, "io"),
		sysfsRoot:      filepath.Join(root, "sys", "fs", "cgroup"),
	})
	if !stats.Readable {
		t.Fatal("expected fixture stats to be readable")
	}
	if stats.ProcessRSSBytes != 595532*1024 {
		t.Fatalf("rss=%d", stats.ProcessRSSBytes)
	}
	if stats.ProcessSwapBytes != 3084*1024 {
		t.Fatalf("swap=%d", stats.ProcessSwapBytes)
	}
	if stats.HostMemAvailableBytes != 648604*1024 {
		t.Fatalf("available=%d", stats.HostMemAvailableBytes)
	}
	if stats.HostSwapUsedBytes != (4194300-2779592)*1024 {
		t.Fatalf("swap used=%d", stats.HostSwapUsedBytes)
	}
	if stats.CgroupCurrentBytes != 439296000 || stats.CgroupPeakBytes != 816435200 {
		t.Fatalf("cgroup current=%d peak=%d", stats.CgroupCurrentBytes, stats.CgroupPeakBytes)
	}
	if !stats.CgroupMaxUnlimited || stats.CgroupMaxBytes != 0 {
		t.Fatalf("unlimited=%v max=%d", stats.CgroupMaxUnlimited, stats.CgroupMaxBytes)
	}
	if stats.MemoryPSIAvg10 == nil || *stats.MemoryPSIAvg10 != 0.07 {
		t.Fatalf("memory psi=%v", stats.MemoryPSIAvg10)
	}
	if stats.IOPSIAvg10 == nil || *stats.IOPSIAvg10 != 2.20 {
		t.Fatalf("io psi=%v", stats.IOPSIAvg10)
	}
}

func TestCollectHostResourceStatsMissingProcIsGraceful(t *testing.T) {
	stats := collectHostResourceStats(hostResourcePaths{
		selfStatus:     filepath.Join(t.TempDir(), "missing-status"),
		selfCgroup:     filepath.Join(t.TempDir(), "missing-cgroup"),
		meminfo:        filepath.Join(t.TempDir(), "missing-meminfo"),
		memoryPressure: filepath.Join(t.TempDir(), "missing-memory"),
		ioPressure:     filepath.Join(t.TempDir(), "missing-io"),
		sysfsRoot:      filepath.Join(t.TempDir(), "sys"),
	})
	if stats.Readable {
		t.Fatal("missing proc should not be readable")
	}
	if stats.ProcessRSSBytes != 0 || stats.HostMemAvailableBytes != 0 {
		t.Fatalf("zeros expected: %+v", stats)
	}
}
