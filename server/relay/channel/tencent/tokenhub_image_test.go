package tencent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func tokenHubImageTestInfo(model string) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		OriginModelName: model,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiType:           constant.APITypeTencent,
			ChannelBaseUrl:    TokenHubBaseURL,
			ApiKey:            "sk-tokenhub-test",
			UpstreamModelName: model,
		},
	}
}

func decodeJSONMap(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := common.Marshal(v)
	require.NoError(t, err)
	out := map[string]any{}
	require.NoError(t, common.Unmarshal(raw, &out))
	return out
}

func TestBuildTokenHubImageV3Request(t *testing.T) {
	tests := []struct {
		name    string
		request dto.ImageRequest
		want    map[string]any
		errPart string
	}{
		{
			name:    "text to image",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "一只橙色小猫", Size: "1024x1024"},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "一只橙色小猫", "size": "1024x1024"},
		},
		{
			name:    "size is normalised to lowercase",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Size: "1280X720"},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat", "size": "1280x720"},
		},
		{
			name:    "no size lets the upstream pick a preset",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat"},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat"},
		},
		{
			name:    "auto size omits fixed dimensions for adaptive upstream sizing",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Size: "AUTO"},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat"},
		},
		{
			name:    "reference images accept an array",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Images: json.RawMessage(`["https://a/1.png","https://a/2.png"]`)},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat", "images": []any{"https://a/1.png", "https://a/2.png"}},
		},
		{
			name:    "reference image accepts a bare string",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Image: json.RawMessage(`"https://a/1.png"`)},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat", "images": []any{"https://a/1.png"}},
		},
		{
			name: "extra fields pass seed, revise and footnote",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Extra: map[string]json.RawMessage{
				"seed":     json.RawMessage(`42`),
				"revise":   json.RawMessage(`true`),
				"footnote": json.RawMessage(`"beefapi"`),
			}},
			want: map[string]any{"model": "hy-image-v3", "prompt": "cat", "seed": float64(42), "revise": true, "footnote": "beefapi"},
		},
		{
			name:    "explicit random zero seed and revise false survive",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Extra: map[string]json.RawMessage{"seed": json.RawMessage(`0`), "revise": json.RawMessage(`false`)}},
			want:    map[string]any{"model": "hy-image-v3", "prompt": "cat", "seed": float64(0), "revise": false},
		},
		{
			name:    "n greater than one is refused instead of under-delivering",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", N: func() *uint { n := uint(2); return &n }()},
			errPart: "n must be 1",
		},
		{
			name:    "side below the documented minimum is refused",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Size: "256x256"},
			errPart: "size sides must be within",
		},
		{
			name:    "area above the documented maximum is refused",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Size: "2048x2048"},
			errPart: "area must not exceed",
		},
		{
			name:    "size format is validated",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Size: "1024"},
			errPart: "size must use the form",
		},
		{
			name:    "more than three reference images is refused",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Images: json.RawMessage(`["a","b","c","d"]`)},
			errPart: "at most 3 reference images",
		},
		{
			name: "footnote length is validated",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "cat", Extra: map[string]json.RawMessage{
				"footnote": json.RawMessage(`"12345678901234567"`),
			}},
			errPart: "footnote must be at most 16 characters",
		},
		{
			name:    "empty prompt is refused",
			request: dto.ImageRequest{Model: "hy-image-v3", Prompt: "   "},
			errPart: "prompt is required",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildTokenHubImageV3Request(tokenHubImageTestInfo("hy-image-v3"), tt.request)
			if tt.errPart != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.errPart)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, decodeJSONMap(t, got))
		})
	}
}

func TestTokenHubImageGetRequestURL(t *testing.T) {
	adaptor := &TokenHubAdaptor{}
	url, err := adaptor.GetRequestURL(tokenHubImageTestInfo("hy-image-v3"))
	require.NoError(t, err)
	require.Equal(t, TokenHubBaseURL+wandImageV3Path, url)

	// A non-media model keeps the OpenAI-compatible images endpoint.
	otherInfo := tokenHubImageTestInfo("gpt-image-2")
	otherInfo.RequestURLPath = "/v1/images/generations"
	other, err := adaptor.GetRequestURL(otherInfo)
	require.NoError(t, err)
	require.Equal(t, TokenHubBaseURL+"/v1/images/generations", other)
}

