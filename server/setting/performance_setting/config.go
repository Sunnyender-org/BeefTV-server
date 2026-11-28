package performance_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	MaxRelayIngressRatePerSecond    = 10_000
	MaxRelayIngressBurst            = 50_000
	MaxRelayIngressConcurrentPerIP  = 10_000
	MaxRelayMediaImages             = 10_000
	MaxRelayMediaSizeMB             = 32_768
	MaxRelayMediaInflightMB         = 65_536
	MaxRelayGlobalConcurrencyShadow = 1_000_000
)

// PerformanceSetting 性能设置配置
type PerformanceSetting struct {
	// DiskCacheEnabled 是否启用磁盘缓存（磁盘换内存）
	DiskCacheEnabled bool `json:"disk_cache_enabled"`
	// DiskCacheThresholdMB 触发磁盘缓存的请求体大小阈值（MB）
	DiskCacheThresholdMB int `json:"disk_cache_threshold_mb"`
	// DiskCacheMaxSizeMB 磁盘缓存最大总大小（MB）
	DiskCacheMaxSizeMB int `json:"disk_cache_max_size_mb"`
	// DiskCachePath 磁盘缓存目录
	DiskCachePath string `json:"disk_cache_path"`

	// RelayIngressLimitEnabled enables the app-level relay API IP guard.
	RelayIngressLimitEnabled bool `json:"relay_ingress_limit_enabled"`
	// RelayIngressRatePerSecond is the sustained token refill rate per IP.
	RelayIngressRatePerSecond int `json:"relay_ingress_rate_per_second"`
	// RelayIngressBurst is the immediate token-bucket capacity per IP.
	RelayIngressBurst int `json:"relay_ingress_burst"`
	// RelayIngressMaxConcurrentPerIP caps active relay requests per IP.
	RelayIngressMaxConcurrentPerIP int `json:"relay_ingress_max_concurrent_per_ip"`
	// RelayMediaLimitEnabled enables per-request media context protection.
	RelayMediaLimitEnabled bool `json:"relay_media_limit_enabled"`
	// RelayMediaSoftImageLimit recommends starting a new conversation.
	RelayMediaSoftImageLimit int `json:"relay_media_soft_image_limit"`
	// RelayMediaHardImageLimit rejects oversized image histories before billing.
	RelayMediaHardImageLimit int `json:"relay_media_hard_image_limit"`
	// RelayMediaSoftSizeMB recommends a new conversation based on inline media size.
	RelayMediaSoftSizeMB int `json:"relay_media_soft_size_mb"`
	// RelayMediaHardSizeMB rejects oversized inline media before decoding.
	RelayMediaHardSizeMB int `json:"relay_media_hard_size_mb"`
	// RelayMediaMaxInflightMB caps inline media held by active requests in one process.
	RelayMediaMaxInflightMB int `json:"relay_media_max_inflight_mb"`
	// RelayGlobalConcurrencyShadowLimit observes cross-instance in-flight
	// relay requests. Zero disables it. A positive value never rejects.
	RelayGlobalConcurrencyShadowLimit int `json:"relay_global_concurrency_shadow_limit"`

	// MonitorEnabled 是否启用性能监控
	MonitorEnabled bool `json:"monitor_enabled"`
	// MonitorCPUThreshold CPU 使用率阈值（%）
	MonitorCPUThreshold int `json:"monitor_cpu_threshold"`
	// MonitorMemoryThreshold 内存使用率阈值（%）
	MonitorMemoryThreshold int `json:"monitor_memory_threshold"`
	// MonitorDiskThreshold 磁盘使用率阈值（%）
	MonitorDiskThreshold int `json:"monitor_disk_threshold"`
}

// 默认配置
var performanceSetting = PerformanceSetting{
	DiskCacheEnabled:     false,
	DiskCacheThresholdMB: 10,   // 超过 10MB 使用磁盘缓存
	DiskCacheMaxSizeMB:   1024, // 最大 1GB 磁盘缓存
	DiskCachePath:        "",   // 空表示使用系统临时目录

	RelayIngressLimitEnabled:          true,
	RelayIngressRatePerSecond:         60,
	RelayIngressBurst:                 180,
	RelayIngressMaxConcurrentPerIP:    100,
	RelayMediaLimitEnabled:            true,
	RelayMediaSoftImageLimit:          32,
	RelayMediaHardImageLimit:          64,
	RelayMediaSoftSizeMB:              48,
	RelayMediaHardSizeMB:              96,
	RelayMediaMaxInflightMB:           192,
	RelayGlobalConcurrencyShadowLimit: 0,

	MonitorEnabled:         true,
	MonitorCPUThreshold:    90,
	MonitorMemoryThreshold: 90,
	MonitorDiskThreshold:   95,
}

func init() {
	// 注册到全局配置管理器
	config.GlobalConfig.Register("performance_setting", &performanceSetting)
	// 同步初始配置到 common 包
	syncToCommon()
}

// syncToCommon 将配置同步到 common 包
func syncToCommon() {
	common.SetDiskCacheConfig(common.DiskCacheConfig{
		Enabled:     performanceSetting.DiskCacheEnabled,
		ThresholdMB: performanceSetting.DiskCacheThresholdMB,
		MaxSizeMB:   performanceSetting.DiskCacheMaxSizeMB,
		Path:        performanceSetting.DiskCachePath,
	})

	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{
		Enabled:         performanceSetting.MonitorEnabled,
		CPUThreshold:    performanceSetting.MonitorCPUThreshold,
		MemoryThreshold: performanceSetting.MonitorMemoryThreshold,
		DiskThreshold:   performanceSetting.MonitorDiskThreshold,
	})

	common.SetRelayIngressLimitConfig(common.RelayIngressLimitConfig{
		Enabled:                      performanceSetting.RelayIngressLimitEnabled,
		RatePerSecond:                performanceSetting.RelayIngressRatePerSecond,
		Burst:                        performanceSetting.RelayIngressBurst,
		MaxConcurrentPerIP:           performanceSetting.RelayIngressMaxConcurrentPerIP,
		MediaLimitEnabled:            performanceSetting.RelayMediaLimitEnabled,
		MediaSoftImages:              performanceSetting.RelayMediaSoftImageLimit,
		MediaHardImages:              performanceSetting.RelayMediaHardImageLimit,
		MediaSoftSizeMB:              performanceSetting.RelayMediaSoftSizeMB,
		MediaHardSizeMB:              performanceSetting.RelayMediaHardSizeMB,
		MediaInflightMB:              performanceSetting.RelayMediaMaxInflightMB,
		GlobalConcurrencyShadowLimit: performanceSetting.RelayGlobalConcurrencyShadowLimit,
	})
}

// GetPerformanceSetting 获取性能设置
func GetPerformanceSetting() *PerformanceSetting {
	return &performanceSetting
}

// UpdateAndSync 更新配置并同步到 common 包
// 当配置从数据库加载后，需要调用此函数同步
func UpdateAndSync() {
	syncToCommon()
}

// GetCacheStats 获取缓存统计信息（代理到 common 包）
func GetCacheStats() common.DiskCacheStats {
	return common.GetDiskCacheStats()
}

// ResetStats 重置统计信息
func ResetStats() {
	common.ResetDiskCacheStats()
}
