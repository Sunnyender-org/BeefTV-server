package volcengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSeedreamWirePreservesFalseAndRejectsPaidOverrides(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-0-pro-260628","prompt":"edit <bbox>10 10 100 100</bbox>","image":"https://example.test/a.png","size":"1.5K","watermark":false,"layer_decomposition":false,"stream":false,"output_format":"png","optimize_prompt_options":{"mode":"fast"}}`), &request))
	p := &types.ImagePricing{Model: request.Model, Size: "1.5K", Quality: "standard", OutputCount: 1}
	info := &relaycommon.RelayInfo{OriginModelName: request.Model, Request: &request, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: request.Model}, PriceData: types.PriceData{ImagePricing: p}}
	out, err := convertSeedreamImage(c, info, request)
	require.NoError(t, err)
	raw, err := common.Marshal(out)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, common.Unmarshal(raw, &wire))
	require.Equal(t, false, wire["watermark"])
	require.Equal(t, false, wire["layer_decomposition"])
	require.Equal(t, false, wire["stream"])
	require.NotContains(t, wire, "n")
	require.NoError(t, validateSeedreamDispatch(info, raw))
	wire["size"] = "2K"
	raw, _ = common.Marshal(wire)
	require.Error(t, validateSeedreamDispatch(info, raw))

	var omittedWatermark dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-0-pro-260628","prompt":"default watermark off","size":"2K"}`), &omittedWatermark))
	omittedInfo := &relaycommon.RelayInfo{OriginModelName: omittedWatermark.Model, Request: &omittedWatermark, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: omittedWatermark.Model}, PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: omittedWatermark.Model, Size: "2K", Quality: "standard", OutputCount: 1}}}
	omittedOut, err := convertSeedreamImage(c, omittedInfo, omittedWatermark)
	require.NoError(t, err)
	omittedRaw, err := common.Marshal(omittedOut)
	require.NoError(t, err)
	var omittedWire map[string]any
	require.NoError(t, common.Unmarshal(omittedRaw, &omittedWire))
	require.Equal(t, false, omittedWire["watermark"])
	require.Nil(t, omittedWatermark.Watermark)

	var explicitTrueWatermark dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-0-pro-260628","prompt":"explicit watermark on","size":"2K","watermark":true}`), &explicitTrueWatermark))
	trueInfo := &relaycommon.RelayInfo{OriginModelName: explicitTrueWatermark.Model, Request: &explicitTrueWatermark, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: explicitTrueWatermark.Model}, PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: explicitTrueWatermark.Model, Size: "2K", Quality: "standard", OutputCount: 1}}}
	trueOut, err := convertSeedreamImage(c, trueInfo, explicitTrueWatermark)
	require.NoError(t, err)
	trueRaw, err := common.Marshal(trueOut)
	require.NoError(t, err)
	var trueWire map[string]any
	require.NoError(t, common.Unmarshal(trueRaw, &trueWire))
	require.Equal(t, true, trueWire["watermark"])

	var v55Layers dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-5-261028","image":"https://example.test/poster.png","layer_decomposition":true,"layer_decomposition_options":{"max_images":25,"text_recognition":false},"safety_identifier":"end_user_42"}`), &v55Layers))
	_, err = v55Layers.NormalizeSeedream()
	require.NoError(t, err)
	v55Info := &relaycommon.RelayInfo{OriginModelName: v55Layers.Model, Request: &v55Layers, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: v55Layers.Model}, PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: v55Layers.Model, Size: "auto", Quality: "layers", OutputCount: 25, ReferenceCount: 1}}}
	require.True(t, (&Adaptor{}).RequiresImageRequestConversion(v55Info))
	require.False(t, (&Adaptor{}).RequiresImageRequestConversion(&relaycommon.RelayInfo{OriginModelName: "doubao-pro-32k", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "doubao-pro-32k"}}))
	v55Out, err := convertSeedreamImage(c, v55Info, v55Layers)
	require.NoError(t, err)
	v55Raw, err := common.Marshal(v55Out)
	require.NoError(t, err)
	var v55Wire map[string]any
	require.NoError(t, common.Unmarshal(v55Raw, &v55Wire))
	require.NotContains(t, v55Wire, "prompt")
	require.Equal(t, "end_user_42", v55Wire["safety_identifier"])
	opts, ok := v55Wire["layer_decomposition_options"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, float64(25), opts["max_images"])
	require.Equal(t, false, opts["text_recognition"])
	require.NoError(t, validateSeedreamDispatch(v55Info, v55Raw))
	opts["max_images"] = 40
	v55Raw, _ = common.Marshal(v55Wire)
	require.Error(t, validateSeedreamDispatch(v55Info, v55Raw))
}

