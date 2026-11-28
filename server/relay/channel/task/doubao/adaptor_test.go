package doubao

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedDeliveryWaitsForStoredVideoWithoutReturningTOS(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "false")
	for _, state := range []string{"pending", "ready", "failed"} {
		task := model.Task{TaskID: "delivery-test", Status: model.TaskStatusSuccess, PrivateData: model.TaskPrivateData{VideoDeliveryState: state}}
		task.SetData(map[string]any{"status": "succeeded", "content": map[string]any{"video_url": "https://supplier.example/private.mp4"}})
		b, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&task)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, common.Unmarshal(b, &out))
		require.NotContains(t, string(b), "supplier.example")
		switch state {
		case "pending":
			require.Equal(t, "in_progress", out["status"])
		case "ready":
			require.Equal(t, "completed", out["status"])
		case "failed":
			require.Equal(t, "failed", out["status"])
		}
		require.Contains(t, task.GetResultURL(), "/v1/videos/delivery-test/content")
	}
}

func TestEnterpriseDirectDeliveryPublishesGenerationBeforeArchive(t *testing.T) {
	t.Setenv("SEEDANCE_DIRECT_DELIVERY_ENABLED", "true")
	source := "https://203.0.113.8/result.mp4"
	for _, state := range []string{"pending", "ready", "failed"} {
		task := model.Task{TaskID: "direct-paid-original", SiteMarket: "enterprise", Platform: model.DoubaoVideoTaskPlatform(),
			Status: model.TaskStatusSuccess, FinishTime: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
			Properties:  model.Properties{OriginModelName: "seedance-2.0-mini"},
			PrivateData: model.TaskPrivateData{VideoDeliveryState: state, BillingState: model.TaskBillingSettled}}
		task.SetData(map[string]any{"status": "succeeded", "content": map[string]any{"video_url": source}})
		before := task.PrivateData
		legacy, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&task)
		require.NoError(t, err)
		require.NotContains(t, string(legacy), source, "clients without opt-in keep the storage route")
		body, err := service.ApplyDirectVideoDeliveryResponse(context.Background(), legacy, &task)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, common.Unmarshal(body, &out))
		require.Equal(t, "completed", out["status"])
		require.Nil(t, out["error"])
		metadata := out["metadata"].(map[string]any)
		require.Equal(t, source, metadata["url"])
		require.Equal(t, source, out["video_url"], "installed declarative plugins also consume the direct result")
		require.Equal(t, state, metadata["delivery_status"])
		require.Equal(t, "completed", metadata["generation_status"])
		require.Equal(t, before, task.PrivateData, "read projection must not touch archival or settlement")
		task.PrivateData.BillingState = ""
		historical, err := service.ApplyDirectVideoDeliveryResponse(context.Background(), legacy, &task)
		require.NoError(t, err)
		require.NoError(t, common.Unmarshal(historical, &out))
		require.Equal(t, source, out["video_url"], "historical success can be retrieved without inventing settlement")
		require.Empty(t, task.PrivateData.BillingState)
		task.PrivateData.BillingState = "pending"
		unsettled, err := service.ApplyDirectVideoDeliveryResponse(context.Background(), legacy, &task)
		require.NoError(t, err)
		require.Equal(t, legacy, unsettled, "known unsettled success must not publish the result")
	}
}

