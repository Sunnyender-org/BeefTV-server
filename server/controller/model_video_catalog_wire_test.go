package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	"github.com/QuantumNous/new-api/relay/channel/task/tokenhub"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKlingCatalogControlsMatchCanonicalContentAndNativeAudio(t *testing.T) {
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	spec.ID = tokenhub.DefaultModel
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	require.Equal(t, map[string]any{"supported": true, "default": true}, entry.VideoCapabilities["generateAudio"])
	require.Equal(t, map[string]any{"supported": false, "default": false}, entry.VideoCapabilities["watermark"])
	for _, count := range []int{0, 1, 2} {
		for _, audio := range []any{nil, false, true} {
			operation := "text_to_video"
			content := []map[string]any{}
			if count > 0 {
				operation = "image_to_video"
				for i := 0; i < count; i++ {
					content = append(content, map[string]any{"type": "image_url", "role": "reference_image", "url": "https://example.invalid/frame.png"})
				}
			}
			input := map[string]any{"model": spec.ID, "prompt": "fixture", "content": content, "metadata": map[string]any{"operation": operation}}
			if audio != nil {
				input["generate_audio"] = audio
			}
			data, err := common.Marshal(input)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(data))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{UsingGroup: "企业", OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, UpstreamModelName: spec.ID}}
			adapter := &tokenhub.TaskAdaptor{}
			taskErr := adapter.ValidateRequestAndSetAction(c, info)
			if count > entry.VideoCapabilities["references"].(map[string]any)["maxImages"].(int) {
				require.NotNil(t, taskErr)
				continue
			}
			require.Nil(t, taskErr)
			reader, err := adapter.BuildRequestBody(c, info)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.DecodeJson(reader, &wire))
			settings := wire["settings"].(map[string]any)
			if audio == false {
				require.Equal(t, "off", settings["audio"])
			} else if count == 0 || audio != nil {
				require.Equal(t, "native", settings["audio"])
			} else {
				require.NotContains(t, settings, "audio", "legacy omitted image audio preserves the supplier's silent default")
			}
			require.NotContains(t, settings, "watermark")
			if count == 1 {
				require.Equal(t, "https://example.invalid/frame.png", wire["contents"].([]any)[1].(map[string]any)["url"])
			}
		}
	}
}

func TestKlingPublishedFormDefaultsAreSerializedExplicitly(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	spec.ID = tokenhub.DefaultModel
	spec.Label = "Kling form fixture"
	spec.Seconds.Min, spec.Seconds.Max, spec.Seconds.Default = 6, 10, 6
	spec.Resolutions = []string{"480p", "720p"}
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"480p": {Output: 1}, "720p": {Output: 1}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	entry := dto.OpenAIModels{Id: spec.ID}
	projectVideoModelCapabilities(&entry, spec)
	capability := entry.VideoCapabilities
	for _, withImage := range []bool{false, true} {
		// Form defaults are selected values. Sending them explicitly also keeps
		// legacy requests with omitted fields unchanged.
		input := map[string]any{"model": spec.ID, "prompt": "fixture",
			"seconds":    strconv.Itoa(capability["duration"].(map[string]any)["default"].(int)),
			"resolution": capability["defaultResolution"], "aspect_ratio": capability["defaultRatio"],
			"generate_audio": capability["generateAudio"].(map[string]any)["default"]}
		if withImage {
			input["content"] = []map[string]any{{"type": "image_url", "role": "reference_image", "url": "https://example.invalid/frame.png"}}
		}
		body, err := common.Marshal(input)
		require.NoError(t, err)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		info := &relaycommon.RelayInfo{UsingGroup: spec.SourceGroup, OriginModelName: spec.ID, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeTencent, UpstreamModelName: spec.ID}}
		adapter := &tokenhub.TaskAdaptor{}
		require.Nil(t, adapter.ValidateRequestAndSetAction(c, info))
		reader, err := adapter.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		settings := wire["settings"].(map[string]any)
		require.Equal(t, float64(6), settings["duration"])
		require.Equal(t, "720p", settings["resolution"])
		require.Equal(t, "native", settings["audio"])
	}
}