func TestSeedreamLayersChargeActualPixelsAndOnlySuccessfulOutputs(t *testing.T) {
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "dola-seedream-5-0-pro-260628", Quality: "layers", OutputCount: 17, OutputPrice: .045, OutputTierPrices: map[string]float64{"1K": .0225, "2K": .045}}}}
	count := 2
	usage, err := settleSeedreamImages(info, []seedreamImageData{{URL: "https://example/base", Size: "2048x2048"}, {URL: "https://example/layer", Size: "1000x500"}, {}}, seedreamImageUsage{Generated: &count, OutputTokens: 20000, TotalTokens: 20000})
	require.NoError(t, err)
	require.Equal(t, 20000, usage.TotalTokens)
	require.InDelta(t, .0675, info.PriceData.ModelPrice*info.PriceData.OtherRatios["n"], 1e-12)
	require.Equal(t, 2, info.PriceData.ImagePricing.OutputCount)
	count = 3
	_, err = settleSeedreamImages(info, []seedreamImageData{{URL: "https://example/base", Size: "2048x2048"}}, seedreamImageUsage{Generated: &count})
	require.Error(t, err)

	v55Info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "dola-seedream-5-5-261028", Quality: "layers", OutputCount: 30, OutputPrice: .0105, OutputTierPrices: map[string]float64{"1K": .006, "2K": .0105}}}}
	v55Count := 2
	_, err = settleSeedreamImages(v55Info, []seedreamImageData{{URL: "https://example/base", Size: "1613x1613"}, {URL: "https://example/text", Size: "1536x1536"}}, seedreamImageUsage{Generated: &v55Count, OutputTokens: 16384, TotalTokens: 16384})
	require.NoError(t, err)
	require.InDelta(t, .0165, v55Info.PriceData.ModelPrice*v55Info.PriceData.OtherRatios["n"], 1e-12)
	require.Equal(t, 2, v55Info.PriceData.ImagePricing.OutputCount)

	// Upstream returning more outputs than initially requested settles by actual count when usage matches.
	overrunInfo := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "seedream-4-5-251128", OutputCount: 1, OutputPrice: .04}}}
	overrunCount := 3
	_, err = settleSeedreamImages(overrunInfo, []seedreamImageData{
		{URL: "https://example/1", Size: "2048x2048"},
		{URL: "https://example/2", Size: "2048x2048"},
		{URL: "https://example/3", Size: "2048x2048"},
	}, seedreamImageUsage{Generated: &overrunCount, OutputTokens: 30000, TotalTokens: 30000})
	require.NoError(t, err)
	require.Equal(t, 3, overrunInfo.PriceData.ImagePricing.OutputCount)
	require.Equal(t, 3.0, overrunInfo.PriceData.OtherRatios["n"])
	require.InDelta(t, .12, overrunInfo.PriceData.ModelPrice*overrunInfo.PriceData.OtherRatios["n"], 1e-12)
}

