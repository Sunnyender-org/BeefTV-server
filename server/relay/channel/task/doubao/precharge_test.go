package doubao

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestSeedancePrechargeUsesEffectivePayloadAndFrozenSellPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := seedance25Spec()
	spec.ID = "seedance-2.5"
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 61, Input: 36}, "1080p": {Output: 78, Input: 46}}
	saveSeedanceCatalog(t, spec)
	for _, tc := range []struct {
		name  string
		body  map[string]any
		group float64
		want  int
	}{
		{"incident", map[string]any{"duration": 30, "resolution": "1080p", "ratio": "16:9"}, 1, 59788053},
		{"short", map[string]any{"seconds": "5", "duration": 30, "resolution": "1080p", "ratio": "16:9"}, 1, 10033803},
		{"group", map[string]any{"duration": 30, "resolution": "1080p", "ratio": "16:9"}, 0.5, 29894027},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.body["model"] = spec.ID
			tc.body["prompt"] = "cube"
			c, info, a := seedanceClient(t, tc.body, &relaycommon.RelayInfo{OriginModelName: spec.ID, UsingGroup: "seedance"})
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			info.PriceData = types.PriceData{ModelRatio: 39, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: tc.group}, Quota: 9750000}
			for k, v := range a.EstimateBilling(c, info) {
				info.PriceData.AddOtherRatio(k, v)
			}
			before := info.PriceData.ToSetting()
			q, err := a.EstimatePreConsumedQuota(c, info)
			require.NoError(t, err)
			require.Equal(t, tc.want, q)
			require.Equal(t, before, info.PriceData.ToSetting())
			require.Empty(t, info.PriceData.OtherRatios, "reservation must not multiply settlement")
		})
	}
}

func TestSeedanceReservationUnknownsAndReferenceLimits(t *testing.T) {
	d := dto.IntValue(30)
	b := requestPayload{Duration: &d, Resolution: "1080p", Ratio: "16:9"}
	s := seedance25Spec()
	base, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Equal(t, 1533027, base)
	b.Duration = nil
	auto, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Equal(t, base, auto)
	b.Content = []ContentItem{{Type: "audio_url", AudioURL: &MediaURL{URL: "asset://audio"}}}
	audio, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Equal(t, base, audio)
	b.Content = []ContentItem{{Type: "video_url", VideoURL: &MediaURL{URL: "asset://video"}}}
	video, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Greater(t, video, base)
	b.Content = append(b.Content, b.Content[0])
	multi, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Equal(t, video, multi, "aggregate limit must be counted once")
	b.Content = nil
	b.Ratio = "adaptive"
	adaptive, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.GreaterOrEqual(t, adaptive, base)
	b.Resolution = "720p"
	low, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Less(t, low, base)
	b.Resolution = "4k"
	high, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Greater(t, high, base)
	b.Resolution = "2k"
	twoK, err := seedanceReservationTokens(&b, s, s.ID, nil)
	require.NoError(t, err)
	require.Equal(t, high, twoK)
	b.Resolution = "8k"
	_, err = seedanceReservationTokens(&b, s, s.ID, nil)
	require.Error(t, err)
}

func TestSeedancePrechargeLeavesPerCallAndUnrelatedModelsAlone(t *testing.T) {
	c, info, a := seedanceClient(t, map[string]any{"model": "old-video", "prompt": "cube"}, &relaycommon.RelayInfo{OriginModelName: "old-video"})
	info.PriceData = types.PriceData{UsePrice: true, Quota: 123}
	q, err := a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	require.Equal(t, 123, q)
	info.PriceData.UsePrice = false
	q, err = a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	require.Equal(t, 123, q)
}

func TestSeedanceReferenceTierAndLegacyAliasReservation(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := seedance25Spec()
	s.ID = "seedance-2.5"
	s.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 61, Input: 36}, "1080p": {Output: 78, Input: 46}}
	saveSeedanceCatalog(t, s)
	c, info, a := seedanceClient(t, map[string]any{"model": s.ID, "prompt": "cube", "duration": 30, "resolution": "1080p", "ratio": "16:9", "content": []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "asset://ref"}}}}, &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "seedance"})
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{ModelRatio: 39, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range a.EstimateBilling(c, info) {
		info.PriceData.AddOtherRatio(k, v)
	}
	require.InDelta(t, 46.0/78, info.PriceData.OtherRatios["video_token_tier"], 1e-12)
	q, err := a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	// 60s combined budget at the reference-video unit price, not CNY78/M.
	require.InDelta(t, 70470321, q, 1)
	require.Len(t, info.PriceData.OtherRatios, 1)
	info.PriceData.GroupRatioInfo.GroupRatio = 0
	q, err = a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	require.Zero(t, q)
	info.PriceData.GroupRatioInfo.GroupRatio = 1
	info.PriceData.ModelRatio = 1e20
	_, err = a.EstimatePreConsumedQuota(c, info)
	require.Error(t, err, "never clamp a large reservation and allow underfunded dispatch")

	c, info, a = seedanceClient(t, map[string]any{"model": "alias", "prompt": "cube", "duration": 15, "resolution": "720p", "ratio": "16:9"}, &relaycommon.RelayInfo{OriginModelName: "alias", UsingGroup: "global", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "doubao-seedance-2-0-fast-260128", IsModelMapped: true}})
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	info.PriceData = types.PriceData{ModelRatio: 10, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.8}}
	q, err = a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	require.Equal(t, 2729160, q, "legacy USD/group pricing must retain its multiplier")
}