func TestWanCatalogBoundsAreAcceptedByActualRequestBuilder(t *testing.T) {
	entry := dto.OpenAIModels{Id: ratio_setting.Wan3VideoModel}
	applyVideoModelCapabilities(&entry, "global")
	capability := entry.VideoCapabilities
	defaultRequest, err := ali.BuildWan3Request(relaycommon.TaskSubmitReq{Prompt: "fixture"})
	require.NoError(t, err)
	require.Equal(t, capability["defaultRatio"], defaultRequest.Parameters.Ratio)
	require.Equal(t, capability["duration"].(map[string]any)["default"], defaultRequest.Parameters.Duration)
	for _, seconds := range []int{capability["duration"].(map[string]any)["min"].(int), capability["duration"].(map[string]any)["max"].(int)} {
		for _, resolution := range capability["resolutions"].([]string) {
			for _, ratio := range capability["ratios"].([]string) {
				request, err := ali.BuildWan3Request(relaycommon.TaskSubmitReq{Prompt: "fixture", Duration: seconds, Resolution: &resolution, Ratio: &ratio})
				require.NoError(t, err, "%s/%s/%d", resolution, ratio, seconds)
				require.Equal(t, seconds, request.Parameters.Duration)
				require.Equal(t, ratio, request.Parameters.Ratio)
			}
		}
	}
	for _, kind := range []string{"image", "video", "audio"} {
		field := map[string]string{"image": "maxImages", "video": "maxVideos", "audio": "maxAudios"}[kind]
		maxCount := capability["references"].(map[string]any)[field].(int)
		for _, count := range []int{maxCount, maxCount + 1} {
			items := make([]map[string]any, count)
			for i := range items {
				items[i] = map[string]any{"type": kind + "_url", "role": "reference_" + kind, "url": "https://example.invalid/reference"}
			}
			content, err := common.Marshal(items)
			require.NoError(t, err)
			operation := "reference_to_video"
			_, err = ali.BuildWan3Request(relaycommon.TaskSubmitReq{Prompt: "fixture", Operation: &operation, Content: content})
			if count == maxCount {
				require.NoError(t, err, kind)
			} else {
				require.Error(t, err, kind)
			}
		}
	}
}

func TestWanOperationReferenceLimitsMatchRequestBuilder(t *testing.T) {
	entry := dto.OpenAIModels{Id: ratio_setting.Wan3VideoModel}
	applyVideoModelCapabilities(&entry, "global")
	for operation, rawLimits := range entry.VideoCapabilities["operationReferences"].(map[string]any) {
		limits := rawLimits.(map[string]any)
		for _, kind := range []string{"image", "video", "audio"} {
			field := map[string]string{"image": "maxImages", "video": "maxVideos", "audio": "maxAudios"}[kind]
			limit := limits[field].(int)
			for _, count := range []int{limit, limit + 1} {
				if count == 0 && operation != "text_to_video" {
					continue
				}
				items := make([]map[string]any, count)
				for i := range items {
					items[i] = map[string]any{"type": kind + "_url", "role": "reference_" + kind, "url": "https://example.invalid/reference"}
				}
				content, err := common.Marshal(items)
				require.NoError(t, err)
				_, err = ali.BuildWan3Request(relaycommon.TaskSubmitReq{Prompt: "fixture", Operation: &operation, Content: content})
				if count == limit {
					require.NoError(t, err, "%s/%s/%d", operation, kind, count)
				} else {
					require.Error(t, err, "%s/%s/%d", operation, kind, count)
				}
			}
		}
	}
}

