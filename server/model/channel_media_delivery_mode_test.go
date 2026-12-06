package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestChannelMediaDeliveryModeValidationAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		raw        string
		wantValid  bool
		wantMode   string
		wantDirect bool
	}{
		{raw: "", wantValid: true, wantMode: dto.MediaDeliveryModeCOS, wantDirect: false},
		{raw: "cos", wantValid: true, wantMode: dto.MediaDeliveryModeCOS, wantDirect: false},
		{raw: " COS ", wantValid: true, wantMode: dto.MediaDeliveryModeCOS, wantDirect: false},
		{raw: "direct", wantValid: true, wantMode: dto.MediaDeliveryModeDirect, wantDirect: true},
		{raw: " DIRECT ", wantValid: true, wantMode: dto.MediaDeliveryModeDirect, wantDirect: true},
		{raw: "origin", wantValid: false},
		{raw: "r2", wantValid: false},
	} {
		ch := &Channel{
			Type:    1,
			Setting: common.GetPointer(`{"media_delivery_mode":"` + tc.raw + `"}`),
		}
		err := ch.ValidateSettings()
		if !tc.wantValid {
			require.Error(t, err, "expected error for %q", tc.raw)
			continue
		}
		require.NoError(t, err, "expected valid for %q", tc.raw)
		settings := ch.GetSetting()
		require.Equal(t, tc.wantMode, settings.ResolveMediaDeliveryMode())
		require.Equal(t, tc.wantDirect, settings.UsesDirectMediaDelivery())
	}

	// Empty setting defaults to COS.
	ch := &Channel{Type: 1}
	require.NoError(t, ch.ValidateSettings())
	require.Equal(t, dto.MediaDeliveryModeCOS, ch.GetSetting().ResolveMediaDeliveryMode())
	require.False(t, ch.GetSetting().UsesDirectMediaDelivery())
}

func TestEnqueueVideoDeliveryFallsBackToManagedOnUnsafeChannelDirectURL(t *testing.T) {
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "true")
	videoFundingDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoDelivery{}))

	// Valid public HTTPS URL on channel-direct skips COS outbox.
	validTask := Task{
		TaskID:   "task_direct_valid",
		Platform: DoubaoVideoTaskPlatform(),
		Status:   TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			DirectVideoDelivery:          true,
			DirectVideoDeliveryByChannel: true,
			BillingState:                 TaskBillingSettled,
			ResultURL:                    "https://store.vod-qcloud.com/ok.mp4",
		},
	}
	require.NoError(t, DB.Create(&validTask).Error)
	require.NoError(t, enqueueVideoDelivery(DB, &validTask))
	require.True(t, validTask.PrivateData.DirectVideoDelivery)
	require.Empty(t, validTask.PrivateData.VideoDeliveryState)

	// Unsafe/credential-bearing URL on channel-direct falls back to managed COS delivery.
	unsafeTask := Task{
		TaskID:   "task_direct_unsafe",
		Platform: DoubaoVideoTaskPlatform(),
		Status:   TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			DirectVideoDelivery:          true,
			DirectVideoDeliveryByChannel: true,
			BillingState:                 TaskBillingSettled,
			Key:                          "sk-upstream-secret",
			ResultURL:                    "https://provider.example/video.mp4?token=sk-upstream-secret",
		},
	}
	require.NoError(t, DB.Create(&unsafeTask).Error)
	require.NoError(t, enqueueVideoDelivery(DB, &unsafeTask))
	require.False(t, unsafeTask.PrivateData.DirectVideoDelivery)
	require.False(t, unsafeTask.PrivateData.DirectVideoDeliveryByChannel)
	require.Equal(t, "pending", unsafeTask.PrivateData.VideoDeliveryState)

	var job VideoDelivery
	require.NoError(t, DB.First(&job, "task_id = ?", unsafeTask.ID).Error)
	require.Equal(t, "pending", job.State)
	require.Empty(t, job.SourceURL, "credential-bearing URL must never be sent to Worker")

	// Injected DirectVideoURLValidator (e.g. rejecting own COS buckets) triggers the same fallback.
	prevValidator := DirectVideoURLValidator
	DirectVideoURLValidator = func(raw string) bool {
		return raw != "https://owned-bucket.cos.ap-guangzhou.myqcloud.com/a.mp4"
	}
	t.Cleanup(func() { DirectVideoURLValidator = prevValidator })

	ownBucketTask := Task{
		TaskID:   "task_direct_own_bucket",
		Platform: DoubaoVideoTaskPlatform(),
		Status:   TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			DirectVideoDelivery:          true,
			DirectVideoDeliveryByChannel: true,
			BillingState:                 TaskBillingSettled,
			ResultURL:                    "https://owned-bucket.cos.ap-guangzhou.myqcloud.com/a.mp4",
		},
	}
	require.NoError(t, DB.Create(&ownBucketTask).Error)
	require.NoError(t, enqueueVideoDelivery(DB, &ownBucketTask))
	require.False(t, ownBucketTask.PrivateData.DirectVideoDelivery)
	require.Equal(t, "pending", ownBucketTask.PrivateData.VideoDeliveryState)

	// When managed outbox delivery is disabled, DirectVideoDelivery must NOT be cleared (prevents stranding compat tasks).
	t.Setenv("SEEDANCE_MANAGED_DELIVERY", "false")
	compatTask := Task{
		TaskID:   "task_direct_compat_no_outbox",
		Platform: DoubaoVideoTaskPlatform(),
		Status:   TaskStatusSuccess,
		PrivateData: TaskPrivateData{
			DirectVideoDelivery:          true,
			DirectVideoDeliveryByChannel: true,
			BillingState:                 TaskBillingSettled,
			ResultURL:                    "https://owned-bucket.cos.ap-guangzhou.myqcloud.com/a.mp4",
		},
	}
	require.NoError(t, DB.Create(&compatTask).Error)
	require.NoError(t, enqueueVideoDelivery(DB, &compatTask))
	require.True(t, compatTask.PrivateData.DirectVideoDelivery)
	require.Empty(t, compatTask.PrivateData.VideoDeliveryState)
}
