package sandai

import (
	"context"
	"encoding/base64"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func installSandAIMagi2Catalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadSandAIMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.5, Input: 0},
	}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func magi2RequestContext(body, baseURL string) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: Model,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_sandai_magi2_01"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeSandAI,
			ChannelBaseUrl:    baseURL,
			ApiKey:            "synthetic-sandai-key",
			UpstreamModelName: Model,
		},
	}
	return c, info
}

func TestSandAIMagi2DerivesAspectRatioFromSize(t *testing.T) {
	installSandAIMagi2Catalog(t)
	for _, tc := range []struct {
		name, body, want string
	}{
		{"size ratio literal", `{"model":"magi-2","prompt":"portrait","size":"9:16"}`, "9:16"},
		{"size pixel portrait", `{"model":"magi-2","prompt":"portrait","size":"720x1280"}`, "9:16"},
		{"size 1080x1920", `{"model":"magi-2","prompt":"portrait","size":"1080x1920"}`, "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body, "https://api.sand.ai")
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(data, &wire))
			require.Equal(t, tc.want, wire["ratio"])
		})
	}
}

func TestSandAIMagi2SubmitMappingStrictArkSchemaAndCNYPrice(t *testing.T) {
	installSandAIMagi2Catalog(t)
	allowedTopKeys := map[string]bool{
		"model": true, "content": true, "duration": true, "ratio": true,
		"resolution": true, "generate_audio": true, "enhance_prompt": true,
		"seed": true, "watermark": true,
	}

	tinyPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})

	for _, tc := range []struct {
		name       string
		baseURL    string
		body       string
		wantAction string
		wantFields map[string]any
		absent     []string
		wantItems  []map[string]any
		wantCost   float64
		seedVideos map[string]service.ReferenceVideoMetadata
		seedAudios map[string]service.ReferenceAudio
	}{
		{
			name:       "default text to video on domestic endpoint",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","prompt":"清晨，海浪轻拍礁石"}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":          "magi-2",
				"duration":       float64(5),
				"resolution":     "1080p",
				"ratio":          "16:9",
				"generate_audio": true,
			},
			absent: []string{"seed", "enhance_prompt", "watermark", "frames", "draft", "tools"},
			wantItems: []map[string]any{
				{"type": "text", "text": "清晨，海浪轻拍礁石"},
			},
			wantCost: 2.5,
		},
		{
			name:       "text to video with enhance_prompt, seed, mute, domestic watermark",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","prompt":"neon alley rain","seconds":10,"aspect_ratio":"21:9","generate_audio":false,"enhance_prompt":true,"seed":42,"watermark":true}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":          "magi-2",
				"duration":       float64(10),
				"resolution":     "1080p",
				"ratio":          "21:9",
				"generate_audio": false,
				"enhance_prompt": true,
				"seed":           float64(42),
				"watermark":      true,
			},
			wantItems: []map[string]any{
				{"type": "text", "text": "neon alley rain"},
			},
			wantCost: 5.0,
		},
		{
			name:       "seed -1 and watermark false are omitted",
			baseURL:    "https://api.sand.ai",
			body:       `{"model":"magi-2","prompt":"sunset ocean","duration":4,"seed":-1,"watermark":false,"prompt_expansion_mode":"disabled"}`,
			wantAction: constant.TaskActionText2Video,
			wantFields: map[string]any{
				"model":          "magi-2",
				"duration":       float64(4),
				"enhance_prompt": false,
			},
			absent: []string{"seed", "watermark"},
			wantItems: []map[string]any{
				{"type": "text", "text": "sunset ocean"},
			},
			wantCost: 2.0,
		},
		{
			name:       "i2v first and last frame with blank prompt omitted",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","prompt":"   ","operation":"image_to_video","duration":6,"aspect_ratio":"9:16","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/first.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://8.8.8.8/last.png"}}]}`,
			wantAction: constant.TaskActionImage2Video,
			wantFields: map[string]any{
				"duration": float64(6),
				"ratio":    "9:16",
			},
			wantItems: []map[string]any{
				{"type": "image_url", "role": "first_frame", "image_url": map[string]any{"url": "https://8.8.8.8/first.png"}},
				{"type": "image_url", "role": "last_frame", "image_url": map[string]any{"url": "https://8.8.8.8/last.png"}},
			},
			wantCost: 3.0,
		},
		{
			name:       "single general reference image preserves explicit reference_image role",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","prompt":"keep character","operation":"reference_to_video","duration":5,"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"` + tinyPNG + `"}}]}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantFields: map[string]any{"duration": float64(5)},
			wantItems: []map[string]any{
				{"type": "text", "text": "keep character"},
				{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": tinyPNG}},
			},
			wantCost: 2.5,
		},
		{
			name:       "interleaved reference media preserves exact user array order",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","prompt":"follow sequence","operation":"reference_to_video","duration":8,"ratio":"4:3","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://8.8.8.8/img1.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"https://8.8.8.8/vid1.mp4"}},{"type":"image_url","role":"reference_image","image_url":{"url":"` + tinyPNG + `"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/aud1.mp3"}}]}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantFields: map[string]any{"duration": float64(8), "ratio": "4:3"},
			wantItems: []map[string]any{
				{"type": "text", "text": "follow sequence"},
				{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://8.8.8.8/img1.png"}},
				{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://8.8.8.8/vid1.mp4"}},
				{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": tinyPNG}},
				{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://8.8.8.8/aud1.mp3"}},
			},
			wantCost: 4.0,
			seedVideos: map[string]service.ReferenceVideoMetadata{
				"https://8.8.8.8/vid1.mp4": {DurationSeconds: 10, SizeBytes: 150_000_000},
			},
			seedAudios: map[string]service.ReferenceAudio{
				"https://8.8.8.8/aud1.mp3": {DurationSeconds: 12, SizeBytes: 1_000_000},
			},
		},
		{
			name:       "audio-only generation omits blank prompt and accepts generate_audio false",
			baseURL:    "https://api.sandai.cn",
			body:       `{"model":"magi-2","operation":"audio_to_video","duration":5,"generate_audio":false,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/voice.wav"}}]}`,
			wantAction: constant.TaskActionReferenceGenerate,
			wantFields: map[string]any{"duration": float64(5), "generate_audio": false},
			wantItems: []map[string]any{
				{"type": "audio_url", "role": "reference_audio", "audio_url": map[string]any{"url": "https://8.8.8.8/voice.wav"}},
			},
			wantCost: 2.5,
			seedAudios: map[string]service.ReferenceAudio{
				"https://8.8.8.8/voice.wav": {DurationSeconds: 5, SizeBytes: 512_000},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body, tc.baseURL)
			if tc.seedVideos != nil {
				c.Set(sandaiVideosContextKey, tc.seedVideos)
			}
			if tc.seedAudios != nil {
				c.Set(sandaiAudiosContextKey, tc.seedAudios)
			}

			var a TaskAdaptor
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.Nil(t, taskErr)
			require.Equal(t, tc.wantAction, info.Action)

			gotURL, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, strings.TrimRight(tc.baseURL, "/")+"/compatible/ark/api/v3/contents/generations/tasks", gotURL)

			bodyReader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			rawBody, err := io.ReadAll(bodyReader)
			require.NoError(t, err)

			var payload map[string]any
			require.NoError(t, common.Unmarshal(rawBody, &payload))
			for k := range payload {
				require.True(t, allowedTopKeys[k], "unexpected Ark payload key %q", k)
			}
			for k, want := range tc.wantFields {
				require.Equal(t, want, payload[k], "field %s", k)
			}
			for _, k := range tc.absent {
				_, exists := payload[k]
				require.False(t, exists, "field %s should be omitted", k)
			}
			rawContent, ok := payload["content"].([]any)
			require.True(t, ok)
			require.Len(t, rawContent, len(tc.wantItems))
			for i, wantItem := range tc.wantItems {
				require.Equal(t, wantItem, rawContent[i], "content[%d]", i)
			}

			ratios := a.EstimateBilling(c, info)
			require.InDelta(t, tc.wantCost, ratios["billable_units"], 1e-9)
		})
	}
}

