package klingv4

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestKlingV4ImageAdaptorEndToEndAndRecovery(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	var pollCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer api-key-kling-img", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == KlingImageCreatePath:
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			contents := body["contents"].([]any)
			require.Len(t, contents, 2)
			require.Equal(t, "refer_image", contents[1].(map[string]any)["type"])
			require.Equal(t, "image_1", contents[1].(map[string]any)["id"])
			settings := body["settings"].(map[string]any)
			require.Equal(t, "8k", settings["resolution"])
			require.Equal(t, "3:4", settings["aspect_ratio"])
			require.Equal(t, "single", settings["result_type"])
			require.Equal(t, float64(1), settings["n"])
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","request_id":"req_1","data":{"id":"img_task_1","status":"submitted"}}`))
		case r.Method == http.MethodGet && r.URL.Path == KlingTasksPath:
			require.Equal(t, "img_task_1", r.URL.Query().Get("task_ids"))
			n := pollCalls.Add(1)
			if n == 1 {
				_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":[{"id":"img_task_1","status":"processing"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","request_id":"req_2","data":[{"id":"img_task_1","status":"succeeded","outputs":[{"type":"image","id":"o1","url":"https://p2-fdl.klingai.com/out8k.png"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	info := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingImage40Model,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "api-key-kling-img",
			ChannelBaseUrl:    srv.URL,
			UpstreamModelName: constant.KlingImage40Model,
		},
		PriceData: types.PriceData{
			UsePrice:   true,
			ModelPrice: 1.0,
			ImagePricing: &types.ImagePricing{
				Model:          constant.KlingImage40Model,
				Quality:        "standard",
				Resolution:     "8K",
				OutputCount:    1,
				ReferenceCount: 1,
				OutputPrice:    1.0,
				ReferencePrice: 0.02,
			},
		},
	}

	adaptor := &Adaptor{}
	adaptor.Init(info)
	adaptor.pollInterval = 5 * time.Millisecond
	adaptor.pollTimeout = 5 * time.Second

	require.True(t, adaptor.RequiresImageRequestConversion(info))
	require.True(t, adaptor.SupportsDirectImageMedia(info))

	n := uint(1)
	req := dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "以 @image_1 为主角生成 8K 竖版海报",
		Size:   "8K",
		N:      &n,
		Image:  json.RawMessage(`["https://assets.example.com/ref.png"]`),
		Extra:  map[string]json.RawMessage{"aspect_ratio": json.RawMessage(`"3:4"`)},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)

	converted, err := adaptor.ConvertImageRequest(c, info, req)
	require.NoError(t, err)
	payload, err := common.Marshal(converted)
	require.NoError(t, err)

	// Contract guard rejects tampered resolution
	tampered := bytes.ReplaceAll(payload, []byte(`"8k"`), []byte(`"2k"`))
	require.Error(t, verifyKlingImageBodyContract(tampered, adaptor.pricedContract, adaptor.isLongImage))

	rawResp, err := adaptor.DoRequest(c, info, bytes.NewReader(payload))
	require.NoError(t, err)
	httpResp, ok := rawResp.(*http.Response)
	require.True(t, ok)

	normalized, definitive, apiErr := adaptor.NormalizeRecoveryResult(c, httpResp, info)
	require.Nil(t, apiErr)
	require.False(t, definitive)
	defer normalized.Body.Close()

	body, err := io.ReadAll(normalized.Body)
	require.NoError(t, err)
	var out struct {
		TaskID string              `json:"task_id"`
		Data   []map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &out))
	require.Equal(t, "img_task_1", out.TaskID)
	require.Len(t, out.Data, 1)
	require.Equal(t, "https://p2-fdl.klingai.com/out8k.png", out.Data[0]["url"])

	// Recovery path via QueryKlingV4ImageTask
	recCfg, err := adaptor.ImageRecoveryConfig(info)
	require.NoError(t, err)
	task := &model.Task{
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "img_task_1",
			ImageRecovery:  &recCfg,
		},
	}
	ch := &model.Channel{Id: 1, Type: constant.ChannelTypeKlingV4, Key: "api-key-kling-img"}
	recoveredBody, recAPIErr, recErr := QueryKlingV4ImageTask(context.Background(), task, ch)
	require.NoError(t, recErr)
	require.Nil(t, recAPIErr)
	require.Contains(t, string(recoveredBody), "https://p2-fdl.klingai.com/out8k.png")
}

