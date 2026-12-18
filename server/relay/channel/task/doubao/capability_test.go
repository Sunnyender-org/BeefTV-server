package doubao

import (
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

func TestSeedanceOmittedResolutionFollowsCatalogDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })

	mini := seedanceTokenSpec("seedance-2.0-mini", []string{"480p", "720p"}, map[string]ratio_setting.VideoRate{
		"480p": {Output: 23.7349, Input: 14.24094}, "720p": {Output: 23.7349, Input: 14.24094},
	})
	mini.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 30 * 1024 * 1024, MaxTotalSeconds: 15}
	self := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p", "2k", "4k"}, map[string]ratio_setting.VideoRate{
		"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322},
		"2k": {Output: 46.995102, Input: 28.685322}, "4k": {Output: 24.41304, Input: 14.647824},
	})
	twoFive := seedanceTokenSpec("seedance-2.5-self-developed", []string{"720p", "1080p"}, map[string]ratio_setting.VideoRate{
		"720p": {Output: 65.304882, Input: 39.060864}, "1080p": {Output: 83.614662, Input: 50.046732},
	})
	saveSeedanceCatalog(t, mini, self, twoFive)

	t.Run("mini omits resolution", func(t *testing.T) {
		got, factor := seedanceRecordedSubmit(t, map[string]any{"model": mini.ID, "prompt": "A rotating cube", "duration": 4}, &relaycommon.RelayInfo{OriginModelName: mini.ID, UsingGroup: "workbuddy"})
		require.Equal(t, "480p", got.Resolution)
		require.InDelta(t, mini.Pricing.Rates["480p"].Output, mini.Pricing.BaseTokenPrice()*factor, 1e-9)
	})
	t.Run("2.0 omits resolution", func(t *testing.T) {
		got, factor := seedanceRecordedSubmit(t, map[string]any{"model": self.ID, "prompt": "A rotating cube", "duration": 4}, &relaycommon.RelayInfo{OriginModelName: self.ID, UsingGroup: "seedance"})
		require.Equal(t, "720p", got.Resolution)
		require.NotEqual(t, "480p", got.Resolution)
		require.InDelta(t, self.Pricing.Rates["720p"].Output, self.Pricing.BaseTokenPrice()*factor, 1e-9)
	})
	t.Run("2.5 omits resolution", func(t *testing.T) {
		got, factor := seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "A rotating cube", "duration": 4}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
		require.Equal(t, "720p", got.Resolution)
		require.InDelta(t, twoFive.Pricing.Rates["720p"].Output, twoFive.Pricing.BaseTokenPrice()*factor, 1e-9)
	})
	t.Run("explicit unpriced 480p is rejected", func(t *testing.T) {
		c, info, a := seedanceClient(t, map[string]any{"model": self.ID, "prompt": "A rotating cube", "duration": 4, "resolution": "480p"}, &relaycommon.RelayInfo{OriginModelName: self.ID, UsingGroup: "seedance"})
		taskErr := a.ValidateRequestAndSetAction(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		require.Empty(t, a.EstimateBilling(c, info))
		_, err := a.BuildRequestBody(c, info)
		require.ErrorContains(t, err, "video resolution is not supported")
	})
}

func TestSeedanceReferenceAudioRespectsCatalogMax(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	image := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.invalid/ref.png"}, "role": "reference_image"}
	audio := map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.invalid/ref.mp3"}, "role": "reference_audio"}
	mini := seedanceTokenSpec("seedance-2.0-mini", []string{"480p", "720p"}, map[string]ratio_setting.VideoRate{"480p": {Output: 23.7349, Input: 14.24094}, "720p": {Output: 23.7349, Input: 14.24094}})
	mini.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 30 * 1024 * 1024, MaxTotalSeconds: 15}
	self := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p"}, map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}})
	saveSeedanceCatalog(t, mini, self)

	got, _ := seedanceRecordedSubmit(t, map[string]any{"model": mini.ID, "prompt": "Use the supplied references.", "duration": 4, "content": []any{image, audio}}, &relaycommon.RelayInfo{OriginModelName: mini.ID, UsingGroup: "workbuddy"})
	require.Equal(t, "audio_url", got.Content[1].Type)
	require.NotNil(t, got.Content[1].AudioURL)
	require.Equal(t, "https://example.invalid/ref.mp3", got.Content[1].AudioURL.URL)
	require.Equal(t, "reference_audio", got.Content[1].Role)
}