func TestSandAIMagi2ValidationRejections(t *testing.T) {
	installSandAIMagi2Catalog(t)
	for _, tc := range []struct {
		name    string
		baseURL string
		body    string
	}{
		{"blank prompt on t2v", "https://api.sandai.cn", `{"model":"magi-2","prompt":"   "}`},
		{"duration below 4", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","duration":3}`},
		{"duration above 30", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","duration":31}`},
		{"unsupported resolution", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","resolution":"720p"}`},
		{"unsupported ratio", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","ratio":"adaptive"}`},
		{"watermark true on overseas endpoint", "https://api.sand.ai", `{"model":"magi-2","prompt":"hi","watermark":true}`},
		{"seed below -1", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","seed":-2}`},
		{"seed above uint32 max", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","seed":4294967296}`},
		{"conflicting enhance_prompt and prompt_extend", "https://api.sandai.cn", `{"model":"magi-2","prompt":"hi","enhance_prompt":true,"prompt_extend":false}`},
		{"last frame without first frame", "https://api.sandai.cn", `{"model":"magi-2","operation":"image_to_video","content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://8.8.8.8/last.png"}}]}`},
		{"mix frame and reference", "https://api.sandai.cn", `{"model":"magi-2","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/first.png"}},{"type":"image_url","role":"reference_image","image_url":{"url":"https://8.8.8.8/ref.png"}}]}`},
		{"duplicate first_frame rejected", "https://api.sandai.cn", `{"model":"magi-2","operation":"image_to_video","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/a.png"}},{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/b.png"}}]}`},
		{"mixed unroled and explicit first_frame rejected", "https://api.sandai.cn", `{"model":"magi-2","content":[{"type":"image_url","image_url":{"url":"https://8.8.8.8/a.png"}},{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/b.png"}}]}`},
		{"three images with explicit frame rejected", "https://api.sandai.cn", `{"model":"magi-2","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/a.png"}},{"type":"image_url","image_url":{"url":"https://8.8.8.8/b.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://8.8.8.8/c.png"}}]}`},
		{"heic data URI rejected", "https://api.sandai.cn", `{"model":"magi-2","operation":"reference_to_video","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"data:image/heic;base64,AAAA"}}]}`},
		{"data URI video rejected", "https://api.sandai.cn", `{"model":"magi-2","operation":"reference_to_video","content":[{"type":"video_url","role":"reference_video","video_url":{"url":"data:video/mp4;base64,AAAA"}}]}`},
		{"client asset ref rejected", "https://api.sandai.cn", `{"model":"magi-2","operation":"reference_to_video","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"asset://123"}}]}`},
		{"url with fragment rejected", "https://api.sandai.cn", `{"model":"magi-2","operation":"reference_to_video","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://8.8.8.8/a.png#frag"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body, tc.baseURL)
			var a TaskAdaptor
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr, "expected rejection for %s", tc.name)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		})
	}
}

func TestSandAIMagi2DoResponsePollingAndStatuses(t *testing.T) {
	installSandAIMagi2Catalog(t)
	var a TaskAdaptor
	a.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:    constant.ChannelTypeSandAI,
		ChannelBaseUrl: "https://api.sandai.cn",
		ApiKey:         "synthetic-sandai-key",
	}})

	t.Run("DoResponse accepts string or numeric id", func(t *testing.T) {
		for _, respBody := range []string{`{"id":"987654321"}`, `{"id":987654321}`} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			info := &relaycommon.RelayInfo{
				OriginModelName: Model,
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_pub_1"},
			}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}
			id, _, taskErr := a.DoResponse(c, resp, info)
			require.Nil(t, taskErr)
			require.Equal(t, "987654321", id)
			require.Equal(t, http.StatusOK, rec.Code)
		}
	})

	t.Run("ParseTaskResult maps all official Ark statuses", func(t *testing.T) {
		queued, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"queued"}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSubmitted, queued.Status)

		running, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"running"}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusInProgress, running.Status)

		okRes, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"succeeded","content":{"video_url":"https://files.sandai.cn/video.mp4?sig=1"}}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusSuccess, okRes.Status)
		require.Equal(t, "https://files.sandai.cn/video.mp4?sig=1", okRes.Url)

		modFail, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"failed","error":{"code":"InputSensitiveContentDetected","message":"blocked"}}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, modFail.Status)
		require.Equal(t, "content_moderation_rejected", modFail.ErrorCode)

		balFail, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"failed","error":{"code":"InsufficientBalance","message":"org balance 0"}}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, balFail.Status)
		require.Equal(t, "upstream_insufficient_balance", balFail.ErrorCode)
		require.NotContains(t, balFail.Reason, "balance")

		expired, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"expired"}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, expired.Status)
		require.Equal(t, "video_generation_timeout", expired.ErrorCode)

		canceled, err := a.ParseTaskResult([]byte(`{"id":"987654321","status":"cancelled"}`))
		require.NoError(t, err)
		require.Equal(t, model.TaskStatusFailure, canceled.Status)
		require.Equal(t, "video_canceled", canceled.ErrorCode)
	})

	t.Run("FetchTaskWithContext sends Bearer auth and checks task identity", func(t *testing.T) {
		service.InitHttpClient()
		var gotAuth, gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"987654321","status":"succeeded","content":{"video_url":"https://files.sandai.cn/v.mp4"}}`))
		}))
		defer srv.Close()

		resp, err := a.FetchTaskWithContext(context.Background(), srv.URL, "secret-key", map[string]any{"task_id": "987654321"}, "")
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, "Bearer secret-key", gotAuth)
		require.Equal(t, "/compatible/ark/api/v3/contents/generations/tasks/987654321", gotPath)
	})
}

