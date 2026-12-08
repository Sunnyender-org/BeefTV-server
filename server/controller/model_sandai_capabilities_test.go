package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSandAIMagi2ProjectsBeefTVCatalogCapabilitiesAndOfficialPrice(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.5}

	require.True(t, model.IsBeefTVCatalogChannel(constant.ChannelTypeSandAI, "https://api.sandai.cn"))
	require.Equal(t, 0.5, model.DefaultOfficialDisplayPrices()[ratio_setting.SandAIMagi2Model].PerSecond["1080p"])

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
	// Empty group stays conservative (false) until verified against live domestic Sand AI route.
	require.Equal(t, map[string]any{"supported": false, "default": false}, cap["watermark"])
	require.Equal(t, true, cap["referenceOrder"])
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
	require.Equal(t, 16, refs["minImageWidth"])
	require.Equal(t, 10000, refs["maxImageWidth"])
	require.Equal(t, 16_000_000, refs["maxImagePixels"])
	require.Equal(t, 30_000_000, refs["maxImageBytes"])
	require.Equal(t, 200_000_000, refs["maxVideoBytes"])
	require.Equal(t, 15_000_000, refs["maxAudioBytes"])

	require.Equal(t, "CNY", entry.VideoPricing["currency"])
	require.Equal(t, "seconds", entry.VideoPricing["mode"])
	require.Equal(t, []string{"1080p：¥0.5 / 秒"}, entry.VideoPricing["display_lines"])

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
}

func TestSandAIShouldNotRetryAmbiguousCreateWithoutGuard(t *testing.T) {
	c500, _ := gin.CreateTestContext(httptest.NewRecorder())
	c500.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c500.Set("channel_type", constant.ChannelTypeSandAI)
	require.False(t, shouldRetryTaskRelay(c500, 69, &dto.TaskError{StatusCode: http.StatusInternalServerError, Code: "do_request_failed"}, 2))

	c429 := gin.CreateTestContextOnly(httptest.NewRecorder(), gin.New())
	c429.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c429.Set("channel_type", constant.ChannelTypeSandAI)
	c429.Set("video_submission_rejected", true)
	require.True(t, shouldRetryTaskRelay(c429, 69, &dto.TaskError{StatusCode: http.StatusTooManyRequests, Code: "fail_to_fetch_task"}, 2))

	// Domestic Sand AI group advertises watermark supported when model.DB is nil or configured.
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	prevDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = prevDB })
	require.False(t, magi2WatermarkSupported(spec, ""))
	require.True(t, magi2WatermarkSupported(spec, "企业"))
}

func TestSandAIMagi2EnterpriseAndGlobalPricingMetadata(t *testing.T) {
	prevCatalog := ratio_setting.VideoCatalogJSON()
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(prevCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
	})

	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates["1080p"] = ratio_setting.VideoRate{Output: 0.5}
	catalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogRaw)))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"magi-2":{"video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.5}}}}}`))

	rows := enterprisePriceRows([]model.Pricing{{ModelName: ratio_setting.SandAIMagi2Model}})
	var magiRow *enterpriseModelPrice
	for i := range rows {
		if rows[i].ModelName == ratio_setting.SandAIMagi2Model {
			magiRow = &rows[i]
			break
		}
	}
	require.NotNil(t, magiRow)
	require.Equal(t, 0.5, magiRow.PerSecond["1080p"])
	require.Contains(t, magiRow.Note, "参考图/参考视频/参考音频不额外计费")

	usdRow := buildGlobalUSDPublicPriceRow(ratio_setting.SandAIMagi2Model, ratio_setting.GlobalUSDModelPrice{
		Mode:          ratio_setting.GlobalUSDPriceModeRequest,
		PerRequestUSD: 0.08,
	})
	require.Equal(t, publicPriceUnitSecond, usdRow.Unit)
	require.InDelta(t, 1.0, usdRow.OfficialPriceRatios["Per second"], 1e-9)
}