func TestHandleTokenHubImageV3Response(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	body := `{"id":"img-1","created":1789977000,"data":[{"url":"https://cos.example.com/a.png","revised_prompt":"a cat"}],"request_id":"req-1","tokenhub_usage":{"total_tokens":20000}}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	info := tokenHubImageTestInfo("hy-image-v3")

	usageAny, apiErr := handleTokenHubImageV3Response(c, resp, info)
	require.Nil(t, apiErr)
	usage, ok := usageAny.(*dto.Usage)
	require.True(t, ok, "image handler requires *dto.Usage")
	require.Equal(t, 20000, usage.TotalTokens)
	require.Equal(t, float64(1), info.PriceData.OtherRatios["n"])

	var out struct {
		Created int64 `json:"created"`
		Data    []struct {
			URL           string `json:"url"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
		Usage *dto.Usage `json:"usage"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &out))
	require.Equal(t, int64(1789977000), out.Created)
	require.Len(t, out.Data, 1)
	require.Equal(t, "https://cos.example.com/a.png", out.Data[0].URL)
	require.Equal(t, "a cat", out.Data[0].RevisedPrompt)
	require.NotNil(t, out.Usage)
	require.Equal(t, 20000, out.Usage.TotalTokens)
}

func TestHandleTokenHubImageV3ResponseWithoutImageFailsBeforeBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	body := `{"id":"img-1","created":1789977000,"data":[{"revised_prompt":"only metadata"}],"tokenhub_usage":{"total_tokens":20000}}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	info := tokenHubImageTestInfo("hy-image-v3")

	usageAny, apiErr := handleTokenHubImageV3Response(c, resp, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	require.Empty(t, recorder.Body.Bytes())
	_, hasN := info.PriceData.OtherRatios["n"]
	require.False(t, hasN, "no image must not record a billable count")
}

func TestHandleTokenHubImageV3ResponseSurfacesGatewayError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := tokenHubImageTestInfo("hy-image-v3")
	body := `{"error":{"code":"401007","message_zh":"服务无可用免费体验额度，且未开启后付费"}}`

	usageAny, apiErr := handleTokenHubImageV3Response(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "401007")
	require.Contains(t, apiErr.Error(), "未开启后付费")
}

func TestHandleTokenHubImageV3ResponsePolicyViolationReturns400NoRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/media/tasks", nil)
	c.Request.Host = "beeftv.cn"
	c.Set(common.RequestIdKey, "req-test-th-1")
	info := tokenHubImageTestInfo("hy-image-v3")
	body := `{"error":{"code":"internal_server_error","message":"type:business, code:1002, msg:Input Prompt violates policy"}}`

	usageAny, apiErr := handleTokenHubImageV3Response(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, info)
	require.Nil(t, usageAny)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.True(t, types.IsSkipRetryError(apiErr))

	service.ApplyImageRetryPolicy(c, apiErr, apiErr.StatusCode)
	require.False(t, c.GetBool(service.ImageResultUnknownKey))
	service.PresentRelayErrorForUser(c, apiErr)
	require.Contains(t, apiErr.Error(), "输入文本未通过内容安全审核")

	t.Run("TokenHub OG policy violation returns 400 without unknown", func(t *testing.T) {
		ogRec := httptest.NewRecorder()
		ogC, _ := gin.CreateTestContext(ogRec)
		ogC.Request = httptest.NewRequest("POST", "/v1/media/tasks", nil)
		ogC.Request.Host = "beeftv.cn"
		ogC.Set(common.RequestIdKey, "req-test-og-1")
		ogBody := `{"error":{"code":"internal_server_error","message":"type:business, code:1002, msg:sensitive content detected"},"request_id":"up-og-1"}`
		_, ogErr := normalizeTokenHubOGResponse(ogC, &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(ogBody)),
		}, info)
		require.NotNil(t, ogErr)
		require.Equal(t, http.StatusBadRequest, ogErr.StatusCode)
		require.True(t, types.IsSkipRetryError(ogErr))
		service.ApplyImageRetryPolicy(ogC, ogErr, ogErr.StatusCode)
		require.False(t, ogC.GetBool(service.ImageResultUnknownKey))
		service.PresentRelayErrorForUser(ogC, ogErr)
		require.Contains(t, ogErr.Error(), "输入文本未通过内容安全审核")
		require.NotContains(t, ogErr.Error(), "type:business")
	})
}

