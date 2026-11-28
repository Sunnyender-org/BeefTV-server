package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	taskhiggsfield "github.com/QuantumNous/new-api/relay/channel/task/higgsfield"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHiggsfieldMagi2ProjectsBeefTVCatalogCapabilitiesAndEnterprisePrice(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
	spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.6}

	require.True(t, model.IsBeefTVCatalogChannel(constant.ChannelTypeHiggsfield, "https://api.higgsfield.ai"))

	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)

	require.Equal(t, "MAGI-2", entry.DisplayName)
	require.NotEmpty(t, entry.VideoCapabilitiesVersion)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, entry.SupportedEndpointTypes)

	cap := entry.VideoCapabilities
	require.Equal(t, "1080p", cap["defaultResolution"])
	require.Equal(t, []string{"1080p"}, cap["resolutions"])
	require.Equal(t, "16:9", cap["defaultRatio"])
	require.Equal(t, []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, cap["ratios"])
	require.Equal(t, map[string]any{"selection": "range", "min": 4, "max": 30, "step": 1, "default": 5}, cap["duration"])
	require.Equal(t, map[string]any{"supported": true, "default": true}, cap["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, cap["watermark"])
	require.Equal(t, []string{"text_to_video", "image_to_video", "reference_to_video", "audio_to_video"}, cap["operations"])
	require.Equal(t, "text_to_video", cap["defaultOperation"])
	require.Equal(t, map[string]any{"seed": true}, cap["controls"])
	require.Equal(t, map[string]any{
		"image_to_video":     map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 0},
		"reference_to_video": map[string]any{"maxImages": 10, "maxVideos": 5, "maxAudios": 5},
		"audio_to_video":     map[string]any{"maxImages": 0, "maxVideos": 0, "maxAudios": 5},
	}, cap["operationReferences"])

	refs, ok := cap["references"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, taskhiggsfield.MaxPromptChars, refs["promptMaxChars"])
	require.Equal(t, taskhiggsfield.MaxImages, refs["maxImages"])
	require.Equal(t, taskhiggsfield.MaxImageBytes, refs["maxImageBytes"])
	require.Equal(t, taskhiggsfield.MaxVideos, refs["maxVideos"])
	require.Equal(t, taskhiggsfield.MaxVideoBytes, refs["maxVideoBytes"])
	require.Equal(t, int(taskhiggsfield.MinMediaDurationSeconds), refs["minVideoDurationSeconds"])
	require.Equal(t, int(taskhiggsfield.MaxMediaDurationSeconds), refs["maxVideoDurationSeconds"])
	require.Equal(t, int(taskhiggsfield.MaxMediaTotalDurationSeconds), refs["maxVideoTotalDurationSeconds"])
	require.Equal(t, taskhiggsfield.MaxAudios, refs["maxAudios"])
	require.Equal(t, taskhiggsfield.MaxAudioBytes, refs["maxAudioBytes"])
	require.Equal(t, int(taskhiggsfield.MinMediaDurationSeconds), refs["minAudioDurationSeconds"])
	require.Equal(t, int(taskhiggsfield.MaxMediaDurationSeconds), refs["maxAudioDurationSeconds"])
	require.Equal(t, int(taskhiggsfield.MaxMediaTotalDurationSeconds), refs["maxAudioTotalDurationSeconds"])

	require.Equal(t, "CNY", entry.VideoPricing["currency"])
	require.Equal(t, "seconds", entry.VideoPricing["mode"])
	require.Equal(t, []string{"1080p：¥0.6 / 秒"}, entry.VideoPricing["display_lines"])

	// Enterprise pricebook resolution + unpriced classification
	prevCatalog := ratio_setting.VideoCatalogJSON()
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
	})
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))
	require.Equal(t, "video", enterpriseUnpricedBilling(spec.ID, model.Pricing{}))

	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		spec.ID: {VideoPricing: &spec.Pricing},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	resolved, ok := ratio_setting.ResolveEnterpriseVideoModel(spec.ID)
	require.True(t, ok)
	require.Equal(t, 0.6, resolved.Pricing.Rates["1080p"].Output)

	// Zero MaxTotalSeconds in a stored spec still falls back to adapter ceiling (30s).
	specZeroTotal := spec
	specZeroTotal.Videos.MaxTotalSeconds = 0
	specZeroTotal.Audios.MaxTotalSeconds = 0
	entryZero := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entryZero, specZeroTotal)
	refsZero := entryZero.VideoCapabilities["references"].(map[string]any)
	require.Equal(t, int(taskhiggsfield.MaxMediaDurationSeconds), refsZero["maxVideoDurationSeconds"])
	require.Equal(t, int(taskhiggsfield.MaxMediaDurationSeconds), refsZero["maxAudioDurationSeconds"])
}

func TestHiggsfieldShouldNotRetryAmbiguousCreateWithoutGuard(t *testing.T) {
	// Ambiguous 500 without video_submission_rejected must not rotate to another
	// Higgsfield account (Idempotency-Key is account-scoped).
	c500, _ := gin.CreateTestContext(httptest.NewRecorder())
	c500.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c500.Set("channel_type", constant.ChannelTypeHiggsfield)
	require.False(t, shouldRetryTaskRelay(c500, 68, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

	// Explicit 429 rejection before generation started (video_submission_rejected=true)
	// may still fail over to another enabled account/key.
	c429, _ := gin.CreateTestContext(httptest.NewRecorder())
	c429.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c429.Set("channel_type", constant.ChannelTypeHiggsfield)
	c429.Set("video_submission_rejected", true)
	require.True(t, shouldRetryTaskRelay(c429, 68, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Code: "fail_to_fetch_task"}, 2))
}