func TestSeedance25DraftToFinalPayloadAndPrecharge(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := seedance25Spec()
	s.ID = "seedance-2.5"
	s.Resolutions = []string{"720p", "1080p", "480p"}
	s.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: 46, Input: 28}, "720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}
	saveSeedanceCatalog(t, s)

	c, info, a := seedanceClient(t, map[string]any{
		"model":         s.ID,
		"resolution":    "1080p",
		"operation":     "draft_to_final",
		"draft_task_id": "task_draft123",
	}, &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "seedance"})
	c.Set("resolved_draft_task_id", "cgt-20261031-draft")
	c.Set("draft_origin_duration_seconds", 5)

	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	req, err := relaycommon.GetTaskRequest(c)
	require.NoError(t, err)
	body, err := a.convertToRequestPayload(c, info, &req)
	require.NoError(t, err)
	require.Equal(t, "cgt-20261031-draft", body.DraftTaskID)
	require.Len(t, body.Content, 1)
	require.Equal(t, "draft_task", body.Content[0].Type)
	require.NotNil(t, body.Content[0].DraftTask)
	require.Equal(t, "cgt-20261031-draft", body.Content[0].DraftTask.ID)
	require.Nil(t, body.Duration)
	require.Empty(t, body.Ratio)
	require.Nil(t, body.Draft)

	info.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}, Quota: 5750000}
	for k, v := range a.EstimateBilling(c, info) {
		info.PriceData.AddOtherRatio(k, v)
	}
	q5, err := a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	c.Set("draft_origin_duration_seconds", 0)
	q30, err := a.EstimatePreConsumedQuota(c, info)
	require.NoError(t, err)
	require.Less(t, q5, q30, "resolved 5s draft task must reserve for 5s instead of 30s max")
}

