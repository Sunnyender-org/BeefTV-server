package ali

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAliAsyncImageV2SubmitPollAndNormalize(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	var postBody map[string]any
	var postHeader http.Header
	var pollCount int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/gw/tenant/api/v1/services/aigc/image-generation/generation":
			postHeader = r.Header.Clone()
			data, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(data, &postBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"request_id":"req-submit-1","output":{"task_id":"task-abc-123","task_status":"PENDING"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/gw/tenant/api/v1/tasks/task-abc-123":
			n := atomic.AddInt32(&pollCount, 1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"code":"ServiceUnavailable","message":"temporary"}`))
				return
			}
			if n == 2 {
				_, _ = w.Write([]byte(`{"request_id":"req-poll-2","output":{"task_id":"task-abc-123","task_status":"RUNNING"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"request_id":"req-poll-3","output":{"task_id":"task-abc-123","task_status":"SUCCEEDED","rewrite_status":"success","choices":[{"message":{"role":"assistant","content":[{"image":"https://example.com/out.png"}]}}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesEdits,
		OriginModelName: "dashscope-image-sample",
		TokenId:         1,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAli,
			ApiType:           constant.APITypeAli,
			ChannelBaseUrl:    srv.URL + "/gw/tenant",
			ApiKey:            "test-key",
			UpstreamModelName: "dashscope-image-upstream",
			ChannelSetting: dto.ChannelSettings{
				AliImageProtocol: map[string]string{
					"default": constant.AliImageProtocolDashScopeAsyncV2,
				},
			},
		},
	}

	a := &Adaptor{}
	a.Init(info)
	a.SetAsyncPollTimingForTest(5*time.Millisecond, 2*time.Second)

	require.True(t, a.SupportsDirectImageMedia(info))
	require.True(t, a.RequiresImageRequestConversion(info))
	require.True(t, service.IsDurableSyncImage(info))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)

	n := uint(1)
	req := dto.ImageRequest{
		Model:  "dashscope-image-sample",
		Prompt: "combine scene and mascot",
		Size:   "2048x1152",
		N:      &n,
		Images: json.RawMessage(`["https://example.com/scene.png","https://example.com/mascot.png"]`),
		Extra: map[string]json.RawMessage{
			"prompt_extend":      json.RawMessage(`true`),
			"prompt_extend_mode": json.RawMessage(`"agent"`),
			"negative_prompt":    json.RawMessage(`"blurry"`),
			"seed":               json.RawMessage(`42`),
		},
	}
	converted, err := a.ConvertImageRequest(c, info, req)
	require.NoError(t, err)
	payload, err := common.Marshal(converted)
	require.NoError(t, err)

	respAny, err := a.DoRequest(c, info, bytes.NewReader(payload))
	require.NoError(t, err)
	resp := respAny.(*http.Response)

	require.Equal(t, "enable", postHeader.Get("X-DashScope-Async"))
	require.Equal(t, "Bearer test-key", postHeader.Get("Authorization"))
	require.NotEmpty(t, postHeader.Get("X-Request-ID"))
	require.Equal(t, "dashscope-image-upstream", postBody["model"])

	params := postBody["parameters"].(map[string]any)
	require.Equal(t, "2048*1152", params["size"])
	require.Equal(t, true, params["prompt_extend"])
	require.Equal(t, "agent", params["prompt_extend_mode"])
	require.Equal(t, false, params["enable_thinking"])
	require.Equal(t, "blurry", params["negative_prompt"])
	require.Equal(t, float64(42), params["seed"])
	require.Equal(t, "url", params["response_format"])

	input := postBody["input"].(map[string]any)
	messages := input["messages"].([]any)
	content := messages[0].(map[string]any)["content"].([]any)
	require.Len(t, content, 3)

	normalized, apiErr := a.NormalizeImageResponse(c, resp, info)
	require.Nil(t, apiErr)
	defer normalized.Body.Close()
	body, _ := io.ReadAll(normalized.Body)
	require.Contains(t, string(body), `"url":"https://example.com/out.png"`)
	require.GreaterOrEqual(t, atomic.LoadInt32(&pollCount), int32(3))
}

func TestAliAsyncImageV2ForceRGBAAndConsistentEditMutualExclusion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesEdits,
		OriginModelName: "dashscope-image-sample",
		TokenId:         1,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAli,
			ApiType:           constant.APITypeAli,
			ChannelBaseUrl:    "https://dashscope.aliyuncs.com",
			ApiKey:            "test-key",
			UpstreamModelName: "dashscope-image-sample",
			ChannelSetting: dto.ChannelSettings{
				AliImageProtocol: map[string]string{
					"dashscope-image-sample": constant.AliImageProtocolDashScopeAsyncV2,
				},
			},
		},
	}
	a := &Adaptor{}
	a.Init(info)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", nil)

	// background=transparent translates to force_rgba=true.
	converted, err := a.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:      "dashscope-image-sample",
		Prompt:     "cutout toy",
		Background: json.RawMessage(`"transparent"`),
	})
	require.NoError(t, err)
	raw, _ := common.Marshal(converted)
	require.Contains(t, string(raw), `"force_rgba":true`)
	require.Contains(t, string(raw), `"prompt_extend":false`)
	require.NotContains(t, string(raw), `"prompt_extend_mode"`)
	require.NotContains(t, string(raw), `"enable_thinking"`)

	// consistent_edit + background=transparent is rejected.
	_, err = a.ConvertImageRequest(c, info, dto.ImageRequest{
		Model:      "dashscope-image-sample",
		Prompt:     "edit jacket",
		Image:      json.RawMessage(`"https://example.com/in.png"`),
		Background: json.RawMessage(`"transparent"`),
		Extra:      map[string]json.RawMessage{"consistent_edit": json.RawMessage(`true`)},
	})
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "consistent_edit")
}