func TestSeedanceMappedPublicIDUsesUpstreamCatalogRates(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	self := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p", "2k", "4k"}, map[string]ratio_setting.VideoRate{
		"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322},
		"2k": {Output: 46.995102, Input: 28.685322}, "4k": {Output: 24.41304, Input: 14.647824},
	})
	saveSeedanceCatalog(t, self)

	info := &relaycommon.RelayInfo{
		OriginModelName: "seedance-2.0",
		UsingGroup:      "seedance",
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: self.ID, IsModelMapped: true},
	}
	got, factor := seedanceRecordedSubmit(t, map[string]any{"model": "seedance-2.0", "prompt": "A rotating cube", "duration": 4}, info)
	require.Equal(t, self.ID, got.Model)
	require.Equal(t, "720p", got.Resolution)
	require.InDelta(t, self.Pricing.Rates["720p"].Output, self.Pricing.BaseTokenPrice()*factor, 1e-9)
	_, err := (&TaskAdaptor{}).ParseTaskResult([]byte(`{"model":"` + self.ID + `","status":"succeeded","content":{"video_url":"https://example.invalid/out.mp4"}}`))
	require.ErrorContains(t, err, "missing billable token usage")
}

func TestSeedanceExplicitZerosAndLastFrameReachWire(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	self := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p"}, map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}})
	saveSeedanceCatalog(t, self)
	got, _ := seedanceRecordedSubmit(t, map[string]any{
		"model": self.ID, "prompt": "A rotating cube", "duration": 4,
		"metadata": map[string]any{
			"generate_audio": false, "camera_fixed": true, "watermark": false, "seed": 0,
			"return_last_frame": true, "callback_url": "https://example.invalid/done",
			"frames": 0, "execution_expires_after": 3600,
		},
	}, &relaycommon.RelayInfo{OriginModelName: self.ID, UsingGroup: "seedance"})
	require.NotNil(t, got.GenerateAudio)
	require.Equal(t, false, bool(*got.GenerateAudio))
	require.NotNil(t, got.CameraFixed)
	require.Equal(t, true, bool(*got.CameraFixed))
	require.NotNil(t, got.Watermark)
	require.Equal(t, false, bool(*got.Watermark))
	require.NotNil(t, got.Seed)
	require.EqualValues(t, 0, *got.Seed)
	require.NotNil(t, got.ReturnLastFrame)
	require.Equal(t, true, bool(*got.ReturnLastFrame))
	require.Equal(t, "https://example.invalid/done", got.CallbackURL)
	require.NotNil(t, got.Frames)
	require.EqualValues(t, 0, *got.Frames)
	require.NotNil(t, got.ExecutionExpiresAfter)
	require.EqualValues(t, 3600, *got.ExecutionExpiresAfter)
	require.Equal(t, "720p", got.Resolution)
}

func TestSeedanceDraftToolsAndFlexRemainUnpriced(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	self := seedanceTokenSpec("seedance-2.0-self-developed", []string{"720p", "1080p"}, map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}})
	saveSeedanceCatalog(t, self)
	for name, metadata := range map[string]map[string]any{
		"draft": {"draft": true},
		"flex":  {"service_tier": "flex"},
		"tools": {"tools": []any{map[string]any{"type": "web_search"}}},
	} {
		t.Run(name, func(t *testing.T) {
			c, info, a := seedanceClient(t, map[string]any{"model": self.ID, "prompt": "cube", "duration": 4, "metadata": metadata}, &relaycommon.RelayInfo{OriginModelName: self.ID, UsingGroup: "seedance"})
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			require.Empty(t, a.EstimateBilling(c, info))
			_, err := a.BuildRequestBody(c, info)
			require.ErrorContains(t, err, "do not yet have configured")
		})
	}
	mapped := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: self.ID, IsModelMapped: true}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
	c, info, a := seedanceClient(t, map[string]any{"model": "seedance-2.0", "prompt": "cube", "duration": 4, "metadata": map[string]any{"draft": true}}, mapped)
	taskErr := a.ValidateRequestAndSetAction(c, info)
	require.NotNil(t, taskErr)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Empty(t, a.EstimateBilling(c, info))
	_, err := a.BuildRequestBody(c, info)
	require.ErrorContains(t, err, "do not yet have configured")

	twoFive := seedanceTokenSpec("seedance-2.5", []string{"720p", "480p", "1080p"}, map[string]ratio_setting.VideoRate{
		"480p": {Output: 70, Input: 42}, "720p": {Output: 70, Input: 42}, "1080p": {Output: 77, Input: 46},
	})
	saveSeedanceCatalog(t, self, twoFive)
	gotDraft, factorDraft := seedanceRecordedSubmit(t, map[string]any{"model": twoFive.ID, "prompt": "cube", "duration": 4, "draft": true}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.NotNil(t, gotDraft.Draft)
	require.True(t, bool(*gotDraft.Draft))
	require.Equal(t, "480p", gotDraft.Resolution)
	require.InDelta(t, twoFive.Pricing.Rates["480p"].Output, twoFive.Pricing.BaseTokenPrice()*factorDraft, 1e-9)

	cBadDraft, infoBadDraft, aBadDraft := seedanceClient(t, map[string]any{"model": twoFive.ID, "prompt": "cube", "duration": 4, "resolution": "720p", "draft": true}, &relaycommon.RelayInfo{OriginModelName: twoFive.ID, UsingGroup: "seedance"})
	require.NotNil(t, aBadDraft.ValidateRequestAndSetAction(cBadDraft, infoBadDraft))
	_, err = aBadDraft.BuildRequestBody(cBadDraft, infoBadDraft)
	require.ErrorContains(t, err, "draft mode requires 480p resolution")
}