func TestSeedanceMeasuredReferenceMetadataAndEditReserve(t *testing.T) {
	t.Setenv("COS_OBJECT_BUCKET", "owned-1234567890")
	t.Setenv("COS_OBJECT_REGION", "ap-guangzhou")
	t.Setenv("REFERENCE_VALIDATOR_COS_HOST", "")
	managedClipURL := "https://owned-1234567890.cos.ap-guangzhou.myqcloud.com/transient/video/v1/cos-object/0123456789abcdef0123456789abcdef?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig"
	externalClipURL := "https://attacker.example.com/clip8s.mp4"

	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := seedance25Spec()
	s.ID = "seedance-2.5"
	s.Resolutions = []string{"720p", "1080p"}
	s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	s.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}
	saveSeedanceCatalog(t, s)

	// 1. Ark/BytePlus route reuses measured_reference_video_metadata for managed COS URLs.
	editPayload := map[string]any{
		"model":                    s.ID,
		"prompt":                   "edit video",
		"resolution":               "720p",
		"ratio":                    "adaptive",
		"omni_reference_task_type": "edit",
		"content": []any{
			map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": managedClipURL}},
		},
	}
	cMeasured, infoMeasured, aMeasured := seedanceClient(t, editPayload, &relaycommon.RelayInfo{
		OriginModelName: s.ID,
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVolcEngine},
	})
	cMeasured.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		managedClipURL: {DurationSeconds: 8.0},
	})
	require.Nil(t, aMeasured.ValidateRequestAndSetAction(cMeasured, infoMeasured))
	infoMeasured.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range aMeasured.EstimateBilling(cMeasured, infoMeasured) {
		infoMeasured.PriceData.AddOtherRatio(k, v)
	}
	qMeasured, err := aMeasured.EstimatePreConsumedQuota(cMeasured, infoMeasured)
	require.NoError(t, err)

	// Without measured cache, falls back to worst-case 30s output + 30s input = 60s.
	cUnmeasured, infoUnmeasured, aUnmeasured := seedanceClient(t, editPayload, &relaycommon.RelayInfo{
		OriginModelName: s.ID,
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVolcEngine},
	})
	require.Nil(t, aUnmeasured.ValidateRequestAndSetAction(cUnmeasured, infoUnmeasured))
	infoUnmeasured.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range aUnmeasured.EstimateBilling(cUnmeasured, infoUnmeasured) {
		infoUnmeasured.PriceData.AddOtherRatio(k, v)
	}
	qUnmeasured, err := aUnmeasured.EstimatePreConsumedQuota(cUnmeasured, infoUnmeasured)
	require.NoError(t, err)
	// Measured 8s edit reserves ~17s (9s out + 8s in) vs 60s unmeasured (< 35% of worst-case).
	require.Less(t, qMeasured*3, qUnmeasured)

	// 1b. External client-controlled URL must NOT tighten reservations even if cached (TOCTOU guard).
	extPayload := map[string]any{
		"model":                    s.ID,
		"prompt":                   "edit video",
		"resolution":               "720p",
		"ratio":                    "adaptive",
		"omni_reference_task_type": "edit",
		"content": []any{
			map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": externalClipURL}},
		},
	}
	cExternal, infoExternal, aExternal := seedanceClient(t, extPayload, &relaycommon.RelayInfo{
		OriginModelName: s.ID,
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVolcEngine},
	})
	cExternal.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		externalClipURL: {DurationSeconds: 4.0},
	})
	require.Nil(t, aExternal.ValidateRequestAndSetAction(cExternal, infoExternal))
	infoExternal.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range aExternal.EstimateBilling(cExternal, infoExternal) {
		infoExternal.PriceData.AddOtherRatio(k, v)
	}
	qExternal, err := aExternal.EstimatePreConsumedQuota(cExternal, infoExternal)
	require.NoError(t, err)
	require.Equal(t, qUnmeasured, qExternal, "mutable external URL must keep conservative ceiling")

	// 2. Opaque asset:// reference cannot be measured from cache and falls back to conservative cap.
	opaquePayload := map[string]any{
		"model":                    s.ID,
		"prompt":                   "edit video",
		"resolution":               "720p",
		"ratio":                    "adaptive",
		"omni_reference_task_type": "edit",
		"content": []any{
			map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "asset://opaque"}},
		},
	}
	cOpaque, infoOpaque, aOpaque := seedanceClient(t, opaquePayload, &relaycommon.RelayInfo{
		OriginModelName: s.ID,
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVolcEngine},
	})
	cOpaque.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		"https://example.com/other.mp4": {DurationSeconds: 8.0},
	})
	require.Nil(t, aOpaque.ValidateRequestAndSetAction(cOpaque, infoOpaque))
	infoOpaque.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range aOpaque.EstimateBilling(cOpaque, infoOpaque) {
		infoOpaque.PriceData.AddOtherRatio(k, v)
	}
	qOpaque, err := aOpaque.EstimatePreConsumedQuota(cOpaque, infoOpaque)
	require.NoError(t, err)
	require.Equal(t, qUnmeasured, qOpaque)

	// 3. WAND enterprise channel must NOT bypass wand_video_billing via measured_reference_video_metadata.
	cWand, infoWand, aWand := seedanceClient(t, editPayload, &relaycommon.RelayInfo{
		OriginModelName: s.ID,
		UsingGroup:      "seedance",
		WalletMarket:    model.WalletMarketEnterprise,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent},
	})
	cWand.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{
		managedClipURL: {DurationSeconds: 8.0},
	})
	require.Nil(t, aWand.ValidateRequestAndSetAction(cWand, infoWand))
	infoWand.PriceData = types.PriceData{ModelRatio: 23, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	for k, v := range aWand.EstimateBilling(cWand, infoWand) {
		infoWand.PriceData.AddOtherRatio(k, v)
	}
	qWandNoSnapshot, err := aWand.EstimatePreConsumedQuota(cWand, infoWand)
	require.NoError(t, err)
	require.Equal(t, qUnmeasured, qWandNoSnapshot, "WAND must only trust wand_video_billing snapshot")

	// 4. Direct seedanceReservationTokens check for edit mode with measured reference seconds (applies to WAND & Ark).
	editBody := &requestPayload{
		Resolution:            "720p",
		Ratio:                 "16:9",
		OmniReferenceTaskType: "edit",
		Content:               []ContentItem{{Type: "video_url", VideoURL: &MediaURL{URL: "https://example.com/clip8s.mp4"}}},
	}
	measured8 := 8.0
	tokEditMeasured, err := seedanceReservationTokens(editBody, s, s.ID, &measured8)
	require.NoError(t, err)
	tokEditUnmeasured, err := seedanceReservationTokens(editBody, s, s.ID, nil)
	require.NoError(t, err)
	require.Less(t, tokEditMeasured*3, tokEditUnmeasured)
}
