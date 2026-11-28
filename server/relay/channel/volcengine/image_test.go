package volcengine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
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