func TestAliAsyncImageV2DurableRecoveryAndHandoff(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)
	var currentStatus atomic.Value
	currentStatus.Store("PENDING")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"request_id":"req-1","output":{"task_id":"task-recover-1","task_status":"PENDING"}}`))
		case http.MethodGet:
			st := currentStatus.Load().(string)
			switch st {
			case "PENDING":
				_, _ = w.Write([]byte(`{"request_id":"req-2","output":{"task_id":"task-recover-1","task_status":"PENDING"}}`))
			case "SUCCEEDED":
				_, _ = w.Write([]byte(`{"request_id":"req-3","output":{"task_id":"task-recover-1","task_status":"SUCCEEDED","choices":[{"message":{"role":"assistant","content":[{"image":"https://example.com/recovered.png"}]}}]}}`))
			case "SUBMISSION_UNCONFIRMED":
				_, _ = w.Write([]byte(`{"request_id":"req-4","output":{"task_id":"task-recover-1","task_status":"FAILED","code":"submission_unconfirmed","message":"submission_unconfirmed upstream"}}`))
			case "FAILED":
				_, _ = w.Write([]byte(`{"request_id":"req-5","output":{"task_id":"task-recover-1","task_status":"FAILED","code":"InvalidParameter","message":"bad prompt"}}`))
			}
		}
	}))
	defer srv.Close()

	key := "ali-secret-key"
	settingBytes, _ := common.Marshal(dto.ChannelSettings{
		AliImageProtocol: map[string]string{"default": constant.AliImageProtocolDashScopeAsyncV2},
	})
	ch := &model.Channel{
		Id:      901,
		Type:    constant.ChannelTypeAli,
		Key:     key,
		Setting: func() *string { s := string(settingBytes); return &s }(),
	}
	task := &model.Task{
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "task-recover-1",
			ImageRecovery: &model.ImageRecovery{
				BaseURL:               srv.URL + "/prefix",
				CredentialFingerprint: AliAsyncImageCredentialFingerprint(key),
				ModelName:             "dashscope-image-sample",
				OutputCount:           1,
				ResultFormat:          "url",
			},
		},
	}

	// PENDING -> nil, nil, nil
	body, apiErr, err := QueryAliAsyncImageTask(context.Background(), task, ch)
	require.NoError(t, err)
	require.Nil(t, apiErr)
	require.Nil(t, body)

	// submission_unconfirmed -> non-terminal error (must NOT auto-refund)
	currentStatus.Store("SUBMISSION_UNCONFIRMED")
	body, apiErr, err = QueryAliAsyncImageTask(context.Background(), task, ch)
	require.Error(t, err)
	require.Nil(t, apiErr)
	require.Nil(t, body)

	// FAILED -> definitive apiErr
	currentStatus.Store("FAILED")
	body, apiErr, err = QueryAliAsyncImageTask(context.Background(), task, ch)
	require.NoError(t, err)
	require.NotNil(t, apiErr)
	require.Nil(t, body)

	// SUCCEEDED -> normalized JSON
	currentStatus.Store("SUCCEEDED")
	body, apiErr, err = QueryAliAsyncImageTask(context.Background(), task, ch)
	require.NoError(t, err)
	require.Nil(t, apiErr)
	require.Contains(t, string(body), `"url":"https://example.com/recovered.png"`)

	// Managed async handoff returns unknown envelope without polling.
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		OriginModelName: "dashscope-image-sample",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAli,
			ApiType:           constant.APITypeAli,
			ChannelBaseUrl:    srv.URL + "/prefix",
			ApiKey:            key,
			UpstreamModelName: "dashscope-image-sample",
			ChannelSetting: dto.ChannelSettings{
				AliImageProtocol: map[string]string{"default": constant.AliImageProtocolDashScopeAsyncV2},
			},
		},
	}
	a := &Adaptor{}
	a.Init(info)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	c.Set("durable_sync_image", true)
	c.Set(service.MediaTaskRefContextKey, "ref-123")
	respAny, err := a.DoRequest(c, info, bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	require.Equal(t, "managed_async_handoff", c.GetString("sync_image_poll_stop_reason"))
	_, definitive, apiErr := a.NormalizeRecoveryResult(c, respAny.(*http.Response), info)
	require.False(t, definitive)
	require.NotNil(t, apiErr)
}

func TestAliAsyncImageV2PreConsumeMultipartOutputCapAndTaskIDCheck(t *testing.T) {
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	// 1. GenRelayInfoImage enables PreConsumeDurableSyncImage for opted-in Ali async channels only.
	cOpt, _ := gin.CreateTestContext(httptest.NewRecorder())
	cOpt.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	common.SetContextKey(cOpt, constant.ContextKeyChannelType, constant.ChannelTypeAli)
	common.SetContextKey(cOpt, constant.ContextKeyOriginalModel, "dashscope-image-sample")
	common.SetContextKey(cOpt, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		AliImageProtocol: map[string]string{"default": constant.AliImageProtocolDashScopeAsyncV2},
	})
	infoOpt := relaycommon.GenRelayInfoImage(cOpt, &dto.ImageRequest{Model: "dashscope-image-sample"})
	require.True(t, infoOpt.PreConsumeDurableSyncImage)
	infoOpt.TokenId = 1
	require.True(t, service.IsDurableSyncImage(infoOpt))

	cLegacy := &gin.Context{}
	_ = cLegacy
	cMapped, _ := gin.CreateTestContext(httptest.NewRecorder())
	cMapped.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	common.SetContextKey(cMapped, constant.ContextKeyChannelType, constant.ChannelTypeAli)
	common.SetContextKey(cMapped, constant.ContextKeyOriginalModel, "public-image-alias")
	common.SetContextKey(cMapped, constant.ContextKeyChannelModelMapping, `{"public-image-alias":"upstream-async-model"}`)
	common.SetContextKey(cMapped, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		AliImageProtocol: map[string]string{"upstream-async-model": constant.AliImageProtocolDashScopeAsyncV2},
	})
	infoMapped := relaycommon.GenRelayInfoImage(cMapped, &dto.ImageRequest{Model: "public-image-alias"})
	require.True(t, infoMapped.PreConsumeDurableSyncImage)

	cLegacy, _ = gin.CreateTestContext(httptest.NewRecorder())
	cLegacy.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	common.SetContextKey(cLegacy, constant.ContextKeyChannelType, constant.ChannelTypeAli)
	common.SetContextKey(cLegacy, constant.ContextKeyOriginalModel, "qwen-image")
	common.SetContextKey(cLegacy, constant.ContextKeyChannelSetting, dto.ChannelSettings{})
	infoLegacy := relaycommon.GenRelayInfoImage(cLegacy, &dto.ImageRequest{Model: "qwen-image"})
	require.False(t, infoLegacy.PreConsumeDurableSyncImage)

	// 2. Single-file and multi-file multipart edits must not duplicate reference #1.
	for _, fileCount := range []int{1, 2} {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		_ = w.WriteField("model", "dashscope-image-sample")
		_ = w.WriteField("prompt", "edit reference")
		_ = w.WriteField("size", "1024x1024")
		for i := 0; i < fileCount; i++ {
			part, err := w.CreateFormFile("image[]", "ref.png")
			require.NoError(t, err)
			_, _ = part.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, byte(i)})
		}
		require.NoError(t, w.Close())

		cForm, _ := gin.CreateTestContext(httptest.NewRecorder())
		cForm.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", bytes.NewReader(buf.Bytes()))
		cForm.Request.Header.Set("Content-Type", w.FormDataContentType())
		parsed, err := helper.GetAndValidOpenAIImageRequest(cForm, relayconstant.RelayModeImagesEdits)
		require.NoError(t, err)

		info := &relaycommon.RelayInfo{
			RelayMode:       relayconstant.RelayModeImagesEdits,
			OriginModelName: "dashscope-image-sample",
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeAli,
				ApiType:           constant.APITypeAli,
				UpstreamModelName: "dashscope-image-sample",
				ChannelSetting: dto.ChannelSettings{
					AliImageProtocol: map[string]string{"default": constant.AliImageProtocolDashScopeAsyncV2},
				},
			},
		}
		info.PriceData.ImagePricing = &types.ImagePricing{
			Resolution:     "1K",
			OutputCount:    1,
			ReferenceCount: fileCount,
			TierMode:       "area_1k_2k",
		}
		a := &Adaptor{}
		a.Init(info)
		converted, err := a.ConvertImageRequest(cForm, info, *parsed)
		require.NoError(t, err)
		bodyMap := converted.(map[string]any)
		msgs := bodyMap["input"].(map[string]any)["messages"].([]map[string]any)
		content := msgs[0]["content"].([]AliMediaContent)
		require.Len(t, content, fileCount+1)
	}

	// 3. NormalizeImageResponse rejects responses with more images than requested.
	aCap := &Adaptor{asyncImageV2: true, outputCount: 1}
	cCap, _ := gin.CreateTestContext(httptest.NewRecorder())
	cCap.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	var tooManyPoll AliResponse
	require.NoError(t, common.Unmarshal([]byte(`{"output":{"task_status":"SUCCEEDED","choices":[{"message":{"role":"assistant","content":[{"image":"https://example.com/1.png"},{"image":"https://example.com/2.png"}]}}]}}`), &tooManyPoll))
	tooManyResp := aliAsyncImageEnvelopeResponse(aliAsyncImageResultEnvelope{
		TaskID: "task-cap-1",
		HTTP:   http.StatusOK,
		Poll:   &tooManyPoll,
	})
	_, apiErr := aCap.NormalizeImageResponse(cCap, tooManyResp, &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeImagesGenerations})
	require.NotNil(t, apiErr)
	require.Contains(t, apiErr.Error(), "more images than requested")

	// 4. QueryAliAsyncImageTask rejects mismatched output.task_id.
	srvMismatch := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"request_id":"req-m","output":{"task_id":"other-task-id","task_status":"SUCCEEDED","choices":[{"message":{"role":"assistant","content":[{"image":"https://example.com/wrong.png"}]}}]}}`))
	}))
	defer srvMismatch.Close()
	settingBytes, _ := common.Marshal(dto.ChannelSettings{
		AliImageProtocol: map[string]string{"default": constant.AliImageProtocolDashScopeAsyncV2},
	})
	settingStr := string(settingBytes)
	ch := &model.Channel{Id: 902, Type: constant.ChannelTypeAli, Key: "k-mismatch", Setting: &settingStr}
	task := &model.Task{
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "expected-task-id",
			ImageRecovery: &model.ImageRecovery{
				BaseURL:               srvMismatch.URL,
				CredentialFingerprint: AliAsyncImageCredentialFingerprint("k-mismatch"),
				OutputCount:           1,
				ResultFormat:          "url",
			},
		},
	}
	body, recoveryAPIErr, err := QueryAliAsyncImageTask(context.Background(), task, ch)
	require.Error(t, err)
	require.Contains(t, err.Error(), "task id mismatch")
	require.Nil(t, recoveryAPIErr)
	require.Nil(t, body)

	// 5. Durable recovery treats over-count SUCCEEDED response as definitive failure (so reservation refunds).
	srvTooMany := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"request_id":"req-tm","output":{"task_id":"task-tm-1","task_status":"SUCCEEDED","choices":[{"message":{"role":"assistant","content":[{"image":"https://example.com/1.png"},{"image":"https://example.com/2.png"}]}}]}}`))
	}))
	defer srvTooMany.Close()
	taskTM := &model.Task{
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "task-tm-1",
			ImageRecovery: &model.ImageRecovery{
				BaseURL:               srvTooMany.URL,
				CredentialFingerprint: AliAsyncImageCredentialFingerprint("k-mismatch"),
				OutputCount:           1,
				ResultFormat:          "url",
			},
		},
	}
	bodyTM, apiErrTM, errTM := QueryAliAsyncImageTask(context.Background(), taskTM, ch)
	require.NoError(t, errTM)
	require.NotNil(t, apiErrTM)
	require.Nil(t, bodyTM)
	require.Contains(t, apiErrTM.Error(), "more images than requested")
}
