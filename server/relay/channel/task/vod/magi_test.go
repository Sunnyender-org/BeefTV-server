package vod

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupVODMagi2Catalog(t *testing.T) {
	t.Helper()
	prev := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(prev)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.5}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func vodMagi2Context(t *testing.T, body, mappedUpstream string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	if mappedUpstream != "" {
		c.Set("model_mapping", `{"magi-2":"`+mappedUpstream+`"}`)
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "magi-2",
		UsingGroup:      "企业",
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_magi_001"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeTencent,
			ApiKey:            "vod|1234567890|test-id|test-secret",
			ChannelBaseUrl:    BaseURL,
			UpstreamModelName: mappedUpstream,
		},
	}
	return c, info
}

func TestVODMagi2TextAndReferenceWireBillingAndSessionRefresh(t *testing.T) {
	setupVODMagi2Catalog(t)
	service.InitHttpClient()

	t.Run("text-to-video pre-mapping validation, wire JSON, and CNY billing", func(t *testing.T) {
		c, info := vodMagi2Context(t, `{
			"model": "magi-2",
			"prompt": "阳光洒在宁静的木桌上",
			"duration": 6,
			"resolution": "1080p",
			"aspect_ratio": "16:9",
			"generate_audio": false,
			"enhance_prompt": false,
			"seed": 42
		}`, "")
		// Simulate pre-mapping phase: UpstreamModelName is still empty, only model_mapping is set.
		c.Set("model_mapping", `{"magi-2":"vod/MAGI/2.0"}`)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionText2Video, info.Action)

		ratios := a.EstimateBilling(c, info)
		require.InDelta(t, 3.0, ratios["billable_units"], 1e-9)
		sb, ok := c.Get("video_second_billing")
		require.True(t, ok)
		sbMap := sb.(map[string]any)
		require.Equal(t, "1080p", sbMap["resolution"])
		require.Equal(t, 6.0, sbMap["output_seconds"])
		require.InDelta(t, 0.5, sbMap["per_second_cny"], 1e-9)

		info.UpstreamModelName = Magi2UpstreamModel
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, float64(1234567890), wire["SubAppId"])
		require.Equal(t, "MAGI", wire["ModelName"])
		require.Equal(t, "2.0", wire["ModelVersion"])
		require.Equal(t, "阳光洒在宁静的木桌上", wire["Prompt"])
		require.Equal(t, "Disabled", wire["EnhancePrompt"])
		require.Equal(t, float64(42), wire["Seed"])
		require.Equal(t, "task_vod_magi_001", wire["SessionId"])
		require.NotContains(t, wire, "FileInfos")

		out := wire["OutputConfig"].(map[string]any)
		require.Equal(t, "Temporary", out["StorageMode"])
		require.Equal(t, float64(6), out["Duration"])
		require.Equal(t, "1080P", out["Resolution"])
		require.Equal(t, "16:9", out["AspectRatio"])
		require.Equal(t, "Disabled", out["AudioGeneration"])

		// Batch sibling prepareMaterials refreshes SessionId to the sibling's PublicTaskID
		// and strips callback_url without invoking CreateAigcMaterial.
		wire["callback_url"] = "https://internal.example/cb"
		frozen, err := common.Marshal(wire)
		require.NoError(t, err)
		siblingInfo := *info
		siblingInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "task_vod_magi_sibling_2"}
		refreshedReader, err := a.prepareMaterials(c, &siblingInfo, bytes.NewReader(frozen))
		require.NoError(t, err)
		var refreshed map[string]any
		require.NoError(t, common.DecodeJson(refreshedReader, &refreshed))
		require.Equal(t, "task_vod_magi_sibling_2", refreshed["SessionId"])
		require.NotContains(t, refreshed, "callback_url")
	})

	t.Run("Ark content-only text prompt and string seed pass before multipart validation", func(t *testing.T) {
		c, info := vodMagi2Context(t, `{
			"model": "magi-2",
			"duration": 5,
			"aspect_ratio": "16:9",
			"seed": "42",
			"content": [
				{"type": "text", "text": "海浪在夕阳下拍打礁石"}
			]
		}`, "")
		c.Set("model_mapping", `{"magi-2":"vod/MAGI/2.0"}`)

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionText2Video, info.Action)

		info.UpstreamModelName = Magi2UpstreamModel
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		require.Equal(t, "海浪在夕阳下拍打礁石", wire["Prompt"])
		require.Equal(t, float64(42), wire["Seed"])
		require.NotContains(t, wire, "FileInfos")
	})

	t.Run("reference-to-video preserves mixed image, video, and audio order", func(t *testing.T) {
		c, info := vodMagi2Context(t, `{
			"model": "magi-2",
			"prompt": "参考视频运镜，让参考图人物用参考音频的音色说话",
			"operation": "reference_to_video",
			"duration": 10,
			"aspect_ratio": "9:16",
			"content": [
				{"type": "image_url", "role": "reference_image", "image_url": {"url": "https://93.184.216.34/ref.png"}},
				{"type": "video_url", "role": "reference_video", "video_url": {"url": "https://93.184.216.34/ref.mp4"}},
				{"type": "audio_url", "role": "reference_audio", "audio_url": {"url": "https://93.184.216.34/ref.mp3"}}
			]
		}`, Magi2UpstreamModel)
		c.Set("sandai_magi2_videos", map[string]service.ReferenceVideoMetadata{
			"https://93.184.216.34/ref.mp4": {DurationSeconds: 5, SizeBytes: 1_000_000},
		})
		c.Set("sandai_magi2_audios", map[string]service.ReferenceAudio{
			"https://93.184.216.34/ref.mp3": {DurationSeconds: 4, SizeBytes: 500_000},
		})

		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, constant.TaskActionReferenceGenerate, info.Action)
		require.Equal(t, []string{"image", "video", "audio"}, info.ReferenceMediaKinds)

		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(reader, &wire))
		files := wire["FileInfos"].([]any)
		require.Len(t, files, 3)
		for i, want := range []struct{ cat, url string }{
			{"Image", "https://93.184.216.34/ref.png"},
			{"Video", "https://93.184.216.34/ref.mp4"},
			{"Audio", "https://93.184.216.34/ref.mp3"},
		} {
			f := files[i].(map[string]any)
			require.Equal(t, "Url", f["Type"])
			require.Equal(t, want.cat, f["Category"])
			require.Equal(t, want.url, f["Url"])
			require.Equal(t, "Reference", f["Usage"])
		}
	})
}