// Expected CNY/Mtoken prices come from the supplier's 2026-08-31 price table,
// independently of the ratios used by the implementation.
func TestSeedanceBillingMatchesSupplierPricePlusTwentyPercent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		model, resolution string
		base, text, video float64
	}{
		{"doubao-seedance-2-0-260128", "480p", 46, 46, 28},
		{"doubao-seedance-2-0-260128", "720p", 46, 46, 28},
		{"doubao-seedance-2-0-260128", "1080p", 46, 51, 31},
		{"doubao-seedance-2-0-260128", "4K", 46, 26, 16},
		{"doubao-seedance-2-0-fast-260128", "480p", 37, 37, 22},
		{"doubao-seedance-2-0-fast-260128", "720p", 37, 37, 22},
		{"doubao-seedance-2-0-mini-260615", "480p", 23, 23, 14},
		{"doubao-seedance-2-0-mini-260615", "720p", 23, 23, 14},
		{"doubao-seedance-2-5-260628", "480p", 70, 70, 42},
		{"doubao-seedance-2-5-260628", "720p", 70, 70, 42},
		{"doubao-seedance-2-5-260628", "1080p", 70, 77, 46},
	}
	for _, test := range tests {
		for _, videoInput := range []bool{false, true} {
			name := test.model + "/" + test.resolution + "/text"
			price := test.text
			content := []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/image.png"}}}
			if videoInput {
				name = test.model + "/" + test.resolution + "/video"
				price = test.video
				content = []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/video.mp4"}, "role": "reference_video"}}
			}
			t.Run(name, func(t *testing.T) {
				payload, err := common.Marshal(map[string]any{
					"model": "customer-alias", "prompt": "A rotating cube", "seconds": "4",
					"metadata": map[string]any{"resolution": test.resolution, "content": content, "watermark": false, "generate_audio": false, "seed": 0},
				})
				require.NoError(t, err)
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(string(payload)))
				c.Request.Header.Set("Content-Type", "application/json")
				info := &relaycommon.RelayInfo{
					OriginModelName: "customer-alias",
					ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: test.model, IsModelMapped: true},
					TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
				}
				adaptor := &TaskAdaptor{}
				require.Nil(t, adaptor.ValidateRequestAndSetAction(c, info))
				actual := test.base * 1.2
				for _, factor := range adaptor.EstimateBilling(c, info) {
					actual *= factor
				}
				require.InDelta(t, price*1.2, actual, 1e-9)
				body, err := adaptor.BuildRequestBody(c, info)
				require.NoError(t, err)
				raw, err := io.ReadAll(body)
				require.NoError(t, err)
				var upstream map[string]any
				require.NoError(t, common.Unmarshal(raw, &upstream))
				require.Equal(t, test.model, upstream["model"])
				require.Equal(t, strings.ToLower(test.resolution), upstream["resolution"])
				require.Equal(t, float64(4), upstream["duration"])
				require.Equal(t, false, upstream["watermark"])
				require.Equal(t, false, upstream["generate_audio"])
				require.Equal(t, float64(0), upstream["seed"])
			})
		}
	}
}

func TestSeedanceUnpricedLegacyModelKeepsBaseRate(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("task_request", relaycommon.TaskSubmitReq{Metadata: map[string]any{
		"resolution": "1080p",
		"content":    []any{map[string]any{"type": "video_url"}},
	}})
	ratios := (&TaskAdaptor{}).EstimateBilling(c, &relaycommon.RelayInfo{OriginModelName: "doubao-seedance-1-5-pro-251215"})
	require.Empty(t, ratios)
}

func TestSeedanceRejectsUnknownResolutionBeforeUpstream(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"doubao-seedance-2-0-fast-260128","prompt":"cube","metadata":{"resolution":"1080p"}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	taskErr := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}})
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model: "doubao-seedance-2-0-fast-260128", Prompt: "cube",
		Metadata: map[string]any{"resolution": "1080p"},
	})
	_, err := (&TaskAdaptor{}).BuildRequestBody(c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}})
	require.ErrorContains(t, err, "no configured video token price")
}

func TestSeedanceDoesNotDiscountAnUnusedVideoField(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("task_request", relaycommon.TaskSubmitReq{Metadata: map[string]any{
		"content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/image.png"}, "video_url": map[string]any{"url": "https://example.invalid/unused.mp4"}}},
	}})
	ratios := (&TaskAdaptor{}).EstimateBilling(c, &relaycommon.RelayInfo{OriginModelName: "doubao-seedance-2-0-260128"})
	require.Empty(t, ratios)
}

