package tencent

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func vodTestInfo(base string) *relaycommon.RelayInfo {
	info := tokenHubImageTestInfo("vod/OG/image2_medium/1K")
	info.ApiKey = "vod|123|test-id|test-secret"
	info.ChannelBaseUrl = base
	info.PriceData = types.PriceData{UsePrice: true, ModelPrice: 0.1}
	return info
}
func TestVODImageSingleSubmitPollingAndPrice(t *testing.T) {
	service.InitHttpClient()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "poll error"}[fail], func(t *testing.T) {
			submits, polls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Contains(t, r.Header.Get("Authorization"), "Credential=test-id/")
				require.Contains(t, r.Header.Get("Authorization"), "/vod/tc3_request")
				require.Equal(t, "2018-07-17", r.Header.Get("X-TC-Version"))
				switch r.Header.Get("X-TC-Action") {
				case "CreateAigcImageTask":
					submits++
					var body map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &body))
					require.Equal(t, "OG", body["ModelName"])
					require.Equal(t, float64(123), body["SubAppId"])
					var ext struct{ AdditionalParameters string }
					require.NoError(t, common.UnmarshalJsonStr(body["ExtInfo"].(string), &ext))
					require.JSONEq(t, `{"size":"1024x1024"}`, ext.AdditionalParameters)
					io.WriteString(w, `{"Response":{"TaskId":"original-task","RequestId":"submit-request"}}`)
				case "DescribeTaskDetail":
					polls++
					var body map[string]any
					require.NoError(t, common.DecodeJson(r.Body, &body))
					require.Equal(t, "original-task", body["TaskId"])
					if fail {
						w.WriteHeader(502)
						io.WriteString(w, "poll connection failed")
						return
					}
					if polls == 1 {
						io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"PROCESSING"}}}`)
						return
					}
					io.WriteString(w, `{"Response":{"RequestId":"poll-request","AigcImageTask":{"Status":"FINISH","ErrCode":0,"Output":{"FileInfos":[{"FileUrl":"https://media.example/one.png"},{"FileUrl":"https://media.example/two.png"}]}}}}`)
				default:
					t.Errorf("unexpected action")
				}
			}))
			defer server.Close()
			info := vodTestInfo(server.URL)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			adaptor := &VODImageAdaptor{}
			adaptor.Init(info)
			adaptor.pollInterval = time.Millisecond
			if fail {
				adaptor.pollTimeout = 30 * time.Millisecond
			}
			converted, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cat", Size: "1024x1024", N: common.GetPointer(uint(2))})
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			response, err := adaptor.DoRequest(c, info, strings.NewReader(string(body)))
			require.NoError(t, err)
			usage, apiErr := adaptor.DoResponse(c, response.(*http.Response), info)
			require.Equal(t, 1, submits)
			if fail {
				require.Nil(t, usage)
				require.NotNil(t, apiErr)
				require.True(t, types.IsSkipRetryError(apiErr))
				require.Contains(t, apiErr.Error(), "original-task")
				service.ApplyImageRetryPolicy(c, apiErr, 200)
				require.True(t, c.GetBool(service.ImageResultUnknownKey))
				require.Empty(t, recorder.Body.String())
			} else {
				require.Nil(t, apiErr)
				require.Equal(t, 1, usage.(*dto.Usage).PromptTokens)
				require.Equal(t, float64(2), info.PriceData.OtherRatios["n"])
				require.Contains(t, recorder.Body.String(), `"task_id":"original-task"`)
			}
		})
	}
}

func TestVODCustomImageDimensionsStayWithinConfiguredPriceTier(t *testing.T) {
	for _, tt := range []struct {
		size, tier, want string
		invalid          bool
	}{
		{"", "1K", "", false},
		{" 1k ", "1K", "", false},
		{"1024X1024", "1K", "1024x1024", false},
		{"1536x1024", "1K", "1536x1024", false},
		{"2560x1440", "2K", "2560x1440", false},
		{"3840x2160", "4K", "3840x2160", false},
		{"1536x1536", "1K", "", true},
		{"1024x1024", "2K", "", true},
		{"1K", "2K", "", true},
		{"auto", "1K", "", true},
		{"1025x1024", "1K", "", true},
	} {
		t.Run(tt.size+"/"+tt.tier, func(t *testing.T) {
			info := vodTestInfo(vodImageBaseURL)
			info.UpstreamModelName = "vod/OG/image2_low/" + tt.tier
			body, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat", Size: tt.size})
			if tt.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			wire := decodeJSONMap(t, body)
			require.Equal(t, tt.tier, wire["OutputConfig"].(map[string]any)["Resolution"])
			if tt.want == "" {
				require.NotContains(t, wire, "ExtInfo")
				return
			}
			var ext struct{ AdditionalParameters string }
			var parameters struct{ Size string }
			require.NoError(t, common.UnmarshalJsonStr(wire["ExtInfo"].(string), &ext))
			require.NoError(t, common.UnmarshalJsonStr(ext.AdditionalParameters, &parameters))
			require.Equal(t, tt.want, parameters.Size)
		})
	}
	for _, tt := range []struct {
		version, tier string
		invalid       bool
	}{
		{"image2.5_flare_low", "1K", false},
		{"image2.6_flare_low", "1K", false},
		{"image2.6_flare_low", "2K", true},
		{"image2.6_flare_low", "4K", true},
		{"image2_low", "1K", true},
	} {
		t.Run("auto/"+tt.version+"/"+tt.tier, func(t *testing.T) {
			info := vodTestInfo(vodImageBaseURL)
			info.UpstreamModelName = "vod/OG/" + tt.version + "/" + tt.tier
			body, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat", Size: "auto", Background: []byte(`"transparent"`)})
			if tt.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			wire := decodeJSONMap(t, body)
			require.Equal(t, "1K", wire["OutputConfig"].(map[string]any)["Resolution"])
			var ext struct{ AdditionalParameters string }
			require.NoError(t, common.UnmarshalJsonStr(wire["ExtInfo"].(string), &ext))
			require.JSONEq(t, `{"size":"auto","background":"transparent"}`, ext.AdditionalParameters)
		})
	}
	// Verify gif + auto on 1K VOD OG 2.6 succeeds and drops size/Resolution consistently with explicit 1K sizes.
	gifInfo := vodTestInfo(vodImageBaseURL)
	gifInfo.UpstreamModelName = "vod/OG/image2.6_flare_low/1K"
	gifBody, err := (&VODImageAdaptor{}).ConvertImageRequest(nil, gifInfo, dto.ImageRequest{Prompt: "cat", Size: "auto", OutputFormat: []byte(`"gif"`)})
	require.NoError(t, err)
	gifWire := decodeJSONMap(t, gifBody)
	require.NotContains(t, gifWire["OutputConfig"].(map[string]any), "Resolution")
}

func TestVODCustomSizeOverridesAreRejectedBeforeDispatch(t *testing.T) {
	submits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		submits++
		io.WriteString(w, `{"Response":{"Error":{"Code":"UnexpectedSubmit"}}}`)
	}))
	defer server.Close()
	for _, extInfo := range []string{"", `not json`, `{"AdditionalParameters":"{\"size\":\"1536x1536\"}"}`} {
		info := vodTestInfo(server.URL)
		a := &VODImageAdaptor{}
		a.Init(info)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
		converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cat", Size: "1024x1024"})
		require.NoError(t, err)
		body := converted.(map[string]any)
		body["ExtInfo"] = extInfo
		encoded, err := common.Marshal(body)
		require.NoError(t, err)
		_, err = a.DoRequest(c, info, strings.NewReader(string(encoded)))
		var safe *service.OnlineExperienceSafeChannelRetryError
		require.True(t, errors.As(err, &safe))
		require.ErrorContains(t, safe.Cause, "requested image size")
	}
	require.Zero(t, submits)
}

func TestVODImageRejectsBeforeSending(t *testing.T) {
	adaptor := &VODImageAdaptor{}
	info := vodTestInfo(vodImageBaseURL)
	info.PriceData.UsePrice = false
	_, err := adaptor.ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat"})
	require.ErrorContains(t, err, "explicit per-image price")
	info.PriceData.UsePrice = true
	_, err = adaptor.ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat", Size: "4K"})
	require.ErrorContains(t, err, "configured VOD resolution")
	_, err = adaptor.ConvertImageRequest(nil, info, dto.ImageRequest{Prompt: "cat", Quality: "high"})
	require.ErrorContains(t, err, "model version")
	info.RelayMode = relayconstant.RelayModeChatCompletions
	_, err = adaptor.GetRequestURL(info)
	require.Error(t, err)
}

func TestVODUnknownStatusAndCancellationNeverDeliverOrResubmit(t *testing.T) {
	service.InitHttpClient()
	for _, mode := range []string{"unknown status", "query deadline"} {
		t.Run(mode, func(t *testing.T) {
			submits := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
					submits++
					io.WriteString(w, `{"Response":{"TaskId":"original-task"}}`)
					return
				}
				if mode == "query deadline" {
					select {
					case <-r.Context().Done():
					case <-time.After(time.Second):
					}
					return
				}
				io.WriteString(w, `{"Response":{"AigcImageTask":{"Status":"NEW_VENDOR_STATUS","Output":{"FileInfos":[{"FileUrl":"https://example/image.png"}]}}}}`)
			}))
			defer server.Close()
			info := vodTestInfo(server.URL)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			adaptor := &VODImageAdaptor{}
			adaptor.Init(info)
			adaptor.pollInterval = time.Millisecond
			adaptor.pollTimeout = 20 * time.Millisecond
			converted, err := adaptor.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cat"})
			require.NoError(t, err)
			body, err := common.Marshal(converted)
			require.NoError(t, err)
			response, err := adaptor.DoRequest(c, info, strings.NewReader(string(body)))
			require.NoError(t, err)
			usage, apiErr := adaptor.DoResponse(c, response.(*http.Response), info)
			require.Nil(t, usage)
			require.NotNil(t, apiErr)
			require.True(t, types.IsSkipRetryError(apiErr))
			require.Contains(t, apiErr.Error(), "original-task")
			require.Empty(t, recorder.Body.String())
			require.Equal(t, 1, submits)
		})
	}
}

func TestVODQueryErrorRetainsDiagnosticsWithoutAuthorizingResubmit(t *testing.T) {
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TC-Action") == "CreateAigcImageTask" {
			io.WriteString(w, `{"Response":{"TaskId":"original-task","RequestId":"submit-id"}}`)
			return
		}
		io.WriteString(w, `{"Response":{"RequestId":"query-error-id","Error":{"Code":"AuthFailure","Message":"query unavailable"}}}`)
	}))
	defer server.Close()
	info := vodTestInfo(server.URL)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	a := &VODImageAdaptor{}
	a.Init(info)
	a.pollInterval = time.Millisecond
	converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{Prompt: "cat"})
	require.NoError(t, err)
	body, err := common.Marshal(converted)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, strings.NewReader(string(body)))
	require.NoError(t, err)
	usage, apiErr := a.DoResponse(c, response.(*http.Response), info)
	require.Nil(t, usage)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Contains(t, apiErr.RawError(), "AuthFailure")
	require.Contains(t, apiErr.RawError(), "query-error-id")
	service.ApplyImageRetryPolicy(c, apiErr, apiErr.StatusCode)
	service.PresentRelayErrorForUser(c, apiErr)
	require.Contains(t, apiErr.Error(), "original-task")
	require.Contains(t, apiErr.Error(), "query-error-id")
	require.Contains(t, apiErr.RawError(), "AuthFailure")
}

func TestVODSignatureHeadersCannotBeOverridden(t *testing.T) {
	info := vodTestInfo(vodImageBaseURL)
	info.HeadersOverride = map[string]interface{}{"X-TC-Action": "AnotherBillableAction"}
	a := &VODImageAdaptor{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	_, err := a.call(c, info, "CreateAigcImageTask", []byte(`{}`))
	var safe *service.OnlineExperienceSafeChannelRetryError
	require.True(t, errors.As(err, &safe))
	require.ErrorContains(t, safe.Cause, "signature headers cannot be overridden")
}

func TestVODImage26GIFAndSVGAndComplexityWire(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)

	// 1. GIF on image2.6_sunburst_low/1K omits Resolution & size and sets frame_count + frame_duration_ms.
	info := vodTestInfo(vodImageBaseURL)
	info.UpstreamModelName = "vod/OG/image2.6_sunburst_low/1K"
	var gifReq dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gpt-image-2.6-sunburst","prompt":"running shiba","size":"1024x1024","output_format":"gif","frame_count":9,"frame_duration_ms":200}`), &gifReq))
	a := &VODImageAdaptor{}
	a.Init(info)
	converted, err := a.ConvertImageRequest(c, info, gifReq)
	require.NoError(t, err)
	bodyMap := converted.(map[string]any)
	outCfg := bodyMap["OutputConfig"].(map[string]any)
	require.NotContains(t, outCfg, "Resolution")
	require.NotContains(t, outCfg, "OutputFormat")
	var ext struct{ AdditionalParameters string }
	require.NoError(t, common.UnmarshalJsonStr(bodyMap["ExtInfo"].(string), &ext))
	var params map[string]any
	require.NoError(t, common.UnmarshalJsonStr(ext.AdditionalParameters, &params))
	require.Equal(t, "gif", params["output_format"])
	require.Equal(t, float64(9), params["frame_count"])
	require.Equal(t, float64(200), params["frame_duration_ms"])
	require.NotContains(t, params, "size")
	recCfg, err := a.ImageRecoveryConfig(info)
	require.NoError(t, err)
	require.Equal(t, "gif", recCfg.OutputFormat)

	// 2. SVG on image2.6_sunburst_low/1K populates default svg config and complexity.
	var svgReq dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"model":"gpt-image-2.6-sunburst","prompt":"vector logo","size":"1280x720","output_format":"svg","complexity":"high"}`), &svgReq))
	a2 := &VODImageAdaptor{}
	a2.Init(info)
	convertedSVG, err := a2.ConvertImageRequest(c, info, svgReq)
	require.NoError(t, err)
	bodySVG := convertedSVG.(map[string]any)
	require.NoError(t, common.UnmarshalJsonStr(bodySVG["ExtInfo"].(string), &ext))
	params = nil
	require.NoError(t, common.UnmarshalJsonStr(ext.AdditionalParameters, &params))
	require.Equal(t, "svg", params["output_format"])
	require.Equal(t, "high", params["complexity"])
	require.Equal(t, "1280x720", params["size"])
	svgMap := params["svg"].(map[string]any)
	require.Equal(t, "gpt-6.1-terra", svgMap["model"])
	require.Equal(t, "medium", svgMap["reasoning"].(map[string]any)["effort"])

	// 3. Rejections on 2.5 or invalid parameters.
	info25 := vodTestInfo(vodImageBaseURL)
	info25.UpstreamModelName = "vod/OG/image2.5_sunburst_low/1K"
	_, err = (&VODImageAdaptor{}).ConvertImageRequest(c, info25, gifReq)
	require.Error(t, err)
	info2K := vodTestInfo(vodImageBaseURL)
	info2K.UpstreamModelName = "vod/OG/image2.6_sunburst_low/2K"
	var gif2K dto.ImageRequest
	require.NoError(t, common.Unmarshal([]byte(`{"prompt":"cat","output_format":"gif"}`), &gif2K))
	_, err = (&VODImageAdaptor{}).ConvertImageRequest(c, info2K, gif2K)
	require.ErrorContains(t, err, "1K")
	for _, bad := range []string{
		`{"prompt":"cat","output_format":"gif","frame_count":1}`,
		`{"prompt":"cat","output_format":"gif","frame_count":17}`,
		`{"prompt":"cat","output_format":"gif","frame_duration_ms":15}`,
		`{"prompt":"cat","output_format":"png","frame_count":9}`,
		`{"prompt":"cat","output_format":"png","svg":{"model":"gpt-6.1-terra"}}`,
		`{"prompt":"cat","output_format":"svg","svg":{"reasoning":{"effort":"ultra"}}}`,
		`{"prompt":"cat","complexity":"ultra"}`,
		`{"prompt":"cat","output_format":"gif","background":"transparent"}`,
		`{"prompt":"cat","output_format":"svg","background":"transparent"}`,
	} {
		var req dto.ImageRequest
		require.NoError(t, common.Unmarshal([]byte(bad), &req))
		_, err := (&VODImageAdaptor{}).ConvertImageRequest(c, info, req)
		require.Error(t, err, bad)
	}
}

func TestVODOGToVega20ProRouting(t *testing.T) {
	cases := []struct {
		name         string
		ogVersion    string
		res          string
		customSize   string
		files, masks int
		format       string
		complexity   string
		wantOK       bool
		wantVersion  string
	}{
		{"2.6 low 1K t2i routes", "image2.6_flare_low", "1K", "", 0, 0, "", "", true, "2.0-pro-fast-low"},
		{"2.6 med 1K t2i routes", "image2.6_flare_medium", "1K", "", 0, 0, "", "", true, "2.0-pro-fast-medium"},
		{"2.6 med 2K sunburst routes", "image2.6_sunburst_medium", "2K", "", 0, 0, "", "", true, "2.0-pro-precise-medium"},
		{"2.5 low 1K t2i stays OG", "image2.5_flare_low", "1K", "", 0, 0, "", "", false, ""},
		{"2.5 med 1K t2i stays OG", "image2.5_flare_medium", "1K", "", 0, 0, "", "", false, ""},
		{"2.5 med 2K t2i stays OG", "image2.5_flare_medium", "2K", "", 0, 0, "", "", false, ""},
		{"2.5 high 1K t2i stays OG", "image2.5_flare_high", "1K", "", 0, 0, "", "", false, ""},
		{"2.6 high 1K t2i stays OG", "image2.6_flare_high", "1K", "", 0, 0, "", "", false, ""},
		{"2.5 high 2K t2i routes", "image2.5_flare_high", "2K", "", 0, 0, "", "", true, "2.0-pro-fast-high"},
		{"2.6 high 4K t2i routes", "image2.6_sunburst_high", "4K", "", 0, 0, "", "", true, "2.0-pro-precise-high"},
		{"2.5 xhigh 1K t2i routes", "image2.5_flare_xhigh", "1K", "", 0, 0, "", "", true, "2.0-pro-fast-xhigh"},
		{"2.5 max 1K t2i routes", "image2.5_flare_max", "1K", "", 0, 0, "", "", true, "2.0-pro-fast-max"},
		{"2.5 low 1K i2i routes", "image2.5_flare_low", "1K", "", 1, 0, "", "", true, "2.0-pro-fast-low"},
		{"2.5 med 1K 6 refs routes", "image2.5_sunburst_medium", "1K", "", 6, 0, "", "", true, "2.0-pro-precise-medium"},
		{"7 refs stays OG", "image2.6_flare_medium", "2K", "", 7, 0, "", "", false, ""},
		{"mask stays OG", "image2.6_flare_medium", "2K", "", 2, 1, "", "", false, ""},
		{"auto size stays OG", "image2.6_flare_medium", "1K", "auto", 1, 0, "", "", false, ""},
		{"gif stays OG", "image2.6_flare_low", "1K", "", 0, 0, "gif", "", false, ""},
		{"svg stays OG", "image2.6_flare_low", "1K", "", 0, 0, "svg", "", false, ""},
		{"default complexity medium routes", "image2.6_flare_medium", "1K", "", 0, 0, "png", "medium", true, "2.0-pro-fast-medium"},
		{"explicit complexity high stays OG", "image2.6_flare_medium", "1K", "", 0, 0, "png", "high", false, ""},
		{"explicit complexity low stays OG", "image2.6_flare_medium", "1K", "", 0, 0, "png", "low", false, ""},
		{"legacy image2 stays OG", "image2_medium", "1K", "", 1, 0, "", "", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := vodOGToVega20ProVersion(tc.ogVersion, tc.res, tc.customSize, tc.files, tc.masks, tc.format, tc.complexity)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantVersion, got)
		})
	}

	// End-to-end ConvertImageRequest checks: non-routed call without Init() still sets ModelName="OG",
	// and transparent background routes to wand-vega-image with png + background=transparent.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)

	infoOG := vodTestInfo(vodImageBaseURL)
	infoOG.UpstreamModelName = "vod/OG/image2.5_flare_low/1K"
	rawOG, err := (&VODImageAdaptor{}).ConvertImageRequest(c, infoOG, dto.ImageRequest{Prompt: "cat"})
	require.NoError(t, err)
	wireOG := rawOG.(map[string]any)
	require.Equal(t, "OG", wireOG["ModelName"])
	require.Equal(t, "image2.5_flare_low", wireOG["ModelVersion"])

	infoVega := vodTestInfo(vodImageBaseURL)
	infoVega.UpstreamModelName = "vod/OG/image2.6_flare_medium/1K"
	rawVega, err := (&VODImageAdaptor{}).ConvertImageRequest(c, infoVega, dto.ImageRequest{Prompt: "cat", Background: []byte(`"transparent"`)})
	require.NoError(t, err)
	wireVega := rawVega.(map[string]any)
	require.Equal(t, "wand-vega-image", wireVega["ModelName"])
	require.Equal(t, "2.0-pro-fast-medium", wireVega["ModelVersion"])
	require.Equal(t, "png", wireVega["OutputConfig"].(map[string]any)["OutputFormat"])
	var ext struct{ AdditionalParameters string }
	require.NoError(t, common.UnmarshalJsonStr(wireVega["ExtInfo"].(string), &ext))
	require.JSONEq(t, `{"background":"transparent"}`, ext.AdditionalParameters)

	// Default complexity="medium" injected by desktop clients still routes on OG 2.6.
	rawDefaultCx, err := (&VODImageAdaptor{}).ConvertImageRequest(c, infoVega, dto.ImageRequest{Prompt: "cat", Complexity: []byte(`"medium"`)})
	require.NoError(t, err)
	wireDefaultCx := rawDefaultCx.(map[string]any)
	require.Equal(t, "wand-vega-image", wireDefaultCx["ModelName"])
	require.Equal(t, "2.0-pro-fast-medium", wireDefaultCx["ModelVersion"])
	var extCx struct{ AdditionalParameters string }
	require.NoError(t, common.UnmarshalJsonStr(wireDefaultCx["ExtInfo"].(string), &extCx))
	require.JSONEq(t, `{"complexity":"medium"}`, extCx.AdditionalParameters)

	// Kill switch disables routing cleanly without deploy.
	t.Setenv("VOD_OG_TO_VEGA20PRO", "false")
	rawOff, err := (&VODImageAdaptor{}).ConvertImageRequest(c, infoVega, dto.ImageRequest{Prompt: "cat"})
	require.NoError(t, err)
	require.Equal(t, "OG", rawOff.(map[string]any)["ModelName"])
	require.Equal(t, "image2.6_flare_medium", rawOff.(map[string]any)["ModelVersion"])
	t.Setenv("VOD_OG_TO_VEGA20PRO", "")

	// Global market never uses domestic CNY cost table routing.
	infoGlobal := vodTestInfo(vodImageBaseURL)
	infoGlobal.UpstreamModelName = "vod/OG/image2.6_flare_medium/1K"
	infoGlobal.WalletMarket = "global"
	rawGlobal, err := (&VODImageAdaptor{}).ConvertImageRequest(c, infoGlobal, dto.ImageRequest{Prompt: "cat"})
	require.NoError(t, err)
	require.Equal(t, "OG", rawGlobal.(map[string]any)["ModelName"])
	require.Equal(t, "image2.6_flare_medium", rawGlobal.(map[string]any)["ModelVersion"])

	// Exhaustive cost invariant: every routed combo must be strictly cheaper than OG list cost.
	for _, fam := range []string{"image2.5_flare", "image2.5_sunburst", "image2.6_flare", "image2.6_sunburst"} {
		for _, q := range []string{"low", "medium", "high", "xhigh", "max"} {
			for res, idx := range map[string]int{"1K": 0, "2K": 1, "4K": 2} {
				for _, refs := range []int{0, 1, 6} {
					ogBase := vodOG25ListPrices[q][idx]
					if strings.HasPrefix(fam, "image2.6_") {
						if ov, ok := vodOG26PriceOverrides[q]; ok {
							ogBase = ov[idx]
						}
					}
					ogTotal := ogBase + float64(refs)*vodOGInputImageCNY
					vegaTotal := vodOG25ListPrices[q][idx]*vodVega20ProRelativePrice + float64(refs)*vodVegaInputImageCNY
					if refs == 0 {
						vegaTotal += vodVegaInputTextCNY
					}
					_, routed := vodOGToVega20ProVersion(fam+"_"+q, res, "", refs, 0, "", "")
					require.Equal(t, vegaTotal < ogTotal, routed, "%s_%s/%s refs=%d", fam, q, res, refs)
				}
			}
		}
	}
}
