package tencent

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOGMappedEditWireAndBilling(t *testing.T) {
	service.InitHttpClient()
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, ogImageEndpointPrefix+"edits", r.URL.Path)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.Equal(t, "Bearer sk-tokenhub-test", r.Header.Get("Authorization"))
		require.NoError(t, common.DecodeJson(r.Body, &received))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"created":123,"request_id":"req-og","data":[{"url":"https://media.example/1.png"},{"b64_json":"aGVsbG8="}],"tokenhub_usage":{"total_tokens":93323}}`)
	}))
	defer server.Close()
	info := tokenHubImageTestInfo("custom-model-og-v2.5-s")
	info.ChannelBaseUrl = server.URL
	info.OriginModelName = "our-image-alias"
	info.RelayMode = relayconstant.RelayModeImagesEdits
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
	c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=client")
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"custom-model-og-v2.5-s","prompt":"edit","n":2,"image":"https://media.example/ref1.png","images":[{"image_url":"https://media.example/ref2.png"}],"mask":"https://media.example/mask.png","logo_add":0,"output_format":"jpeg","output_compression":0}`), &request))
	// ImageHelper deep-copies the request before conversion; explicit zero must survive.
	copy, err := common.DeepCopy(&request)
	require.NoError(t, err)
	adaptor := &TokenHubAdaptor{}
	converted, err := adaptor.ConvertImageRequest(c, info, *copy)
	require.NoError(t, err)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	response, err := adaptor.DoRequest(c, info, strings.NewReader(string(encoded)))
	require.NoError(t, err)
	usage, apiErr := adaptor.DoResponse(c, response.(*http.Response), info)
	require.Nil(t, apiErr)
	require.Equal(t, "custom-model-og-v2.5-s", received["model"])
	require.Len(t, received["images"], 2)
	require.Equal(t, float64(0), received["logo_add"])
	require.Equal(t, float64(0), received["output_compression"])
	require.Equal(t, 93323, usage.(*dto.Usage).PromptTokens)
	require.Equal(t, float64(1), info.PriceData.OtherRatios["n"], "aggregate tokens must not be multiplied by image count")
	require.Contains(t, recorder.Body.String(), `"request_id":"req-og"`)
}

func TestOGValidationAndRouting(t *testing.T) {
	for _, body := range []string{
		`{"n":11}`, `{"quality":"max"}`, `{"size":"3840x3840"}`, `{"size":"1025x1024"}`, `{"output_format":"webp"}`, `{"output_format":"png","output_compression":0}`,
	} {
		var req dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(body), &req))
		_, err := (&TokenHubAdaptor{}).buildOGImageRequest(tokenHubImageTestInfo("custom-model-og-v2"), req)
		require.Error(t, err, body)
	}
	adaptor := &TokenHubAdaptor{}
	for _, modelName := range []string{"custom-model-og-v2.5-f", "custom-model-og-v2.6-f", "custom-model-og-v2.6-s"} {
		info := tokenHubImageTestInfo(modelName)
		req := dto.ImageRequest{Prompt: "cat", Size: "3840x2160", Quality: "max"}
		_, err := adaptor.buildOGImageRequest(info, req)
		require.NoError(t, err, modelName)
		_, err = adaptor.buildOGImageRequest(info, dto.ImageRequest{Prompt: "cat", Size: "auto", Quality: "low"})
		require.Error(t, err, "unprobed TokenHub OG without 1K cap must reject auto size")
		url, err := adaptor.GetRequestURL(info)
		require.NoError(t, err)
		require.Equal(t, TokenHubBaseURL+ogImageEndpointPrefix+"generation", url)
		require.True(t, (&DispatchAdaptor{}).RequiresImageRequestConversion(info))
	}

	// v2.6 supports gif, svg, and complexity; v2.5 rejects them.
	var gifReq dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"prompt":"shiba","size":"1024x1024","output_format":"gif","frame_count":9,"frame_duration_ms":200,"complexity":"high"}`), &gifReq))
	_, err := adaptor.buildOGImageRequest(tokenHubImageTestInfo("custom-model-og-v2.5-s"), gifReq)
	require.Error(t, err)
	builtGIF, err := adaptor.buildOGImageRequest(tokenHubImageTestInfo("custom-model-og-v2.6-s"), gifReq)
	require.NoError(t, err)
	gifBody := builtGIF.(map[string]any)
	require.Equal(t, "gif", gifBody["output_format"])
	require.Equal(t, 9, gifBody["frame_count"])
	require.Equal(t, 200, gifBody["frame_duration_ms"])
	require.Equal(t, "high", gifBody["complexity"])
	require.NotContains(t, gifBody, "size")

	var svgReq dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"prompt":"logo","size":"1920x1088","output_format":"svg","svg":{"model":"gpt-6.1-terra","reasoning":{"effort":"high"}}}`), &svgReq))
	builtSVG, err := adaptor.buildOGImageRequest(tokenHubImageTestInfo("custom-model-og-v2.6-f"), svgReq)
	require.NoError(t, err)
	svgBody := builtSVG.(map[string]any)
	require.Equal(t, "svg", svgBody["output_format"])
	require.NotNil(t, svgBody["svg"])
}

func TestOGMalformedAndRejectedResponsesDoNotCharge(t *testing.T) {
	for _, body := range []string{`not json`, `{"data":[{"url":"a"}]}`, `{"data":[],"tokenhub_usage":{"total_tokens":1}}`, `{"error":{"code":"moderation_blocked","type":"image_generation_user_error","message":"blocked"},"request_id":"req-error"}`} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		info := tokenHubImageTestInfo("custom-model-og-v2")
		usage, err := handleTokenHubOGResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
		require.Nil(t, usage)
		require.NotNil(t, err)
		require.Empty(t, info.PriceData.OtherRatios)
		require.Empty(t, recorder.Body.String())
		if strings.Contains(body, "moderation_blocked") {
			require.Equal(t, http.StatusBadRequest, err.StatusCode)
			require.Contains(t, err.Error(), "req-error")
		}
	}
}
