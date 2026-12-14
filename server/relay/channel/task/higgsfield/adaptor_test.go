package higgsfield

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type closeErrorBody struct {
	io.Reader
	err error
}

func (b closeErrorBody) Close() error { return b.err }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func installMagi2Catalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	spec := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
	spec.Pricing.Rates = map[string]ratio_setting.VideoRate{
		"1080p": {Output: 0.6, Input: 0},
	}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{Model: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
}

func magi2RequestContext(body string) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &relaycommon.RelayInfo{
		UsingGroup:      "企业",
		OriginModelName: Model,
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "task_magi2_idem_01"},
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeHiggsfield,
			ChannelBaseUrl:    "https://api.higgsfield.ai",
			ApiKey:            "synthetic-key-id:synthetic-key-secret",
			UpstreamModelName: Model,
		},
	}
	return c, info
}

func TestHiggsfieldMagi2DerivesAspectRatioFromSize(t *testing.T) {
	installMagi2Catalog(t)
	for _, tc := range []struct {
		name, body, want string
	}{
		{"size ratio literal", `{"model":"magi-2","prompt":"portrait","size":"9:16"}`, "9:16"},
		{"size pixel portrait", `{"model":"magi-2","prompt":"portrait","size":"720x1280"}`, "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body)
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(data, &wire))
			require.Equal(t, tc.want, wire["aspect_ratio"])
		})
	}
}

