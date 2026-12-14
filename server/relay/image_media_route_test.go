package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	"github.com/QuantumNous/new-api/relay/channel/volcengine"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func directRouteContext(body, path string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/"+path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	return c
}

func TestDirectImageNineBuiltinRoutesAndOpaqueMappedID(t *testing.T) {
	for _, tc := range []struct {
		public, upstream, key string
		typ                   int
		adaptor               func() channel.Adaptor
	}{
		{"gpt-image-2", "vod/OG/image2", "vod|123|fixture-id|fixture-secret", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"gpt-image-2.5", "vod/OG/image2.5_flare", "vod|123|fixture-id|fixture-secret", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"gpt-image-2.5-flare", "vod/OG/image2.5_flare", "vod|123|fixture-id|fixture-secret", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"gpt-image-2.5-sunburst", "vod/OG/image2.5_sunburst", "vod|123|fixture-id|fixture-secret", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"seedream-5-0-260128", "seedream-5-0-260128", "fixture", constant.APITypeVolcEngine, func() channel.Adaptor { return &volcengine.Adaptor{} }},
		{"dola-seedream-5-5-261028", "dola-seedream-5-5-261028", "fixture", constant.APITypeVolcEngine, func() channel.Adaptor { return &volcengine.Adaptor{} }},
		{"dola-seedream-5-0-pro-260628", "dola-seedream-5-0-pro-260628", "fixture", constant.APITypeVolcEngine, func() channel.Adaptor { return &volcengine.Adaptor{} }},
		{"dola-seedream-5-0-flash-260915", "dola-seedream-5-0-flash-260915", "fixture", constant.APITypeVolcEngine, func() channel.Adaptor { return &volcengine.Adaptor{} }},
		{"hy-image-v3", "hy-image-v3", "fixture", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"midjourney-v8.2", "vod/MJ/v8.2", "vod|123|fixture-id|fixture-secret", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"audit-opaque-20261029", "hy-image-v3", "fixture", constant.APITypeTencent, func() channel.Adaptor { return &tencent.DispatchAdaptor{} }},
		{"audit-opaque-ark", "dola-seedream-5-0-flash-260915", "fixture", constant.APITypeVolcEngine, func() channel.Adaptor { return &volcengine.Adaptor{} }},
	} {
		t.Run(tc.public, func(t *testing.T) {
			c := directRouteContext(`{}`, "edits")
			n := uint(1)
			if tc.public == "midjourney-v8.2" {
				n = 4
			}
			r := &dto.ImageRequest{Model: tc.public, Prompt: "cat", N: &n, Image: []byte(`["https://assets.example/ref.png"]`)}
			info := &relaycommon.RelayInfo{OriginModelName: tc.public, Request: r, RelayMode: relayconstant.RelayModeImagesEdits, PriceData: types.PriceData{UsePrice: true, ModelPrice: .1}, ChannelMeta: &relaycommon.ChannelMeta{ApiType: tc.typ, ApiKey: tc.key, UpstreamModelName: tc.public}}
			mapping, _ := common.Marshal(map[string]string{tc.public: tc.upstream})
			c.Set("model_mapping", string(mapping))
			require.NoError(t, helper.ModelMappedHelper(c, info, r))
			a := tc.adaptor()
			a.Init(info)
			require.Nil(t, prepareDirectImageRoute(c, info, a, r))
			wire, err := convertImageForRoute(c, info, a, *r)
			require.NoError(t, err)
			raw, err := common.Marshal(wire)
			require.NoError(t, err)
			require.Less(t, len(raw), 8192)
			require.NotContains(t, string(raw), "base64")
			require.NotContains(t, string(raw), "b64_json")
			if tc.typ == constant.APITypeVolcEngine {
				require.Equal(t, "url", gjson.GetBytes(raw, "response_format").String())
				require.Equal(t, "false", gjson.GetBytes(raw, "watermark").Raw)
			}
		})
	}
}