func TestSeedreamStreamPartialFailureBillsDeliveredSuccessOnce(t *testing.T) {
	body := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://example/a\",\"size\":\"2048x2048\"}\n\ndata: {\"type\":\"image_generation.partial_failed\",\"image_index\":1,\"error\":{\"code\":\"moderated\"}}\n\ndata: {\"type\":\"image_generation.completed\",\"usage\":{\"generated_images\":1,\"output_tokens\":16384,\"total_tokens\":16384}}\n\n"
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "seedream-4-5-251128", OutputCount: 2, OutputPrice: .04}}}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"text/event-stream"}}}
	_, err := seedreamImageResponse(c, resp, info)
	require.Nil(t, err)
	require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
	require.Equal(t, body, w.Body.String())
}

func TestSeedreamTruncatedStreamRetainsChargeForDeliveredImage(t *testing.T) {
	body := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://example/a\",\"size\":\"2048x2048\"}\n\n"
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "seedream-4-5-251128", OutputCount: 3, OutputPrice: .04}}}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"text/event-stream"}}}
	usage, err := seedreamImageResponse(c, resp, info)
	require.Nil(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
	require.True(t, c.GetBool("seedream_stream_incomplete"))
	require.Contains(t, w.Body.String(), "seedream_stream_incomplete")
}

func TestSeedreamMalformedLaterEventDoesNotRefundEarlierImage(t *testing.T) {
	body := "data: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":0,\"url\":\"https://example/a\",\"size\":\"2048x2048\"}\n\ndata: {\"type\":\"image_generation.partial_succeeded\",\"image_index\":1}\n\n"
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{ImagePricing: &types.ImagePricing{Model: "seedream-4-5-251128", OutputCount: 3, OutputPrice: .04}}}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Content-Type": []string{"text/event-stream"}}}
	_, err := seedreamImageResponse(c, resp, info)
	require.Nil(t, err)
	require.Equal(t, 1.0, info.PriceData.OtherRatios["n"])
	require.Contains(t, w.Body.String(), "seedream_stream_incomplete")
}