func TestMagi2SubmitMappingStrictSchemaAndCNYPrice(t *testing.T) {
	installMagi2Catalog(t)
	allowedKeysByPath := map[string]map[string]bool{
		"/text-to-video": {
			"prompt": true, "duration": true, "resolution": true, "aspect_ratio": true, "generate_audio": true, "seed": true,
		},
		"/image-to-video": {
			"image_url": true, "end_image_url": true, "prompt": true, "duration": true, "resolution": true, "aspect_ratio": true, "generate_audio": true, "seed": true,
		},
		"/reference-to-video": {
			"image_urls": true, "video_urls": true, "audio_urls": true, "prompt": true, "duration": true, "resolution": true, "aspect_ratio": true, "generate_audio": true, "seed": true,
		},
	}

	for _, tc := range []struct {
		name       string
		body       string
		wantPath   string
		wantAction string
		want       map[string]any
		absent     []string
		wantCost   float64
		seedVideos map[string]service.ReferenceVideoMetadata
		seedAudios map[string]service.ReferenceAudio
	}{
		{
			name:       "default text to video",
			body:       `{"model":"magi-2","prompt":"a cinematic sunrise over misty mountains"}`,
			wantPath:   "/text-to-video",
			wantAction: constant.TaskActionText2Video,
			want: map[string]any{
				"prompt":         "a cinematic sunrise over misty mountains",
				"duration":       float64(5),
				"resolution":     "1080p",
				"aspect_ratio":   "16:9",
				"generate_audio": true,
			},
			absent:   []string{"seed", "image_url", "end_image_url", "image_urls", "video_urls", "audio_urls", "model"},
			wantCost: 3.0,
		},
		{
			name:       "i2v first and last frame with empty prompt omitted",
			body:       `{"model":"magi-2","prompt":"   ","operation":"image_to_video","duration":6,"aspect_ratio":"9:16","content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://8.8.8.8/first.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://8.8.8.8/last.png"}}]}`,
			wantPath:   "/image-to-video",
			wantAction: constant.TaskActionImage2Video,
			want: map[string]any{
				"image_url":      "https://8.8.8.8/first.png",
				"end_image_url":  "https://8.8.8.8/last.png",
				"duration":       float64(6),
				"resolution":     "1080p",
				"aspect_ratio":   "9:16",
				"generate_audio": true,
			},
			absent:   []string{"prompt", "image_urls", "video_urls", "audio_urls"},
			wantCost: 3.6,
		},
		{
			name:       "ref2v mixed images videos and audios via canonical content",
			body:       `{"model":"magi-2","prompt":"recreate character walking","operation":"reference_to_video","duration":8,"ratio":"4:3","content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://8.8.8.8/img1.png"}},{"type":"video_url","role":"reference_video","video_url":{"url":"https://8.8.8.8/vid1.mp4"}},{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/aud1.mp3"}}]}`,
			wantPath:   "/reference-to-video",
			wantAction: constant.TaskActionReferenceGenerate,
			want: map[string]any{
				"image_urls":   []any{"https://8.8.8.8/img1.png"},
				"video_urls":   []any{"https://8.8.8.8/vid1.mp4"},
				"audio_urls":   []any{"https://8.8.8.8/aud1.mp3"},
				"prompt":       "recreate character walking",
				"duration":     float64(8),
				"aspect_ratio": "4:3",
			},
			absent:   []string{"image_url", "end_image_url"},
			wantCost: 4.8,
			seedVideos: map[string]service.ReferenceVideoMetadata{
				"https://8.8.8.8/vid1.mp4": {DurationSeconds: 10, SizeBytes: 150 << 20},
			},
			seedAudios: map[string]service.ReferenceAudio{
				"https://8.8.8.8/aud1.mp3": {DurationSeconds: 12, SizeBytes: 1024 * 1024},
			},
		},
		{
			name:       "ref2v audio-only via audio_to_video with blank prompt omitted",
			body:       `{"model":"magi-2","operation":"audio_to_video","duration":5,"content":[{"type":"audio_url","role":"reference_audio","audio_url":{"url":"https://8.8.8.8/voice.wav"}}]}`,
			wantPath:   "/reference-to-video",
			wantAction: constant.TaskActionReferenceGenerate,
			want: map[string]any{
				"audio_urls": []any{"https://8.8.8.8/voice.wav"},
				"duration":   float64(5),
			},
			absent:   []string{"prompt", "image_urls", "video_urls", "image_url"},
			wantCost: 3.0,
			seedAudios: map[string]service.ReferenceAudio{
				"https://8.8.8.8/voice.wav": {DurationSeconds: 5, SizeBytes: 512 * 1024},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body)
			if tc.seedVideos != nil {
				c.Set("higgsfield_magi2_videos", tc.seedVideos)
			}
			if tc.seedAudios != nil {
				c.Set("higgsfield_magi2_audios", tc.seedAudios)
			}
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			require.Equal(t, tc.wantAction, info.Action)

			targetURL, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://api.higgsfield.ai/sand/magi-2"+tc.wantPath, targetURL)

			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			rawBody, err := io.ReadAll(reader)
			require.NoError(t, err)

			var payload map[string]any
			require.NoError(t, common.Unmarshal(rawBody, &payload))
			allowed := allowedKeysByPath[tc.wantPath]
			for key := range payload {
				require.True(t, allowed[key], "unexpected field %q violates additionalProperties:false for %s", key, tc.wantPath)
			}
			for key, wantVal := range tc.want {
				require.Equal(t, wantVal, payload[key], key)
			}
			for _, key := range tc.absent {
				require.NotContains(t, payload, key)
			}

			billing := a.EstimateBilling(c, info)
			require.InDelta(t, tc.wantCost, billing["billable_units"], 1e-10)
			price, err := helper.ModelPriceHelperPerCall(c, info)
			require.NoError(t, err)
			require.True(t, price.UsePrice)
			quota := common.QuotaFromFloat(float64(price.Quota) * billing["billable_units"])
			require.Equal(t, common.QuotaFromFloat(billing["billable_units"]*common.QuotaPerUnit), quota)
		})
	}
}

func TestMagi2VideoMetadata200MiBAndMOVSupport(t *testing.T) {
	installMagi2Catalog(t)
	origManaged := higgsfieldLoadManagedVideoMetadata
	origDirect := higgsfieldLoadVideoMetadata
	t.Cleanup(func() {
		higgsfieldLoadManagedVideoMetadata = origManaged
		higgsfieldLoadVideoMetadata = origDirect
	})

	higgsfieldLoadVideoMetadata = func(_ context.Context, rawURL string) (service.ReferenceVideoMetadata, error) {
		return service.ReferenceVideoMetadata{DurationSeconds: 6.5, SizeBytes: 185 << 20}, nil
	}
	c, info := magi2RequestContext(`{"model":"magi-2","video_urls":["https://8.8.8.8/clip.mov"],"duration":5}`)
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))

	mp4Fixture, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "service", "testdata", "reference-4-seconds.mp4"))
	require.NoError(t, err)
	movBytes := append([]byte(nil), mp4Fixture...)
	idx := strings.Index(string(movBytes), "ftyp")
	require.GreaterOrEqual(t, idx, 0)
	copy(movBytes[idx+4:idx+8], []byte("qt  "))
	movDataURI := "data:video/quicktime;base64," + base64.StdEncoding.EncodeToString(movBytes)
	meta, err := service.LoadSeedanceVideoMetadata(context.Background(), movDataURI)
	require.NoError(t, err)
	require.GreaterOrEqual(t, meta.DurationSeconds, MinMediaDurationSeconds)
}