func TestVODMagi2Rejections(t *testing.T) {
	setupVODMagi2Catalog(t)
	for _, tc := range []struct {
		name     string
		body     string
		upstream string
	}{
		{
			name:     "unmapped magi-2 rejected on VOD",
			body:     `{"model":"magi-2","prompt":"cat"}`,
			upstream: "",
		},
		{
			name:     "first_frame rejected on VOD MAGI-2",
			body:     `{"model":"magi-2","prompt":"cat","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name:     "watermark true rejected on VOD MAGI-2",
			body:     `{"model":"magi-2","prompt":"cat","watermark":true}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name:     "empty prompt rejected on VOD MAGI-2",
			body:     `{"model":"magi-2","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}}]}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name:     "data URI media rejected on VOD MAGI-2",
			body:     `{"model":"magi-2","prompt":"cat","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name: "more than 10 reference images rejected on VOD MAGI-2",
			body: `{"model":"magi-2","prompt":"cat","content":[` +
				strings.Repeat(`{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/a.png"}},`, 10) +
				`{"type":"image_url","role":"reference_image","image_url":{"url":"https://93.184.216.34/b.png"}}]}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name: "more than 5 reference videos rejected on VOD MAGI-2",
			body: `{"model":"magi-2","prompt":"cat","content":[` +
				strings.Repeat(`{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/v.mp4"}},`, 5) +
				`{"type":"video_url","role":"reference_video","video_url":{"url":"https://93.184.216.34/v2.mp4"}}]}`,
			upstream: Magi2UpstreamModel,
		},
		{
			name: "more than 5 reference audios rejected on VOD MAGI-2",
			body: `{"model":"magi-2","prompt":"cat","content":[` +
				strings.Repeat(`{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://93.184.216.34/a.mp3"}},`, 5) +
				`{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://93.184.216.34/a2.mp3"}}]}`,
			upstream: Magi2UpstreamModel,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := vodMagi2Context(t, tc.body, tc.upstream)
			a := &TaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		})
	}
}

func TestVODMagi2DoResponseRateLimitAndParseTaskResult(t *testing.T) {
	setupVODMagi2Catalog(t)
	service.InitHttpClient()

	t.Run("sync RequestLimitExceeded maps to 429 upstream_crowded with video_submission_rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "CreateAigcVideoTask", r.Header.Get("X-TC-Action"))
			_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"RequestLimitExceeded","Message":"GenerateVideo task reached the maximum concurrency."},"RequestId":"req-1"}}`)
		}))
		defer srv.Close()

		c, info := vodMagi2Context(t, `{"model":"magi-2","prompt":"cat","duration":4}`, Magi2UpstreamModel)
		info.ChannelBaseUrl = srv.URL
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		resp, err := a.DoRequest(c, info, body)
		require.NoError(t, err)
		_, _, taskErr := a.DoResponse(c, resp, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusTooManyRequests, taskErr.StatusCode)
		require.Equal(t, "upstream_crowded", taskErr.Code)
		require.True(t, c.GetBool("video_submission_rejected"))
		require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "RequestLimitExceeded")
	})

	t.Run("ParseTaskResult accepts OutputSeconds without TotalSeconds and normalizes async concurrency failure", func(t *testing.T) {
		a := &TaskAdaptor{upstream: Magi2UpstreamModel}

		okBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-abc",
					"Status": "FINISH",
					"ErrCode": 0,
					"ErrCodeExt": "",
					"Progress": 100,
					"Input": {
						"ModelName": "MAGI",
						"ModelVersion": "2.0",
						"OutputConfig": {"Duration": 4, "Resolution": "1080P"}
					},
					"Output": {
						"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/1a/2b/aigcVideoGenFile.mp4"}],
						"Usage": {"InputSeconds": 0, "OutputSeconds": 4, "TotalSeconds": 0}
					}
				}
			}
		}`)
		res, err := a.ParseTaskResult(okBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, res.Status)
		require.Equal(t, "100%", res.Progress)
		require.Equal(t, "https://store.vod-qcloud.com/1a/2b/aigcVideoGenFile.mp4", res.Url)
		require.NotNil(t, res.BillableOutputSeconds)
		require.InDelta(t, 4.0, *res.BillableOutputSeconds, 1e-9)

		// ConvertToOpenAIVideo projects finished VOD MAGI-2 task cleanly.
		videoJSON, err := a.ConvertToOpenAIVideo(&model.Task{
			TaskID:     "task_vod_magi_done",
			Status:     model.TaskStatusSuccess,
			Progress:   "100%",
			Data:       okBody,
			Properties: model.Properties{OriginModelName: "magi-2", UpstreamModelName: Magi2UpstreamModel},
		})
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, common.Unmarshal(videoJSON, &out))
		meta := out["metadata"].(map[string]any)
		require.Equal(t, "https://store.vod-qcloud.com/1a/2b/aigcVideoGenFile.mp4", meta["url"])

		// Async concurrency error from live Tencent VOD.
		failBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-limit",
					"Status": "FINISH",
					"ErrCode": 70000,
					"ErrCodeExt": "RequestLimitExceeded",
					"Message": "GenerateVideo task reached the maximum concurrency.",
					"Progress": 100,
					"Input": {"ModelName": "MAGI", "ModelVersion": "2.0"}
				}
			}
		}`)
		failRes, err := a.ParseTaskResult(failBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, failRes.Status)
		require.Equal(t, "RequestLimitExceeded", failRes.ErrorCode)
		require.NotEmpty(t, failRes.Reason)

		// Reject non-HTTPS video URL.
		badURLBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-bad",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "MAGI", "ModelVersion": "2.0"},
					"Output": {"FileInfos": [{"FileUrl": "http://insecure.example/v.mp4"}]}
				}
			}
		}`)
		_, err = a.ParseTaskResult(badURLBody)
		require.Error(t, err)

		// Reject unpriced resolution (e.g. 4K) and OutputSeconds exceeding requested Duration.
		badResBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-4k",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "MAGI", "ModelVersion": "2.0", "OutputConfig": {"Duration": 4, "Resolution": "4K"}},
					"Output": {"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/1a/2b/4k.mp4"}], "Usage": {"OutputSeconds": 4, "TotalSeconds": 0}}
				}
			}
		}`)
		_, err = a.ParseTaskResult(badResBody)
		require.Error(t, err)

		overDurationBody := []byte(`{
			"Response": {
				"AigcVideoTask": {
					"TaskId": "1234567890-AigcVideoTask-over",
					"Status": "FINISH",
					"ErrCode": 0,
					"Input": {"ModelName": "MAGI", "ModelVersion": "2.0", "OutputConfig": {"Duration": 4, "Resolution": "1080P"}},
					"Output": {"FileInfos": [{"FileUrl": "https://store.vod-qcloud.com/1a/2b/over.mp4"}], "Usage": {"OutputSeconds": 9, "TotalSeconds": 0}}
				}
			}
		}`)
		_, err = a.ParseTaskResult(overDurationBody)
		require.Error(t, err)

		// Fresh poller without a.upstream set still recognizes ModelName=MAGI/2.0.
		fresh := &TaskAdaptor{}
		freshRes, err := fresh.ParseTaskResult(okBody)
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, freshRes.Status)
		require.Equal(t, "https://store.vod-qcloud.com/1a/2b/aigcVideoGenFile.mp4", freshRes.Url)
	})
}

func TestVODMagi2FetchTaskWithContextUsesTC3(t *testing.T) {
	service.InitHttpClient()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "DescribeTaskDetail", r.Header.Get("X-TC-Action"))
		require.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 "))
		_, _ = io.WriteString(w, `{"Response":{"AigcVideoTask":{"TaskId":"1234567890-AigcVideoTask-1","Status":"PROCESSING","Input":{"ModelName":"MAGI","ModelVersion":"2.0"}}}}`)
	}))
	defer srv.Close()

	a := &TaskAdaptor{}
	resp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "vod|1234567890|id|secret", map[string]any{
		"task_id": "1234567890-AigcVideoTask-1",
		"model":   Magi2UpstreamModel,
	}, "")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	res, err := a.ParseTaskResult(body)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusInProgress, res.Status)
}