func TestSandAIMagi2DomesticSkipsBridgeAndOverseasBridgesOnDownloadTimeout(t *testing.T) {
	origBridge := sandaiBridgeOverseasURL
	origOverseas := sandaiIsOverseasEndpoint
	t.Cleanup(func() {
		sandaiBridgeOverseasURL = origBridge
		sandaiIsOverseasEndpoint = origOverseas
	})

	require.True(t, service.IsDomesticSandAIEndpoint("https://api.sandai.cn"))
	require.True(t, service.IsDomesticSandAIEndpoint("http://127.0.0.1:8080"))
	require.False(t, service.IsDomesticSandAIEndpoint("https://api.sand.ai"))
	require.False(t, service.IsDomesticSandAIEndpoint("https://203.0.113.10"))

	// Only explicit HTTP 400 download rejections may bridge & resubmit; ambiguous
	// 408/424/500 must NEVER resend a non-idempotent Sand AI create.
	require.True(t, shouldRetryReferenceDownload(http.StatusBadRequest))
	require.False(t, shouldRetryReferenceDownload(http.StatusRequestTimeout))
	require.False(t, shouldRetryReferenceDownload(http.StatusFailedDependency))
	require.False(t, shouldRetryReferenceDownload(http.StatusUnprocessableEntity))
	require.False(t, shouldRetryReferenceDownload(http.StatusInternalServerError))

	// Test overseas content URL rewriting directly.
	body := []byte(`{"model":"magi-2","content":[{"type":"text","text":"hi"},{"type":"image_url","role":"first_frame","image_url":{"url":"https://cos.ap-guangzhou.myqcloud.com/a.png"}}]}`)
	rewritten, changed := rewriteOverseasContentURLs(context.Background(), body, func(_ context.Context, raw string) (string, error) {
		return "https://r2.example.com/bridged.png", nil
	})
	require.True(t, changed)
	require.Contains(t, string(rewritten), "https://r2.example.com/bridged.png")
}