func TestSeedreamPassThroughDefaultsWatermarkFalseAndPreservesExplicitBool(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"omitted defaults to false", `{"model":"dola-seedream-5-0-pro-260628","prompt":"cat","size":"2K"}`, "false"},
		{"explicit false stays false", `{"model":"dola-seedream-5-0-pro-260628","prompt":"cat","size":"2K","watermark":false}`, "false"},
		{"explicit true stays true", `{"model":"dola-seedream-5-0-pro-260628","prompt":"cat","size":"2K","watermark":true}`, "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody []byte
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var err error
				gotBody, err = io.ReadAll(r.Body)
				require.NoError(t, err)
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"stop after wire capture"}}`)
			}))
			defer upstream.Close()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			r, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
			require.NoError(t, err)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, r.Model)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
			info := &relaycommon.RelayInfo{
				OriginModelName: r.Model,
				Request:         r,
				RelayMode:       relayconstant.RelayModeImagesGenerations,
				RequestURLPath:  "/v1/images/generations",
				PriceData: types.PriceData{
					ImagePricing: &types.ImagePricing{Model: r.Model, Size: "2K", Quality: "standard", OutputCount: 1},
				},
			}
			apiErr := ImageHelper(c, info)
			require.NotNil(t, apiErr)
			require.NotEmpty(t, gotBody)
			require.Equal(t, tc.want, gjson.GetBytes(gotBody, "watermark").Raw)
		})
	}
}

func TestDirectImageOpenAIJSONEditsNeverEntersMultipartAndRetryChecksActualRoute(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "supplier-new-image", gjson.GetBytes(body, "model").String())
		require.Equal(t, "url", gjson.GetBytes(body, "response_format").String())
		require.Equal(t, "0", gjson.GetBytes(body, "seed").Raw)
		require.Equal(t, "false", gjson.GetBytes(body, "revise").Raw)
		require.Equal(t, `""`, gjson.GetBytes(body, "footnote").Raw)
		require.False(t, gjson.GetBytes(body, "unknown_transport").Exists())
		require.Equal(t, "https://assets.example/ref.png", gjson.GetBytes(body, "image.0").String())
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"message":"fixture rate limit"}}`)
	}))
	defer upstream.Close()
	c := directRouteContext(`{"model":"audit-opaque-20261029","prompt":"cat","response_format":"b64_json","seed":0,"revise":false,"footnote":"","unknown_transport":"forbidden","image":["https://assets.example/ref.png"],"mask":"https://assets.example/mask.png"}`, "edits")
	r, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, r.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true, ImageMediaProtocol: map[string]string{"supplier-new-image": service.ManagedMediaProtocolV1}})
	c.Set("model_mapping", `{"audit-opaque-20261029":"supplier-new-image"}`)
	info := &relaycommon.RelayInfo{OriginModelName: r.Model, Request: r, RelayMode: relayconstant.RelayModeImagesEdits, RequestURLPath: "/v1/images/edits"}
	// Exercise the real final adapter wire independently from task admission.
	info.InitChannelMeta(c)
	request, err := copyImageRequestForRoute(c, r)
	require.NoError(t, err)
	require.NoError(t, helper.ModelMappedHelper(c, info, request))
	a := &openai.Adaptor{}
	a.Init(info)
	require.Nil(t, prepareDirectImageRoute(c, info, a, request))
	wire, err := convertImageForRoute(c, info, a, *request)
	require.NoError(t, err)
	encoded, err := common.Marshal(wire)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, bytes.NewReader(encoded))
	require.NoError(t, err)
	defer response.(*http.Response).Body.Close()
	require.Equal(t, 429, response.(*http.Response).StatusCode)
	require.Equal(t, 1, calls)
	require.Equal(t, "b64_json", r.ResponseFormat, "original frozen body is unchanged")
	// The negotiated public lifecycle cannot enter the legacy image endpoint.
	require.NotNil(t, ImageHelper(c, info))
	require.Equal(t, 1, calls)
	// Another candidate route requires its own declaration before any dispatch.
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
	info.InitChannelMeta(c)
	require.NotNil(t, prepareDirectImageRoute(c, info, a, request))
	require.Equal(t, 1, calls)
	require.Empty(t, info.PriceData.OtherRatios)
}