func TestMagi2RejectsInvalidInputsBeforeBilling(t *testing.T) {
	installMagi2Catalog(t)
	for _, tc := range []struct {
		name string
		body string
	}{
		{"blank prompt on t2v", `{"model":"magi-2","prompt":"   "}`},
		{"duration below 4", `{"model":"magi-2","prompt":"ok","duration":3}`},
		{"duration above 30", `{"model":"magi-2","prompt":"ok","duration":31}`},
		{"text-only content mixed with direct image_url", `{"model":"magi-2","prompt":"ok","content":[{"type":"text","text":"hi"}],"image_url":"https://8.8.8.8/a.png"}`},
		{"empty content mixed with direct image_urls", `{"model":"magi-2","prompt":"ok","content":[],"image_urls":["https://8.8.8.8/a.png"]}`},
		{"last frame without first frame", `{"model":"magi-2","last_frame_url":"https://8.8.8.8/end.png"}`},
		{"private IP rejected", `{"model":"magi-2","image_url":"https://127.0.0.1/a.png"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := magi2RequestContext(tc.body)
			a := &TaskAdaptor{}
			a.Init(info)
			require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
			require.Nil(t, a.EstimateBilling(c, info))
		})
	}
}

func TestMagi2PollLifecycleModerationCanceledAndRetryGuard(t *testing.T) {
	service.InitHttpClient()
	for _, tc := range []struct {
		name       string
		body       string
		wantStatus string
		wantCode   string
	}{
		{"queued", `{"request_id":"req-1","status":"queued"}`, model.TaskStatusSubmitted, ""},
		{"in_progress", `{"request_id":"req-1","status":"in_progress"}`, model.TaskStatusInProgress, ""},
		{"completed", `{"request_id":"req-1","status":"completed","video":{"url":"https://d3u0tzju9qaucj.cloudfront.net/clip.mp4"}}`, model.TaskStatusSuccess, ""},
		{"nsfw", `{"request_id":"req-1","status":"nsfw"}`, model.TaskStatusFailure, "content_moderation_rejected"},
		{"canceled", `{"request_id":"req-1","status":"canceled"}`, model.TaskStatusFailure, "video_canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &TaskAdaptor{}
			res, err := a.ParseTaskResult([]byte(tc.body))
			require.NoError(t, err)
			require.Equal(t, tc.wantStatus, res.Status)
			if tc.wantCode != "" {
				require.Equal(t, tc.wantCode, res.ErrorCode)
			}
		})
	}

	require.True(t, isReferenceDownloadFailureBody([]byte(`{"detail":"failed to download image: timeout"}`)))
	require.False(t, isReferenceDownloadFailureBody([]byte(`{"detail":"prompt contains disallowed word timeout"}`)))

	a := &TaskAdaptor{}
	raw, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_magi2_nsfw",
		Status:     model.TaskStatusFailure,
		FailReason: "Request or generated output did not pass content moderation",
		Properties: model.Properties{OriginModelName: Model},
	})
	require.NoError(t, err)
	require.Contains(t, string(raw), "输入内容或生成结果未通过内容安全审核")
	require.Contains(t, string(raw), `"code":"content_moderation_rejected"`)

	rawCancel, err := a.ConvertToOpenAIVideo(&model.Task{
		TaskID:     "task_magi2_cancel",
		Status:     model.TaskStatusFailure,
		FailReason: "Video generation request was canceled before processing",
		Properties: model.Properties{OriginModelName: Model},
	})
	require.NoError(t, err)
	require.Contains(t, string(rawCancel), "视频生成任务已取消，本次未扣费")
	require.Contains(t, string(rawCancel), `"code":"video_canceled"`)

	// Ensure context cancellation works on poll.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = (&TaskAdaptor{}).FetchTaskWithContext(ctx, server.URL, "k:s", map[string]any{"task_id": "req-1"}, "")
	require.Error(t, err)
}