func TestModelsHandlersPublishVideoCatalogWithoutClientModelRules(t *testing.T) {
	setupEnterpriseImageCapabilitiesTest(t, true)
	oldCatalog, oldGlobal := ratio_setting.VideoCatalogJSON(), ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(oldGlobal))
	})
	seedance := ratio_setting.VideoTemplate("seedance")
	seedance.ID, seedance.Label, seedance.SourceGroup = "future-video-model", "Future video", "企业"
	seedance.Images.Max, seedance.Videos.Max, seedance.Audios.Max = 3, 0, 0
	seedance.Resolutions = []string{"720p"}
	seedance.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1}}}
	kling := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	kling.ID, kling.Label = "kling-video-v3", "Kling"
	kling.Pricing.Rates["720p"] = ratio_setting.VideoRate{Output: 1}
	h3 := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	for _, resolution := range h3.Resolutions {
		h3.Pricing.Rates[resolution] = ratio_setting.VideoRate{Output: 1}
	}
	specs := []ratio_setting.VideoModelSpec{seedance, kling, h3}
	catalog := map[string]ratio_setting.VideoModelSpec{}
	book := map[string]ratio_setting.EnterpriseCNYModelPrice{}
	for i, spec := range specs {
		catalog[spec.ID] = spec
		price := spec.Pricing
		book[spec.ID] = ratio_setting.EnterpriseCNYModelPrice{VideoPricing: &price}
		channelType := []int{constant.ChannelTypeDoubaoVideo, constant.ChannelTypeTencent, constant.ChannelTypeFal}[i]
		require.NoError(t, model.DB.Create(&model.Channel{Id: 20 + i, Type: channelType, Status: common.ChannelStatusEnabled, Group: "企业", Models: spec.ID}).Error)
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 20 + i, Group: "企业", Model: spec.ID, Enabled: true}).Error)
	}
	fixed := .1
	book[ratio_setting.Wan3VideoModel] = ratio_setting.EnterpriseCNYModelPrice{WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}}
	require.NoError(t, model.DB.Create(&model.Channel{Id: 30, Type: constant.ChannelTypeAli, Status: common.ChannelStatusEnabled, Group: "企业,global", Models: ratio_setting.Wan3VideoModel}).Error)
	for _, group := range []string{"企业", "global"} {
		require.NoError(t, model.DB.Create(&model.Ability{ChannelId: 30, Group: group, Model: ratio_setting.Wan3VideoModel, Enabled: true}).Error)
	}
	raw, err := common.Marshal(catalog)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	raw, err = common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(raw)))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"wan3.0-video":{"mode":"per_request","per_request_usd":0.1}}`))
	model.RefreshPricing()

	for _, tc := range []struct {
		name, host string
		auth       bool
	}{
		{"enterprise-public", "enterprise.beefapi.com", false},
		{"enterprise-authenticated", "enterprise.beefapi.com", true},
		{"global-public", "beefapi.com", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			if tc.auth {
				router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })
			} else {
				router.GET("/v1/models", ListPublicModels)
			}
			request := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models", nil)
			if tc.auth {
				request.Header.Set("Authorization", "Bearer sk-enterpriseimagecapsfixture123")
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var decoded struct {
				Data []dto.OpenAIModels `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &decoded))
			entries := map[string]dto.OpenAIModels{}
			for _, entry := range decoded.Data {
				entries[entry.Id] = entry
			}
			expected := []string{ratio_setting.Wan3VideoModel}
			if tc.host == "enterprise.beefapi.com" {
				expected = append(expected, seedance.ID, kling.ID, h3.ID)
			} else {
				require.NotContains(t, entries, seedance.ID, "global must not inherit domestic catalog availability")
			}
			for _, id := range expected {
				entry := entries[id]
				require.NotNil(t, entry.VideoCapabilities, "%s: %s", id, response.Body.String())
				require.Len(t, entry.VideoCapabilitiesVersion, 64)
				require.Contains(t, entry.SupportedEndpointTypes, constant.EndpointTypeOpenAIVideo)
			}
			wan := entries[ratio_setting.Wan3VideoModel].VideoCapabilities
			require.Equal(t, float64(10), wan["references"].(map[string]any)["maxImages"])
			require.Equal(t, float64(20*1024*1024), wan["references"].(map[string]any)["maxImageBytes"])
			require.Equal(t, float64(100*1024*1024), wan["references"].(map[string]any)["maxVideoBytes"])
			require.Equal(t, float64(15*1024*1024), wan["references"].(map[string]any)["maxAudioBytes"])
			require.Equal(t, float64(30), wan["duration"].(map[string]any)["max"])
			require.Equal(t, map[string]any{"supported": true, "default": true}, wan["generateAudio"])
			if tc.host == "enterprise.beefapi.com" {
				require.Equal(t, float64(0), entries[seedance.ID].VideoCapabilities["references"].(map[string]any)["maxVideos"])
				require.Equal(t, false, entries[kling.ID].VideoCapabilities["watermark"].(map[string]any)["supported"])
			}
			exportMediaHandlerFixture(t, "video-catalog-"+tc.name, response.Body.Bytes())
		})
	}
}
