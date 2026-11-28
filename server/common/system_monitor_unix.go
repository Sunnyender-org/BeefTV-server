//go:build !windows

package common

import (
	"os"

	"golang.org/x/sys/unix"
)

// GetDiskSpaceInfo 获取缓存目录所在磁盘的空间信息 (Unix/Linux/macOS)
func GetDiskSpaceInfo() DiskSpaceInfo {
	cachePath := GetDiskCachePath()
	if cachePath == "" {
		cachePath = os.TempDir()
	}
	return GetDiskSpaceInfoForPath(cachePath)
}

// GetDiskSpaceInfoForPath 返回指定目录所在文件系统的空间信息 (Unix/Linux/macOS)
func GetDiskSpaceInfoForPath(dir string) DiskSpaceInfo {
	if dir == "" {
		dir = os.TempDir()
	}

	info := DiskSpaceInfo{}

	var stat unix.Statfs_t
	err := unix.Statfs(dir, &stat)
	if err != nil {
		return info
	}

	// 计算磁盘空间。部分 Unix 平台的 Bsize 为有符号类型，先排除无效值再转换。
	if stat.Bsize <= 0 {
		return info
	}
	bsize := uint64(stat.Bsize) // #nosec G115 -- Statfs block size is checked positive above.
	info.Total = stat.Blocks * bsize
	info.Free = stat.Bavail * bsize
	if stat.Bfree < stat.Blocks {
		info.Used = (stat.Blocks - stat.Bfree) * bsize
	}

	if info.Total > 0 {
		info.UsedPercent = float64(info.Used) / float64(info.Total) * 100
	}

	return info
}