func TestHyDirectImageUsesURLDeliveryAndRejectsUnsupportedMask(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("POST", "/v1/images/edits", nil)
	c.Request.Header.Set(service.MediaProtocolHeader, service.ManagedMediaProtocolV1)
	info := tokenHubImageTestInfo("hy-image-v3")
	adaptor := &DispatchAdaptor{}
	adaptor.Init(info)
	require.True(t, adaptor.SupportsDirectImageMedia(info))
	require.Error(t, adaptor.ValidateDirectImageMedia(info, &dto.ImageRequest{Mask: []byte(`"https://assets.example/mask"`)}))
	body := `{"created":1,"data":[{"url":"https://provider.example/one","revised_prompt":"cat"}],"tokenhub_usage":{"total_tokens":2345}}`
	usage, err := handleTokenHubImageV3Response(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, info)
	require.Nil(t, err)
	require.Equal(t, 2345, usage.(*dto.Usage).TotalTokens)
	require.Contains(t, recorder.Body.String(), `"url":"https://provider.example/one"`)
	require.NotContains(t, recorder.Body.String(), "b64_json")
}

func TestHyExplicitZeroSeedAndFalseReviseReachSupplierWire(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, wandImageV3Path, r.URL.Path)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var fields map[string]json.RawMessage
		require.NoError(t, common.Unmarshal(body, &fields))
		require.Equal(t, "0", string(fields["seed"]))
		require.Equal(t, "false", string(fields["revise"]))
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"message":"free fixture"}}`))
	}))
	defer server.Close()
	info := tokenHubImageTestInfo("hy-image-v3")
	info.ChannelBaseUrl = server.URL
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	a := &TokenHubAdaptor{}
	a.Init(info)
	request := dto.ImageRequest{Model: "hy-image-v3", Prompt: "test", Extra: map[string]json.RawMessage{"seed": json.RawMessage(`0`), "revise": json.RawMessage(`false`)}}
	converted, err := a.ConvertImageRequest(c, info, request)
	require.NoError(t, err)
	encoded, err := common.Marshal(converted)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, strings.NewReader(string(encoded)))
	require.NoError(t, err)
	require.NoError(t, response.(*http.Response).Body.Close())
	require.Equal(t, 1, calls)
}

func TestTokenHubImageChannelDirectDeliverySkipsCOSAndHonorsManagedOverride(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	const directURL = "https://aigc-output-image-1326893053.cos.ap-guangzhou.myqcloud.com/output/img-1.png"
	body := `{"created":1,"data":[{"url":"` + directURL + `"}],"tokenhub_usage":{"total_tokens":1000}}`

	t.Run("channel direct mode preserves upstream URL without COS", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		info := tokenHubImageTestInfo("hy-image-v3")
		info.ChannelSetting = dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect}

		usage, apiErr := handleTokenHubImageV3Response(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, info)
		require.Nil(t, apiErr)
		require.Equal(t, 1000, usage.(*dto.Usage).TotalTokens)
		require.True(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceDirect, recorder.Header().Get(service.DirectImageDeliveryHeader))
		require.Contains(t, recorder.Body.String(), directURL)
	})

	t.Run("explicit managed header overrides channel direct mode", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		c.Request.Header.Set(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		info := tokenHubImageTestInfo("hy-image-v3")
		info.ChannelSetting = dto.ChannelSettings{MediaDeliveryMode: dto.MediaDeliveryModeDirect}

		usage, apiErr := handleTokenHubImageV3Response(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, info)
		require.Nil(t, apiErr)
		require.Equal(t, 1000, usage.(*dto.Usage).TotalTokens)
		require.False(t, info.DirectImageDelivery)
		require.Equal(t, service.ImageDeliveryPreferenceManaged, recorder.Header().Get(service.DirectImageDeliveryHeader))
	})
}