func TestSeedanceLastFrameURLAppearsInOpenAIVideo(t *testing.T) {
	data, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task_local", Status: model.TaskStatusSuccess,
		Data: []byte(`{"status":"succeeded","content":{"video_url":"https://example.invalid/out.mp4","last_frame_url":"https://example.invalid/last.png"}}`),
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(data, &got))
	meta, _ := got["metadata"].(map[string]any)
	require.Equal(t, "https://example.invalid/out.mp4", meta["url"])
	require.Equal(t, "https://example.invalid/last.png", meta["last_frame_url"])

	data, err = (&TaskAdaptor{}).ConvertToOpenAIVideo(&model.Task{
		TaskID: "task_local",
		Data:   []byte(`{"status":"succeeded","content":{"video_url":"https://example.invalid/out.mp4"}}`),
	})
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(data, &got))
	meta, _ = got["metadata"].(map[string]any)
	require.Equal(t, "https://example.invalid/out.mp4", meta["url"])
	_, exists := meta["last_frame_url"]
	require.False(t, exists)
}

func seedanceTokenSpec(id string, resolutions []string, rates map[string]ratio_setting.VideoRate) ratio_setting.VideoModelSpec {
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = id
	s.Label = id
	s.Resolutions = resolutions
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: rates}
	return s
}

func saveSeedanceCatalog(t *testing.T, specs ...ratio_setting.VideoModelSpec) {
	t.Helper()
	rows := map[string]ratio_setting.VideoModelSpec{}
	for _, spec := range specs {
		rows[spec.ID] = spec
	}
	raw, err := common.Marshal(rows)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func seedanceClient(t *testing.T, body any, info *relaycommon.RelayInfo) (*gin.Context, *relaycommon.RelayInfo, *TaskAdaptor) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(string(raw)))
	c.Request.Header.Set("Content-Type", "application/json")
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo}
	}
	if info.ChannelMeta.ChannelType == 0 {
		info.ChannelMeta.ChannelType = constant.ChannelTypeDoubaoVideo
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	_, _ = relaycommon.RequestVideoModel(c, info)
	return c, info, &TaskAdaptor{}
}

func seedanceRecordedSubmit(t *testing.T, body any, info *relaycommon.RelayInfo) (requestPayload, float64) {
	t.Helper()
	service.InitHttpClient()
	c, info, a := seedanceClient(t, body, info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	factor := 1.0
	for _, v := range a.EstimateBilling(c, info) {
		factor *= v
	}
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/contents/generations/tasks" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		wire, _ := io.ReadAll(r.Body)
		received <- wire
		_, _ = io.WriteString(w, `{"id":"local-fixture-only"}`)
	}))
	t.Cleanup(upstream.Close)
	info.ChannelBaseUrl = upstream.URL
	a.Init(info)
	response, err := a.DoRequest(c, info, strings.NewReader(string(raw)))
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	response.Body.Close()
	var got requestPayload
	require.NoError(t, common.Unmarshal(<-received, &got))
	return got, factor
}