func TestKlingV4ImageDefinitiveCreateAndTaskFailure(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	adaptor := &Adaptor{outputCount: 1}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

	// Code 1303 concurrency rejection -> 429 retryable (definitive=false so durableSyncImage can fail over)
	resp1303 := klingImageEnvelopeResponse(klingImageResultEnvelope{
		Create: &klingImageCreateEnvelope{Code: KlingConcurrencyLimitCode, Message: "parallel task over resource pack limit"},
	})
	_, definitive, apiErr := adaptor.NormalizeRecoveryResult(c, resp1303, nil)
	require.False(t, definitive)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
	require.False(t, types.IsSkipRetryError(apiErr))

	// Explicit 400 create rejection -> definitive=true
	resp400 := klingImageEnvelopeResponse(klingImageResultEnvelope{
		Create: &klingImageCreateEnvelope{Code: 1201, Message: "invalid aspect_ratio"},
	})
	_, definitive, apiErr = adaptor.NormalizeRecoveryResult(c, resp400, nil)
	require.True(t, definitive)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)

	// Task failed with nested error.message -> definitive=true
	respFailed := klingImageEnvelopeResponse(klingImageResultEnvelope{
		TaskID: "img_task_fail",
		Poll: &klingImagePollEnvelope{
			Code:    0,
			Message: "SUCCEED",
			Data: []klingImageTaskItem{{
				ID:     "img_task_fail",
				Status: "failed",
				Error: &struct {
					Code    any    `json:"code"`
					Message string `json:"message"`
				}{Code: "SAFETY", Message: "prompt rejected by moderation"},
			}},
		},
	})
	_, definitive, apiErr = adaptor.NormalizeRecoveryResult(c, respFailed, nil)
	require.True(t, definitive)
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "prompt rejected by moderation")

	// Unknown result -> definitive=false (never refund!)
	_, definitive, apiErr = adaptor.NormalizeRecoveryResult(c, klingImageUnknownResponse("img_task_unk"), nil)
	require.False(t, definitive)
	require.NotNil(t, apiErr)

	// HTTP 502 JSON error during create must return unknown error (never definitive refund)
	srv502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"code":502,"message":"bad gateway"}`))
	}))
	defer srv502.Close()

	info502 := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingImage40Model,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "api-key-kling-502",
			ChannelBaseUrl:    srv502.URL,
			UpstreamModelName: constant.KlingImage40Model,
		},
		PriceData: types.PriceData{
			UsePrice:   true,
			ModelPrice: 0.4,
			ImagePricing: &types.ImagePricing{
				Model:          constant.KlingImage40Model,
				Quality:        "standard",
				Resolution:     "2K",
				OutputCount:    1,
				ReferenceCount: 0,
				OutputPrice:    0.4,
			},
		},
	}
	a502 := &Adaptor{}
	a502.Init(info502)
	converted, convErr := a502.ConvertImageRequest(c, info502, dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "test"})
	require.NoError(t, convErr)
	rawPayload, _ := common.Marshal(converted)
	respVal, reqErr := a502.DoRequest(c, info502, bytes.NewReader(rawPayload))
	require.Error(t, reqErr)
	require.Nil(t, respVal)

	// ReferenceCount mismatch in ConvertImageRequest must fail closed
	_, convErr = a502.ConvertImageRequest(c, info502, dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "ref mismatch",
		Image:  json.RawMessage(`["https://assets.example.com/ref.png"]`),
	})
	require.ErrorContains(t, convErr, "reference count")

	// looksLikeKlingDownloadError must not match bare "image" moderation copy
	require.False(t, looksLikeKlingDownloadError([]byte(`{"code":1301,"message":"image blocked by content moderation"}`)))
	require.True(t, looksLikeKlingDownloadError([]byte(`{"code":1201,"message":"failed to download image from url"}`)))

	// All official 429 failover codes (1100, 1101, 1102, 1302, 1303, 1304) map to retryable 429
	for _, code := range []int{1100, 1101, 1102, 1302, 1303, 1304} {
		respCode := klingImageEnvelopeResponse(klingImageResultEnvelope{
			Create: &klingImageCreateEnvelope{Code: code, Message: "upstream limit"},
		})
		_, def, errCode := adaptor.NormalizeRecoveryResult(c, respCode, nil)
		require.False(t, def, "code=%d must not be definitive", code)
		require.NotNil(t, errCode)
		require.Equal(t, http.StatusTooManyRequests, errCode.StatusCode, "code=%d", code)
		require.False(t, types.IsSkipRetryError(errCode), "code=%d", code)
	}

	// Official 5xx business codes (5000, 5001, 5002) even on HTTP 200 must return unknown error (never refund)
	srv5000 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":5002,"message":"internal timeout"}`))
	}))
	defer srv5000.Close()
	info5000 := *info502
	meta5000 := *info502.ChannelMeta
	meta5000.ChannelBaseUrl = srv5000.URL
	info5000.ChannelMeta = &meta5000
	a5000 := &Adaptor{}
	a5000.Init(&info5000)
	conv5000, err := a5000.ConvertImageRequest(c, &info5000, dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "test 5002"})
	require.NoError(t, err)
	raw5000, _ := common.Marshal(conv5000)
	respVal, reqErr = a5000.DoRequest(c, &info5000, bytes.NewReader(raw5000))
	require.ErrorContains(t, reqErr, "5002")
	require.Nil(t, respVal)

	// HTTP 429 with non-enumerated business code normalizes to retryable 429 failover
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":429,"message":"generic rate limit"}`))
	}))
	defer srv429.Close()
	info429 := *info502
	meta429 := *info502.ChannelMeta
	meta429.ChannelBaseUrl = srv429.URL
	info429.ChannelMeta = &meta429
	a429 := &Adaptor{}
	a429.Init(&info429)
	conv429, err := a429.ConvertImageRequest(c, &info429, dto.ImageRequest{Model: constant.KlingImage40Model, Prompt: "test 429"})
	require.NoError(t, err)
	raw429, _ := common.Marshal(conv429)
	respVal, reqErr = a429.DoRequest(c, &info429, bytes.NewReader(raw429))
	require.NoError(t, reqErr)
	_, def429, apiErr429 := a429.NormalizeRecoveryResult(c, respVal.(*http.Response), &info429)
	require.False(t, def429)
	require.NotNil(t, apiErr429)
	require.Equal(t, http.StatusTooManyRequests, apiErr429.StatusCode)
	require.False(t, types.IsSkipRetryError(apiErr429))

	// Upstream auth code 1000 desensitizes to HTTP 502 (not client 400)
	resp1000 := klingImageEnvelopeResponse(klingImageResultEnvelope{
		Create: &klingImageCreateEnvelope{Code: 1000, Message: "upstream bearer token invalid"},
	})
	_, def1000, apiErr1000 := adaptor.NormalizeRecoveryResult(c, resp1000, nil)
	require.True(t, def1000)
	require.NotNil(t, apiErr1000)
	require.Equal(t, http.StatusBadGateway, apiErr1000.StatusCode)
	require.NotContains(t, apiErr1000.Error(), "bearer token invalid")
}