func TestSandAIMagi2DistinctAudioDurationAndErrorSanitization(t *testing.T) {
	installSandAIMagi2Catalog(t)

	// Duplicate references to the same 20s audio file count once toward the 30s
	// combined audio limit (official Sand AI spec).
	dupBody := `{"model":"magi-2","operation":"audio_to_video","duration":5,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/voice.wav"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/voice.wav"}}]}`
	cDup, infoDup := magi2RequestContext(dupBody, "https://api.sandai.cn")
	cDup.Set(sandaiAudiosContextKey, map[string]service.ReferenceAudio{
		"https://8.8.8.8/voice.wav": {DurationSeconds: 20, SizeBytes: 1_000_000},
	})
	var a TaskAdaptor
	a.Init(infoDup)
	require.Nil(t, a.ValidateRequestAndSetAction(cDup, infoDup))

	// Two distinct 20s audio files total 40s > 30s and must be rejected.
	distinctBody := `{"model":"magi-2","operation":"audio_to_video","duration":5,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/v1.wav"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/v2.wav"}}]}`
	cDist, infoDist := magi2RequestContext(distinctBody, "https://api.sandai.cn")
	cDist.Set(sandaiAudiosContextKey, map[string]service.ReferenceAudio{
		"https://8.8.8.8/v1.wav": {DurationSeconds: 20, SizeBytes: 1_000_000},
		"https://8.8.8.8/v2.wav": {DurationSeconds: 20, SizeBytes: 1_000_000},
	})
	a.Init(infoDist)
	require.NotNil(t, a.ValidateRequestAndSetAction(cDist, infoDist))

	// InsufficientBalance & RateLimitExceeded normalize without leaking balance/supplier.
	msgBal, codeBal := relaycommon.NormalizeTaskPublicError(`{"error":{"code":"InsufficientBalance","message":"organization balance 0"}}`, "")
	require.Equal(t, "upstream_crowded", codeBal)
	require.NotContains(t, strings.ToLower(msgBal), "balance")
	msgRate, codeRate := relaycommon.NormalizeTaskPublicError(`{"error":{"code":"RateLimitExceeded","message":"too many concurrent tasks"}}`, "")
	require.Equal(t, "upstream_crowded", codeRate)
	require.NotContains(t, strings.ToLower(msgRate), "concurrent")
}
