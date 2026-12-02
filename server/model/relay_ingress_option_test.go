package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateRelayIngressOptions(t *testing.T) {
	valid := map[string]string{
		"performance_setting.relay_ingress_limit_enabled":           "true",
		"performance_setting.relay_ingress_rate_per_second":         "60",
		"performance_setting.relay_ingress_burst":                   "180",
		"performance_setting.relay_ingress_max_concurrent_per_ip":   "500",
		"performance_setting.relay_user_concurrency_enabled":        "true",
		"performance_setting.relay_default_max_concurrent_per_user": "50",
		"performance_setting.managed_image_async_concurrency":       "500",
		"performance_setting.image_receipt_spool_slots":             "500",
		"performance_setting.video_inflight_global_limit":           "300",
		"performance_setting.video_inflight_per_user_limit":         "0",
		"performance_setting.relay_media_limit_enabled":             "true",
		"performance_setting.relay_media_soft_image_limit":          "32",
		"performance_setting.relay_media_hard_image_limit":          "64",
		"performance_setting.relay_media_soft_size_mb":              "48",
		"performance_setting.relay_media_hard_size_mb":              "96",
		"performance_setting.relay_media_max_inflight_mb":           "192",
		"performance_setting.relay_global_concurrency_shadow_limit": "0",
	}
	for key, value := range valid {
		require.NoError(t, validateOptionValue(key, value), "%s=%q", key, value)
	}
	for _, key := range []string{
		"performance_setting.relay_default_max_concurrent_per_user",
		"performance_setting.video_inflight_global_limit",
		"performance_setting.video_inflight_per_user_limit",
		"performance_setting.relay_media_soft_image_limit",
		"performance_setting.relay_media_hard_image_limit",
		"performance_setting.relay_media_soft_size_mb",
		"performance_setting.relay_media_hard_size_mb",
		"performance_setting.relay_media_max_inflight_mb",
	} {
		require.NoError(t, validateOptionValue(key, "0"), "%s=0", key)
	}
	require.NoError(t, validateOptionValue("performance_setting.relay_global_concurrency_shadow_limit", "128"))
	require.Error(t, validateOptionValue("performance_setting.relay_global_concurrency_shadow_limit", "1000001"))

	invalid := map[string]string{
		"performance_setting.relay_ingress_limit_enabled":           "yes",
		"performance_setting.relay_ingress_rate_per_second":         "0",
		"performance_setting.relay_ingress_burst":                   "50001",
		"performance_setting.relay_ingress_max_concurrent_per_ip":   "-1",
		"performance_setting.relay_user_concurrency_enabled":        "yes",
		"performance_setting.relay_default_max_concurrent_per_user": "-1",
		"performance_setting.managed_image_async_concurrency":       "0",
		"performance_setting.image_receipt_spool_slots":             "0",
		"performance_setting.video_inflight_global_limit":           "-1",
		"performance_setting.video_inflight_per_user_limit":         "10001",
		"performance_setting.relay_media_limit_enabled":             "yes",
		"performance_setting.relay_media_soft_image_limit":          "-1",
		"performance_setting.relay_media_hard_image_limit":          "10001",
		"performance_setting.relay_media_soft_size_mb":              "-1",
		"performance_setting.relay_media_hard_size_mb":              "32769",
		"performance_setting.relay_media_max_inflight_mb":           "65537",
		"performance_setting.relay_global_concurrency_shadow_limit": "-1",
	}
	for key, value := range invalid {
		require.Error(t, validateOptionValue(key, value), "%s=%q", key, value)
	}
}