func TestSeedanceTerminalStatesAndUsage(t *testing.T) {
	a := &TaskAdaptor{}
	for _, status := range []string{"failed", "cancelled", "expired"} {
		t.Run(status, func(t *testing.T) {
			raw := []byte(`{"status":"` + status + `","error":null}`)
			result, err := a.ParseTaskResult(raw)
			require.NoError(t, err)
			require.Equal(t, model.TaskStatusFailure, result.Status)
			require.NotEmpty(t, result.Reason)
			data, err := a.ConvertToOpenAIVideo(&model.Task{Status: model.TaskStatusFailure, FailReason: result.Reason, Data: raw})
			require.NoError(t, err)
			require.Contains(t, string(data), result.Reason)
		})
	}
	for _, usage := range []string{`{"completion_tokens":40594,"total_tokens":40594}`, `{"completion_tokens":40594}`} {
		result, err := a.ParseTaskResult([]byte(`{"model":"doubao-seedance-2-0-260128","status":"succeeded","usage":` + usage + `}`))
		require.NoError(t, err)
		require.Equal(t, 40594, result.TotalTokens)
	}
	_, err := a.ParseTaskResult([]byte(`{"model":"doubao-seedance-2-0-260128","status":"succeeded"}`))
	require.ErrorContains(t, err, "missing billable token usage")
	_, err = a.ParseTaskResult([]byte(`{"model":"doubao-seedance-1-0-pro-250528","status":"succeeded"}`))
	require.NoError(t, err) // Preserve older per-request models without usage.
}

