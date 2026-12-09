package performance_setting

import (
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	MaxRelayIngressRatePerSecond    = 10_000
	MaxRelayIngressBurst            = 50_000
	MaxRelayIngressConcurrentPerIP  = 10_000
	MaxRelayUserConcurrency         = 10_000
	MaxManagedImageAsyncConcurrency = 10_000
	MaxImageReceiptSpoolSlots       = 10_000
	MaxVideoInflightLimit           = 10_000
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
	// RelayUserConcurrencyEnabled enforces the unified per-user concurrency guard.
	RelayUserConcurrencyEnabled bool `json:"relay_user_concurrency_enabled"`
	// RelayDefaultMaxConcurrentPerUser is the default per-user in-flight relay cap (0 = unlimited).
	RelayDefaultMaxConcurrentPerUser int `json:"relay_default_max_concurrent_per_user"`
	// ManagedImageAsyncConcurrency caps global in-flight detached managed image executions.
	ManagedImageAsyncConcurrency int `json:"managed_image_async_concurrency"`
	// ImageReceiptSpoolSlots caps global pending durable image receipt spool slots.
	ImageReceiptSpoolSlots int `json:"image_receipt_spool_slots"`
	// VideoInflightGlobalLimit caps global in-flight async video/audio/upscale submissions (0 = unlimited).
	VideoInflightGlobalLimit int `json:"video_inflight_global_limit"`
	// VideoInflightPerUserLimit caps per-user in-flight async video/audio/upscale submissions (0 = unlimited).
	VideoInflightPerUserLimit int `json:"video_inflight_per_user_limit"`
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
	RelayIngressRatePerSecond:         200,
	RelayIngressBurst:                 600,
	RelayIngressMaxConcurrentPerIP:    1000,
	RelayUserConcurrencyEnabled:       true,
	RelayDefaultMaxConcurrentPerUser:  50,
	ManagedImageAsyncConcurrency:      500,
	ImageReceiptSpoolSlots:            500,
	VideoInflightGlobalLimit:          300,
	VideoInflightPerUserLimit:         0,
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

// ApplyEnvDefaults seeds runtime defaults from legacy environment variables after
// .env has been loaded and before database options override them.
func ApplyEnvDefaults() {
	if raw := strings.TrimSpace(os.Getenv("MEDIA_IMAGE_ASYNC_CONCURRENCY")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			if v < 1 {
				v = 1
			} else if v > MaxManagedImageAsyncConcurrency {
				v = MaxManagedImageAsyncConcurrency
			}
			performanceSetting.ManagedImageAsyncConcurrency = v
			if v > performanceSetting.ImageReceiptSpoolSlots {
				performanceSetting.ImageReceiptSpoolSlots = v
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("VIDEO_INFLIGHT_GLOBAL_LIMIT")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			if v < 0 {
				v = 0
			} else if v > MaxVideoInflightLimit {
				v = MaxVideoInflightLimit
			}
			performanceSetting.VideoInflightGlobalLimit = v
		}
	}
	if raw := strings.TrimSpace(os.Getenv("VIDEO_INFLIGHT_PER_USER")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			if v < 0 {
				v = 0
			} else if v > MaxVideoInflightLimit {
				v = MaxVideoInflightLimit
			}
			performanceSetting.VideoInflightPerUserLimit = v
		}
	}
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
		UserConcurrencyEnabled:       performanceSetting.RelayUserConcurrencyEnabled,
		DefaultMaxConcurrentPerUser:  performanceSetting.RelayDefaultMaxConcurrentPerUser,
		ManagedImageAsyncConcurrency: performanceSetting.ManagedImageAsyncConcurrency,
		ImageReceiptSpoolSlots:       performanceSetting.ImageReceiptSpoolSlots,
		VideoInflightGlobalLimit:     performanceSetting.VideoInflightGlobalLimit,
		VideoInflightPerUserLimit:    performanceSetting.VideoInflightPerUserLimit,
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
