package common

import "sync/atomic"

// PerformanceMonitorConfig 性能监控配置
type PerformanceMonitorConfig struct {
	Enabled         bool
	CPUThreshold    int
	MemoryThreshold int
	DiskThreshold   int
}

// RelayIngressLimitConfig controls the application-level guard in front of
// model relay routes. Nginx may still enforce a higher, host-level hard
// ceiling; the effective limit is whichever layer is stricter.
type RelayIngressLimitConfig struct {
	Enabled            bool
	RatePerSecond      int
	Burst              int
	MaxConcurrentPerIP int
	// UserConcurrencyEnabled enforces a unified per-user in-flight concurrency
	// limit across sync and detached async relay executions after TokenAuth.
	UserConcurrencyEnabled      bool
	DefaultMaxConcurrentPerUser int
	// Safety-net global ceilings editable from admin Performance Settings.
	ManagedImageAsyncConcurrency int
	ImageReceiptSpoolSlots       int
	VideoInflightGlobalLimit     int
	VideoInflightPerUserLimit    int
	MediaLimitEnabled            bool
	MediaSoftImages              int
	MediaHardImages              int
	MediaSoftSizeMB              int
	MediaHardSizeMB              int
	MediaInflightMB              int
	// GlobalConcurrencyShadowLimit is an observe-only global in-flight cap.
	// Zero disables the shadow. A positive value never rejects traffic.
	GlobalConcurrencyShadowLimit int
}

var performanceMonitorConfig atomic.Value
var relayIngressLimitConfig atomic.Value

func init() {
	// 初始化默认配置
	performanceMonitorConfig.Store(PerformanceMonitorConfig{
		Enabled:         true,
		CPUThreshold:    90,
		MemoryThreshold: 90,
		DiskThreshold:   90,
	})
	relayIngressLimitConfig.Store(RelayIngressLimitConfig{
		Enabled:                      true,
		RatePerSecond:                200,
		Burst:                        600,
		MaxConcurrentPerIP:           1000,
		UserConcurrencyEnabled:       true,
		DefaultMaxConcurrentPerUser:  50,
		ManagedImageAsyncConcurrency: 500,
		ImageReceiptSpoolSlots:       500,
		VideoInflightGlobalLimit:     300,
		VideoInflightPerUserLimit:    0,
		MediaLimitEnabled:            true,
		MediaSoftImages:              32,
		MediaHardImages:              64,
		MediaSoftSizeMB:              48,
		MediaHardSizeMB:              96,
		MediaInflightMB:              192,
		GlobalConcurrencyShadowLimit: 0,
	})
}

// GetPerformanceMonitorConfig 获取性能监控配置
func GetPerformanceMonitorConfig() PerformanceMonitorConfig {
	return performanceMonitorConfig.Load().(PerformanceMonitorConfig)
}

// SetPerformanceMonitorConfig 设置性能监控配置
func SetPerformanceMonitorConfig(config PerformanceMonitorConfig) {
	performanceMonitorConfig.Store(config)
}

// GetRelayIngressLimitConfig returns an immutable runtime snapshot.
func GetRelayIngressLimitConfig() RelayIngressLimitConfig {
	return relayIngressLimitConfig.Load().(RelayIngressLimitConfig)
}

// SetRelayIngressLimitConfig atomically replaces the runtime snapshot.
func SetRelayIngressLimitConfig(config RelayIngressLimitConfig) {
	relayIngressLimitConfig.Store(config)
}