func TestWhatsTokenMiniActualTokenBilling(t *testing.T) {
	for _, resolution := range []string{"480p", "720p"} {
		for _, video := range []bool{false, true} {
			metadata := map[string]any{"resolution": resolution}
			wantUSD := 0.142079 // 40594 tokens at $3.5/M
			if video {
				metadata["content"] = []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/ref.mp4"}, "role": "reference_video"}}
				wantUSD = 0.0852474 // the same usage at $2.1/M
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("task_request", relaycommon.TaskSubmitReq{Model: "seedance-2.0-mini", Prompt: "cube", Metadata: metadata})
			info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "seedance-2.0-mini"}}
			a := &TaskAdaptor{}
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			require.Contains(t, string(raw), `"model":"seedance-2.0-mini"`)
			result, err := a.ParseTaskResult([]byte(`{"model":"seedance-2.0-mini","status":"succeeded","usage":{"total_tokens":40594,"completion_tokens":30000}}`))
			require.NoError(t, err)
			actualUSD := float64(result.TotalTokens) * 3.5 / 1e6
			for _, factor := range a.EstimateBilling(c, info) {
				actualUSD *= factor
			}
			require.InDelta(t, wantUSD, actualUSD, 1e-10)
		}
	}
	_, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"model":"seedance-2.0-mini","status":"succeeded"}`))
	require.ErrorContains(t, err, "missing billable token usage")
	_, err = (&requestPayload{Model: "seedance-2.0-mini", Resolution: "1080p"}).billingRatio("seedance-2.0-mini")
	require.ErrorContains(t, err, "no configured video token price")
}

func TestSeedanceUsageOmitsInventedWebSearch(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want any
		has  bool
	}{
		{"missing usage", `{"status":"succeeded","content":{"video_url":"https://example.invalid/out.mp4"}}`, nil, false},
		{"missing tool_usage", `{"status":"succeeded","usage":{"completion_tokens":10,"total_tokens":10}}`, nil, false},
		{"empty tool_usage", `{"status":"succeeded","usage":{"completion_tokens":10,"total_tokens":10,"tool_usage":{}}}`, nil, false},
		{"null tool_usage", `{"status":"succeeded","usage":{"completion_tokens":10,"total_tokens":10,"tool_usage":null}}`, nil, false},
		{"zero web_search", `{"status":"succeeded","usage":{"completion_tokens":10,"total_tokens":10,"tool_usage":{"web_search":0}}}`, float64(0), true},
		{"positive web_search", `{"status":"succeeded","usage":{"completion_tokens":10,"total_tokens":10,"tool_usage":{"web_search":3}}}`, float64(3), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{TaskID: "task_local", Status: model.TaskStatusSuccess, Data: []byte(tc.raw)})
			require.NoError(t, err)
			var got map[string]any
			require.NoError(t, common.Unmarshal(data, &got))
			meta, _ := got["metadata"].(map[string]any)
			usage, _ := meta["usage"].(map[string]any)
			if !tc.has {
				if usage == nil {
					return
				}
				_, hasTool := usage["tool_usage"]
				require.False(t, hasTool)
				return
			}
			toolUsage, _ := usage["tool_usage"].(map[string]any)
			require.Equal(t, tc.want, toolUsage["web_search"])
		})
	}
}

func TestConvertToOpenAIVideoKeepsPublicIDAndAddsOfficialMetadata(t *testing.T) {
	data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task_local",
		Status: model.TaskStatusSuccess,
		Data:   []byte(`{"status":"succeeded","id":"cgt-20260831144243-q9cdj","content":{"video_url":"https://example.invalid/out.mp4"}}`),
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(data, &got))
	require.Equal(t, "task_local", got["id"])
	meta, _ := got["metadata"].(map[string]any)
	require.Equal(t, "cgt-20260831144243-q9cdj", meta["official_task_id"])
}

func TestSeedanceTaskActionAndParseResultBillingMetadata(t *testing.T) {
	require.Equal(t, constant.TaskActionText2Video, seedanceTaskAction(&requestPayload{
		Content: []ContentItem{{Type: "text", Text: "a cat"}},
	}))
	require.Equal(t, constant.TaskActionImage2Video, seedanceTaskAction(&requestPayload{
		Content: []ContentItem{{Type: "image_url", Role: "first_frame", ImageURL: &MediaURL{URL: "https://example.invalid/a.png"}}},
	}))
	require.Equal(t, constant.TaskActionFirstTailGenerate, seedanceTaskAction(&requestPayload{
		Content: []ContentItem{
			{Type: "image_url", Role: "first_frame", ImageURL: &MediaURL{URL: "https://example.invalid/a.png"}},
			{Type: "image_url", Role: "last_frame", ImageURL: &MediaURL{URL: "https://example.invalid/b.png"}},
		},
	}))
	require.Equal(t, constant.TaskActionReferenceGenerate, seedanceTaskAction(&requestPayload{
		Content: []ContentItem{
			{Type: "image_url", Role: "reference_image", ImageURL: &MediaURL{URL: "https://example.invalid/a.png"}},
		},
	}))
	require.Equal(t, constant.TaskActionReferenceGenerate, seedanceTaskAction(&requestPayload{
		Content: []ContentItem{
			{Type: "video_url", VideoURL: &MediaURL{URL: "https://example.invalid/ref.mp4"}},
		},
	}))
	require.Equal(t, constant.TaskActionGenerate, seedanceTaskAction(&requestPayload{DraftTaskID: "draft-1"}))

	a := &TaskAdaptor{}
	res, err := a.ParseTaskResult([]byte(`{"model":"dreamina-seedance-2-0-fast-260128","status":"succeeded","resolution":"480p","duration":5,"usage":{"total_tokens":120946,"completion_tokens":120946}}`))
	require.NoError(t, err)
	require.Equal(t, 120946, res.TotalTokens)
	require.Equal(t, "480p", res.BillingResolution)
	require.Equal(t, 5.0, res.BillableSeconds)
	require.NotNil(t, res.BillableOutputSeconds)
	require.Equal(t, 5.0, *res.BillableOutputSeconds)
}