func TestSeedreamLayersStabilizeURLsConcurrentlyAndPreserveOrder(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{Mode: service.ImageDeliveryModeCOSRedirect})))
	prevAddr := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beeftv.cn"
	t.Cleanup(func() { system_setting.ServerAddress = prevAddr })

	prevStabilize := seedreamStabilizeURL
	t.Cleanup(func() { seedreamStabilizeURL = prevStabilize })

	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	seedreamStabilizeURL = func(ctx context.Context, rawURL string) (string, bool, error) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		if strings.HasSuffix(rawURL, "layer-02.png") {
			return "", true, errors.New("upstream layer fetch failed")
		}
		return "v2." + rawURL[strings.LastIndex(rawURL, "/")+1:], true, nil
	}

	const layerCount = 12
	dataItems := make([]map[string]any, 0, layerCount)
	for i := 0; i < layerCount; i++ {
		dataItems = append(dataItems, map[string]any{
			"url":           fmt.Sprintf("https://ark.example.invalid/layer-%02d.png", i),
			"size":          "1024x1024",
			"output_format": "png",
			"z_index":       i,
			"name":          fmt.Sprintf("layer-%02d", i),
		})
	}
	payload, err := json.Marshal(map[string]any{
		"model":   "dola-seedream-5-5-261028",
		"created": 1795667980,
		"data":    dataItems,
		"usage":   map[string]any{"generated_images": layerCount, "output_tokens": layerCount * 4096, "total_tokens": layerCount * 4096},
	})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	info := &relaycommon.RelayInfo{
		RequestId: "req-layers-concurrent",
		PriceData: types.PriceData{
			ImagePricing: &types.ImagePricing{
				Model:            "dola-seedream-5-5-261028",
				Quality:          "layers",
				OutputCount:      30,
				OutputPrice:      .0135628,
				OutputTierPrices: map[string]float64{"1K": .0135628, "2K": .0237349},
			},
		},
	}
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(string(payload))), Header: http.Header{"Content-Type": []string{"application/json"}}}
	usage, apiErr := seedreamImageResponse(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Greater(t, int(maxSeen.Load()), 1, "Seedream layers must stabilize concurrently")
	require.LessOrEqual(t, int(maxSeen.Load()), 8, "Seedream layer stabilization must stay bounded")
	require.Equal(t, "v2.layer-00.png", c.GetString(service.SyncImageAuditResultContextKey))

	var out struct {
		Data []struct {
			URL    string `json:"url"`
			ZIndex int    `json:"z_index"`
			Name   string `json:"name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	require.Len(t, out.Data, layerCount)
	for i, item := range out.Data {
		require.Equal(t, i, item.ZIndex)
		require.Equal(t, fmt.Sprintf("layer-%02d", i), item.Name)
		if i == 2 {
			require.Equal(t, "https://ark.example.invalid/layer-02.png", item.URL, "failed transfer preserves original URL")
		} else {
			require.Equal(t, fmt.Sprintf("https://beeftv.cn/v1/images/proxy?t=v2.layer-%02d.png", i), item.URL)
		}
	}
}

func TestSeedreamMappedDomesticAndEndpointRouting(t *testing.T) {
	adaptor := &Adaptor{}
	cases := []struct {
		name          string
		relayMode     int
		path          string
		originModel   string
		upstreamModel string
		size          string
		bodyJSON      string
		pricing       *types.ImagePricing
	}{
		{
			name:          "domestic doubao 5.0 pro generations",
			relayMode:     relayconstant.RelayModeImagesGenerations,
			path:          "/v1/images/generations",
			originModel:   "dola-seedream-5-0-pro-260628",
			upstreamModel: "doubao-seedream-5-0-pro-260628",
			size:          "2K",
			bodyJSON:      `{"model":"dola-seedream-5-0-pro-260628","prompt":"cinematic mountain lake","size":"2K"}`,
			pricing:       &types.ImagePricing{Model: "dola-seedream-5-0-pro-260628", Size: "2K", Quality: "standard", OutputCount: 1, OutputPrice: 0.045, OutputTierPrices: map[string]float64{"1K": 0.0225, "2K": 0.045}},
		},
		{
			name:          "domestic doubao 5.0 flash edits",
			relayMode:     relayconstant.RelayModeImagesEdits,
			path:          "/v1/images/edits",
			originModel:   "dola-seedream-5-0-flash-260915",
			upstreamModel: "doubao-seedream-5-0-flash-260915",
			size:          "1.5K",
			bodyJSON:      `{"model":"dola-seedream-5-0-flash-260915","prompt":"relight portrait","image":"https://example.test/ref.png","size":"1.5K"}`,
			pricing:       &types.ImagePricing{Model: "dola-seedream-5-0-flash-260915", Size: "1.5K", Quality: "standard", OutputCount: 1, OutputPrice: 0.02},
		},
		{
			name:          "ark endpoint id mapping",
			relayMode:     relayconstant.RelayModeImagesGenerations,
			path:          "/v1/images/generations",
			originModel:   "dola-seedream-5-0-pro-260628",
			upstreamModel: "ep-20261210-seedream-pro",
			size:          "1.5K",
			bodyJSON:      `{"model":"dola-seedream-5-0-pro-260628","prompt":"editorial shot","image":["https://example.test/a.png","https://example.test/b.png"],"size":"1.5K"}`,
			pricing:       &types.ImagePricing{Model: "dola-seedream-5-0-pro-260628", Size: "1.5K", Quality: "standard", OutputCount: 1, ReferenceCount: 1, OutputPrice: 0.0225, OutputTierPrices: map[string]float64{"1K": 0.0225, "2K": 0.045}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, nil)

			var pricedReq dto.ImageRequest
			require.NoError(t, common.Unmarshal([]byte(tc.bodyJSON), &pricedReq))
			mappedReq := pricedReq
			mappedReq.Model = tc.upstreamModel

			info := &relaycommon.RelayInfo{
				RelayMode:       tc.relayMode,
				OriginModelName: tc.originModel,
				Request:         &pricedReq,
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: tc.upstreamModel,
					ChannelSetting:    dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect},
				},
				PriceData: types.PriceData{ImagePricing: tc.pricing},
			}

			require.True(t, adaptor.RequiresImageRequestConversion(info))
			require.True(t, adaptor.SupportsDirectImageMedia(info))

			out, err := adaptor.ConvertImageRequest(c, info, mappedReq)
			require.NoError(t, err)
			raw, err := common.Marshal(out)
			require.NoError(t, err)

			var wire map[string]any
			require.NoError(t, common.Unmarshal(raw, &wire))
			require.Equal(t, tc.upstreamModel, wire["model"])
			require.Equal(t, false, wire["watermark"])
			require.NoError(t, validateSeedreamDispatch(info, raw))

			// Param override tampering must still be rejected for mapped routes.
			tamperedModel := map[string]any{}
			require.NoError(t, common.Unmarshal(raw, &tamperedModel))
			tamperedModel["model"] = "doubao-seedream-5-5-261028"
			tamperedRaw, _ := common.Marshal(tamperedModel)
			require.Error(t, validateSeedreamDispatch(info, tamperedRaw))

			tamperedSize := map[string]any{}
			require.NoError(t, common.Unmarshal(raw, &tamperedSize))
			tamperedSize["size"] = "1K"
			tamperedRaw, _ = common.Marshal(tamperedSize)
			require.Error(t, validateSeedreamDispatch(info, tamperedRaw))

			// Direct delivery skips COS transfer and preserves domestic TOS URL.
			prevStabilize := seedreamStabilizeURL
			seedreamStabilizeURL = func(context.Context, string) (string, bool, error) {
				t.Fatal("direct domestic delivery must not trigger COS transfer")
				return "", false, nil
			}
			t.Cleanup(func() { seedreamStabilizeURL = prevStabilize })

			tosURL := "https://ark-content-generation-cn-beijing.tos-cn-beijing.volces.com/seedream/out.png?X-Tos-Signature=abc"
			respBody := fmt.Sprintf(`{"model":%q,"created":1795667980,"data":[{"url":%q,"size":"1536x1536"}],"usage":{"generated_images":1,"output_tokens":16384,"total_tokens":16384}}`, tc.upstreamModel, tosURL)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(respBody)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}
			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.True(t, info.DirectImageDelivery)
			require.Equal(t, service.ImageDeliveryPreferenceDirect, w.Header().Get(service.DirectImageDeliveryHeader))
			require.Contains(t, w.Body.String(), tosURL)
		})
	}
}

func TestSeedreamRejectsIncompatibleMapping(t *testing.T) {
	adaptor := &Adaptor{}
	for _, badUpstream := range []string{"doubao-seedream-5-5-261028", "doubao-seedream-5-0-flash-260915x", "doubao-chat"} {
		t.Run(badUpstream, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			var pricedReq dto.ImageRequest
			require.NoError(t, common.Unmarshal([]byte(`{"model":"dola-seedream-5-0-flash-260915","prompt":"cat","size":"2K"}`), &pricedReq))
			mappedReq := pricedReq
			mappedReq.Model = badUpstream

			info := &relaycommon.RelayInfo{
				RelayMode:       relayconstant.RelayModeImagesGenerations,
				OriginModelName: "dola-seedream-5-0-flash-260915",
				Request:         &pricedReq,
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: badUpstream},
				PriceData:       types.PriceData{ImagePricing: &types.ImagePricing{Model: "dola-seedream-5-0-flash-260915", Size: "2K", Quality: "standard", OutputCount: 1}},
			}

			_, err := adaptor.ConvertImageRequest(c, info, mappedReq)
			require.Error(t, err)
			require.Contains(t, err.Error(), "incompatible")

			raw := []byte(fmt.Sprintf(`{"model":%q,"prompt":"cat","size":"2K"}`, badUpstream))
			require.Error(t, validateSeedreamDispatch(info, raw))
		})
	}
}
