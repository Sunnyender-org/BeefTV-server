package doubao

import (
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSeedanceCanonicalFieldsAndAuthorizedModelReachWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	twoFive := seedance25Spec()
	saveSeedanceCatalog(t, twoFive)

	got, factor := seedanceRecordedSubmit(t, map[string]any{
		"model": twoFive.ID, "prompt": "A rotating cube", "duration": -1,
		"ratio": "adaptive", "omni_reference_task_type": "edit",
		"generate_audio": false, "return_last_frame": true, "execution_expires_after": 3600,
		"metadata": map[string]any{
			"duration": "bad", "omni_reference_task_type": "reference", "ratio": "16:9",
			"generate_audio": true, "return_last_frame": false, "execution_expires_after": 7200,
		},
		"content": []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/clip.mp4"}, "role": "reference_video"}},
	}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.Equal(t, "edit", got.OmniReferenceTaskType)
	require.Equal(t, "adaptive", got.Ratio)
	require.EqualValues(t, -1, *got.Duration)
	require.NotNil(t, got.GenerateAudio)
	require.Equal(t, false, bool(*got.GenerateAudio))
	require.NotNil(t, got.ReturnLastFrame)
	require.Equal(t, true, bool(*got.ReturnLastFrame))
	require.NotNil(t, got.ExecutionExpiresAfter)
	require.EqualValues(t, 3600, *got.ExecutionExpiresAfter)
	require.InDelta(t, twoFive.Pricing.Rates["720p"].Input, twoFive.Pricing.BaseTokenPrice()*factor, 1e-9)

	c, info, a := seedanceClient(t, map[string]any{"model": twoFive.ID, "prompt": "cube", "duration": 4, "metadata": map[string]any{"model": "seedance-2.0-mini"}}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	taskErr := a.ValidateRequestAndSetAction(c, info)
	require.NotNil(t, taskErr)
	require.Contains(t, taskErr.Message, "metadata.model")
}

func TestSeedanceWebSearchIsTextOnlyAndDoesNotAddCustomerFee(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	twoFive := seedance25Spec()
	saveSeedanceCatalog(t, twoFive)
	plain, plainFactor := seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "Today's weather as a sky timelapse.", "duration": 5}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	got, factor := seedanceRecordedSubmit(t, map[string]any{
		"model": twoFive.ID, "prompt": "Today's weather as a sky timelapse.", "duration": 5,
		"metadata": map[string]any{"tools": []any{map[string]any{"type": "web_search"}}, "draft": false, "service_tier": "default"},
	}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.Equal(t, "web_search", got.Tools[0].Type)
	require.InDelta(t, plainFactor, factor, 1e-12)
	require.InDelta(t, twoFive.Pricing.Rates["720p"].Output, twoFive.Pricing.BaseTokenPrice()*factor, 1e-9)
	require.Equal(t, plain.Resolution, got.Resolution)

	c, info, a := seedanceClient(t, map[string]any{
		"model": twoFive.ID, "prompt": "cube", "duration": 4,
		"content":  []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/a.png"}, "role": "reference_image"}},
		"metadata": map[string]any{"tools": []any{map[string]any{"type": "web_search"}}},
	}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
	c, info, a = seedanceClient(t, map[string]any{
		"model": twoFive.ID, "prompt": "cube", "duration": 4,
		"metadata": map[string]any{"tools": []any{map[string]any{"type": "browser"}}},
	}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
}

func TestSeedanceMappedModelIgnoresMetadataModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	two := seedance20Spec()
	saveSeedanceCatalog(t, two)
	c, info, a := seedanceClient(t, map[string]any{
		"model": "seedance-2.0", "prompt": "cube", "duration": 4,
		"metadata": map[string]any{"model": "seedance-2.5-self-developed"},
	}, &relaycommon.RelayInfo{
		OriginModelName: "seedance-2.0", UsingGroup: "seedance",
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: two.ID, IsModelMapped: true},
	})
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
}

func TestSeedanceMiniMetadataModelIsRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	previousBook := ratio_setting.WorkBuddyCNYPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(old))
		require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(previousBook))
	})
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	require.NoError(t, ratio_setting.UpdateWorkBuddyCNYPricebookByJSONString(`{"seedance-2.0-mini":{"input_cny":23.7349,"output_cny":23.7349,"cache_read_cny":0,"cache_write_cny":0}}`))
	got, _ := seedanceRecordedSubmit(t, map[string]any{"model": "seedance-2.0-mini", "prompt": "cube", "duration": 4}, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini", UsingGroup: "workbuddy"})
	require.Equal(t, "seedance-2.0-mini", got.Model)
	c, info, a := seedanceClient(t, map[string]any{"model": "seedance-2.0-mini", "prompt": "cube", "duration": 4, "metadata": map[string]any{"model": "seedance-2.5-self-developed"}}, &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini", UsingGroup: "workbuddy"})
	require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
}