func TestKlingLongImage40AndElementReferences(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	var seenPath string
	var seenBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost:
			seenPath = r.URL.Path
			require.NoError(t, json.NewDecoder(r.Body).Decode(&seenBody))
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","request_id":"req_long_1","data":{"id":"long_task_1","status":"submitted"}}`))
		case r.Method == http.MethodGet && r.URL.Path == KlingTasksPath:
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","request_id":"req_long_2","data":[{"id":"long_task_1","status":"succeeded","outputs":[{"type":"image","url":"https://p2-fdl.klingai.com/long.png"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Ecommerce long image (medium, 2K, 2 refer_images)
	infoLong := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingLongImage40Model,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "api-key-kling-long",
			ChannelBaseUrl:    srv.URL,
			UpstreamModelName: constant.KlingLongImage40Model,
		},
		PriceData: types.PriceData{
			UsePrice:   true,
			ModelPrice: 3.5,
			ImagePricing: &types.ImagePricing{
				Model:          constant.KlingLongImage40Model,
				Quality:        "ecommerce_medium",
				Resolution:     "2K",
				OutputCount:    1,
				ReferenceCount: 2,
				OutputPrice:    3.5,
				ReferencePrice: 0.02,
			},
		},
	}
	aLong := &Adaptor{}
	aLong.Init(infoLong)
	aLong.pollInterval = 5 * time.Millisecond
	aLong.pollTimeout = 5 * time.Second
	reqURL, err := aLong.GetRequestURL(infoLong)
	require.NoError(t, err)
	require.Equal(t, srv.URL+KlingLongImageCreatePath, reqURL)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)
	conv, err := aLong.ConvertImageRequest(c, infoLong, dto.ImageRequest{
		Model:  constant.KlingLongImage40Model,
		Prompt: "为 @image_1 和 @image_2 设计完整电商详情页长图",
		Size:   "2K",
		Image:  json.RawMessage(`["https://a.example/p1.png","https://a.example/p2.png"]`),
		Extra: map[string]json.RawMessage{
			"skill":  json.RawMessage(`"ecommerce"`),
			"length": json.RawMessage(`"medium"`),
		},
	})
	require.NoError(t, err)
	payload, _ := common.Marshal(conv)
	// Tampering length from medium -> long must be blocked by contract guard
	tamperedLong := bytes.ReplaceAll(payload, []byte(`"medium"`), []byte(`"long"`))
	require.Error(t, verifyKlingImageBodyContract(tamperedLong, aLong.pricedContract, true))

	rawResp, err := aLong.DoRequest(c, infoLong, bytes.NewReader(payload))
	require.NoError(t, err)
	require.Equal(t, KlingLongImageCreatePath, seenPath)
	settings := seenBody["settings"].(map[string]any)
	require.Equal(t, "ecommerce", settings["skill"])
	require.Equal(t, "medium", settings["length"])
	require.Equal(t, "2k", settings["resolution"])
	norm, _, apiErr := aLong.NormalizeRecoveryResult(c, rawResp.(*http.Response), infoLong)
	require.Nil(t, apiErr)
	_ = norm.Body.Close()

	// 2. Webpage long image (style_refer_image + subject_refer_image, no length)
	infoWeb := *infoLong
	infoWeb.PriceData.ModelPrice = 3.8
	infoWeb.PriceData.ImagePricing = &types.ImagePricing{
		Model:          constant.KlingLongImage40Model,
		Quality:        "webpage",
		Resolution:     "2K",
		OutputCount:    1,
		ReferenceCount: 2,
		OutputPrice:    3.8,
		ReferencePrice: 0.02,
	}
	aWeb := &Adaptor{}
	aWeb.Init(&infoWeb)
	convWeb, err := aWeb.ConvertImageRequest(c, &infoWeb, dto.ImageRequest{
		Model:  constant.KlingLongImage40Model,
		Prompt: "精品咖啡品牌官网设计长图",
		Size:   "2K",
		Extra: map[string]json.RawMessage{
			"skill":               json.RawMessage(`"webpage"`),
			"style_refer_image":   json.RawMessage(`"https://a.example/style.png"`),
			"subject_refer_image": json.RawMessage(`"https://a.example/subj.png"`),
		},
	})
	require.NoError(t, err)
	webMap := convWeb.(map[string]any)
	webSettings := webMap["settings"].(map[string]any)
	require.Equal(t, "webpage", webSettings["skill"])
	_, hasLen := webSettings["length"]
	require.False(t, hasLen)
	webContents := webMap["contents"].([]map[string]any)
	require.Len(t, webContents, 3)
	require.Equal(t, "style_refer_image", webContents[1]["type"])
	require.Equal(t, "subject_refer_image", webContents[2]["type"])

	// 3. Standard kling-image-4.0 with element references counted in contract
	infoElem := &relaycommon.RelayInfo{
		OriginModelName: constant.KlingImage40Model,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeKlingV4,
			ApiKey:            "api-key-kling-elem",
			ChannelBaseUrl:    srv.URL,
			UpstreamModelName: constant.KlingImage40Model,
		},
		PriceData: types.PriceData{
			UsePrice:   true,
			ModelPrice: 0.4,
			ImagePricing: &types.ImagePricing{
				Model:          constant.KlingImage40Model,
				Quality:        "standard",
				Resolution:     "2K",
				OutputCount:    1,
				ReferenceCount: 2,
				OutputPrice:    0.4,
				ReferencePrice: 0.02,
			},
		},
	}
	aElem := &Adaptor{}
	aElem.Init(infoElem)
	convElem, err := aElem.ConvertImageRequest(c, infoElem, dto.ImageRequest{
		Model:  constant.KlingImage40Model,
		Prompt: "让 @image_1 和 @hero 在海边合影",
		Size:   "2K",
		Image:  json.RawMessage(`["https://a.example/ref.png"]`),
		Extra: map[string]json.RawMessage{
			"elements": json.RawMessage(`[{"element_id":"900123","id":"hero"}]`),
		},
	})
	require.NoError(t, err)
	elemPayload, _ := common.Marshal(convElem)
	require.NoError(t, verifyKlingImageBodyContract(elemPayload, aElem.pricedContract, false))
	require.Contains(t, string(elemPayload), `"type":"element"`)
	require.Contains(t, string(elemPayload), `"element_id":"900123"`)
	require.Contains(t, string(elemPayload), `"id":"hero"`)
}