func TestDirectImageOverrideCannotChangeSupplierWire(t *testing.T) {
	info := &relaycommon.RelayInfo{ImageMediaProtocol: service.ManagedMediaProtocolV1, ChannelMeta: &relaycommon.ChannelMeta{}}
	for _, override := range []map[string]any{{"response_format": "b64_json"}, {"image": []any{"data:image/png;base64,AAAA"}}, {"model": "other"}, {"FileInfos": []any{map[string]any{"Type": "Base64", "Base64": "AAAA"}}}} {
		info.ParamOverride = override
		_, err := relaycommon.ApplyImageParamOverride([]byte(`{"model":"supplier","response_format":"url","image":["https://assets.example/ref"]}`), info)
		require.Error(t, err)
	}
	info.ParamOverride = map[string]any{"prompt": "safe prompt"}
	_, err := relaycommon.ApplyImageParamOverride([]byte(`{"model":"supplier","response_format":"url"}`), info)
	require.NoError(t, err)
	c := directRouteContext(`{}`, "generations")
	c.Request.Header.Set(service.MediaProtocolHeader, "direct-media-v99")
	r := &dto.ImageRequest{Prompt: "cat"}
	require.NotNil(t, prepareDirectImageRoute(c, info, &openai.Adaptor{}, r))
}

func TestCopyImageRequestForRoutePreservesKlingAndGeminiExtraOnDirectEndpoint(t *testing.T) {
	t.Run("kling-image-4.0 direct generations preserves aspect_ratio resolution and elements while filtering unknown extra", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"kling-image-4.0","prompt":"portrait hero","aspect_ratio":"9:16","resolution":"4K","result_type":"series","series_amount":2,"elements":[{"element_id":"9001","id":"hero"}],"unknown_transport":"forbidden"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		orig, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		require.NoError(t, err)
		cloned, err := copyImageRequestForRoute(c, orig)
		require.NoError(t, err)
		require.Equal(t, `"9:16"`, string(cloned.Extra["aspect_ratio"]))
		require.Equal(t, `"4K"`, string(cloned.Extra["resolution"]))
		require.Equal(t, `"series"`, string(cloned.Extra["result_type"]))
		require.Equal(t, `2`, string(cloned.Extra["series_amount"]))
		require.Contains(t, string(cloned.Extra["elements"]), `"element_id":"9001"`)
		require.NotContains(t, cloned.Extra, "unknown_transport")
	})
	t.Run("kling-long-image-4.0 direct generations preserves skill and length while filtering unknown extra", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"kling-long-image-4.0","prompt":"poster","skill":"ecommerce","length":"long","resolution":"4K","unknown_transport":"forbidden"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		orig, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		require.NoError(t, err)
		cloned, err := copyImageRequestForRoute(c, orig)
		require.NoError(t, err)
		require.Equal(t, `"ecommerce"`, string(cloned.Extra["skill"]))
		require.Equal(t, `"long"`, string(cloned.Extra["length"]))
		require.Equal(t, `"4K"`, string(cloned.Extra["resolution"]))
		require.NotContains(t, cloned.Extra, "unknown_transport")
	})
	t.Run("gemini image direct generations preserves aspect_ratio and image_config", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gemini-3-pro-image-preview","prompt":"portrait","aspect_ratio":"9:16","image_config":{"image_size":"2K"}}`))
		c.Request.Header.Set("Content-Type", "application/json")
		orig, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
		require.NoError(t, err)
		cloned, err := copyImageRequestForRoute(c, orig)
		require.NoError(t, err)
		require.Equal(t, `"9:16"`, string(cloned.Extra["aspect_ratio"]))
		require.JSONEq(t, `{"image_size":"2K"}`, string(cloned.Extra["image_config"]))
	})
}
