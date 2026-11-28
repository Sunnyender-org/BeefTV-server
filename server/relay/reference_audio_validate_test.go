package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func audioReference(url string) map[string]any {
	return map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": url}, "duration": 10}
}

func TestSeedanceProviderOwnedAudioAssetsAreNotDownloaded(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	calls := 0
	load := func(context.Context, string) (service.ReferenceAudio, error) {
		calls++
		return service.ReferenceAudio{DurationSeconds: 31}, nil
	}
	require.NoError(t, validateMeasuredSeedanceAudio(c, ratio_setting.VideoModelSpec{}, []map[string]any{audioReference("asset://audio_abc-123")}, 30, load))
	require.Zero(t, calls)
	// An opaque asset must not disable validation of other measurable inputs.
	err := validateMeasuredSeedanceAudio(c, ratio_setting.VideoModelSpec{}, []map[string]any{audioReference("asset://audio_abc-123"), audioReference("https://example.com/long.wav")}, 30, load)
	require.ErrorContains(t, err, "reference audio 2")
	require.Equal(t, 1, calls)
	require.False(t, seedanceAudioAssetID.MatchString("asset://"))
	require.False(t, seedanceAudioAssetID.MatchString("asset://x/../../private"))
}

func TestSeedanceReferenceAudioBoundariesTotalsAndDeduplication(t *testing.T) {
	for _, maxSeconds := range []float64{15, 30} {
		for _, seconds := range []float64{1.2, 1.799, 1.8, 2, maxSeconds, maxSeconds + 0.001} {
			t.Run(fmt.Sprintf("max-%.0f/%.3f", maxSeconds, seconds), func(t *testing.T) {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
				spec := ratio_setting.VideoModelSpec{Audios: ratio_setting.VideoReferenceLimits{Max: 10, MaxTotalSeconds: maxSeconds}}
				err := validateMeasuredSeedanceAudio(c, spec, []map[string]any{audioReference("https://example.com/voice.wav")}, maxSeconds, func(context.Context, string) (service.ReferenceAudio, error) {
					return service.ReferenceAudio{DurationSeconds: seconds}, nil
				})
				if seconds < 1.8 || seconds > maxSeconds {
					require.ErrorContains(t, err, fmt.Sprintf("%.3f seconds", seconds))
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	calls := 0
	loader := func(context.Context, string) (service.ReferenceAudio, error) {
		calls++
		return service.ReferenceAudio{DurationSeconds: 8}, nil
	}
	items := []map[string]any{audioReference("https://example.com/a.wav"), audioReference("https://example.com/a.wav")}
	err := validateMeasuredSeedanceAudio(c, ratio_setting.VideoModelSpec{}, items, 15, loader)
	require.ErrorContains(t, err, "16.000 seconds in total")
	require.Equal(t, 1, calls, "duplicate URLs are measured once but each reference counts toward total")
	require.NoError(t, validateMeasuredSeedanceAudio(c, ratio_setting.VideoModelSpec{}, items, 30, loader))
	require.Equal(t, 1, calls, "repeated validation uses the request-local measurement")
	require.Zero(t, seedanceReferenceAudioMax("new-unknown-seedance"))
}

func TestSeedanceReferenceAudioRejectedBeforeFundingOrProviderCall(t *testing.T) {
	for _, shortAudio := range []bool{false, true} {
		t.Run(fmt.Sprintf("short_audio=%t", shortAudio), func(t *testing.T) {
			testSeedanceReferenceAudioRejectedBeforeFunding(t, shortAudio)
		})
	}
}

func testSeedanceReferenceAudioRejectedBeforeFunding(t *testing.T, shortAudio bool) {
	db := setupVideoBatchDispatchDB(t)
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.0-mini", "Seedance Mini", "seedance"
	spec.Resolutions = []string{"720p"}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 << 20, MaxTotalSeconds: 15}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	encoded, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(encoded)))
	upstream := newFakeVideoUpstream(t)
	channel := model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Status: 1}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	audioURL := "https://127.0.0.1/a.wav"
	if shortAudio {
		audioURL = "https://example.com/voice.wav"
		// Populate the request-local measurement cache from actual 0.9 s PCM
		// bytes. This exercises the full submit gate without a public network
		// dependency, a global test hook, or trusting the client's duration=10.
		wav := make([]byte, 44+14400) // 8 kHz mono 16-bit PCM.
		copy(wav, "RIFF")
		binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
		copy(wav[8:], "WAVEfmt ")
		binary.LittleEndian.PutUint32(wav[16:], 16)
		binary.LittleEndian.PutUint16(wav[20:], 1)
		binary.LittleEndian.PutUint16(wav[22:], 1)
		binary.LittleEndian.PutUint32(wav[24:], 8000)
		binary.LittleEndian.PutUint32(wav[28:], 16000)
		binary.LittleEndian.PutUint16(wav[32:], 2)
		binary.LittleEndian.PutUint16(wav[34:], 16)
		copy(wav[36:], "data")
		binary.LittleEndian.PutUint32(wav[40:], 14400)
		duration, err := common.GetAudioDuration(context.Background(), bytes.NewReader(wav), ".wav")
		require.NoError(t, err)
		require.InDelta(t, 0.9, duration, 0.00001)
		c.Set("measured_reference_audio", map[string]service.ReferenceAudio{audioURL: {DurationSeconds: duration, PresentedDurationSeconds: 2.9, SizeBytes: int64(len(wav))}})
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{"model":"seedance-2.0-mini","prompt":"animate","duration":4,"content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}},{"type":"audio_url","audio_url":{"url":%q},"duration":10}]}`, audioURL)))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "audio-validation-request")
	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "audio-rejection"})
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, "seedance-2.0-mini"))
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, UserId: 1, TokenId: 2, OriginModelName: "seedance-2.0-mini", UsingGroup: "seedance"}
	result, taskErr := RelayTaskSubmit(c, info)
	require.Nil(t, result)
	require.NotNil(t, taskErr)
	if shortAudio {
		require.Equal(t, "invalid_reference_audio", taskErr.Code)
	} else {
		require.Equal(t, "invalid_reference_url", taskErr.Code)
	}
	require.True(t, taskErr.LocalError)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Empty(t, upstream.calls())
	for _, table := range []any{&model.Task{}, &model.VideoBatch{}, &model.Log{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 1).Error)
	require.NoError(t, db.First(&token, 2).Error)
	require.Equal(t, 5000, user.Quota)
	require.Equal(t, 5000, token.RemainQuota)
	presented := types.NewErrorWithStatusCode(taskErr.Error, types.ErrorCode(taskErr.Code), taskErr.StatusCode)
	service.PresentRelayErrorForUser(c, presented)
	require.Contains(t, presented.Error(), "audio-validation-request")
	if shortAudio {
		require.Contains(t, presented.Error(), "reference audio 1")
		require.Contains(t, presented.Error(), "0.900 seconds")
	} else {
		require.Contains(t, presented.Error(), "参考音频")
	}
}

func TestSeedanceReferenceAudioUsesActualMinimumAndPresentedMaximum(t *testing.T) {
	for _, tc := range []struct {
		actual, presented float64
		count             int
		message           string
	}{
		{0.9, 2.9, 1, "is 0.900 seconds"},
		{5, 16, 1, "is 16.000 seconds"},
		{5, 8, 2, "16.000 seconds in total"},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
		items := make([]map[string]any, tc.count)
		for i := range items {
			items[i] = audioReference("https://example.com/audio.m4a")
		}
		err := validateMeasuredSeedanceAudio(c, ratio_setting.VideoModelSpec{}, items, 15, func(context.Context, string) (service.ReferenceAudio, error) {
			return service.ReferenceAudio{DurationSeconds: tc.actual, PresentedDurationSeconds: tc.presented}, nil
		})
		require.ErrorContains(t, err, tc.message)
	}
}

func TestSeedanceVideoRejectedBeforeFunding(t *testing.T) {
	db := setupVideoBatchDispatchDB(t)
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.0-mini", "Seedance Mini", "seedance"
	spec.Resolutions = []string{"720p"}
	spec.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 << 20, MaxTotalSeconds: 15}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}}}
	encoded, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(encoded)))
	upstream := newFakeVideoUpstream(t)
	channel := model.Channel{Id: 343, Type: constant.ChannelTypeDoubaoVideo, Key: "synthetic-key", BaseURL: &upstream.server.URL, Status: 1}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	videoURL := "https://example.com/reference.mp4"
	c.Set("measured_reference_video_metadata", map[string]service.ReferenceVideoMetadata{videoURL: {Width: 432, Height: 768, DurationSeconds: 4.833, SizeBytes: 4000}})
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(`{"model":"seedance-2.0-mini","prompt":"animate","duration":4,"content":[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}},{"type":"video_url","video_url":{"url":%q},"duration":10}]}`, videoURL)))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "audio-validation-request")
	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "audio-rejection"})
	require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channel, "seedance-2.0-mini"))
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}, UserId: 1, TokenId: 2, OriginModelName: "seedance-2.0-mini", UsingGroup: "seedance"}
	result, taskErr := RelayTaskSubmit(c, info)
	require.Nil(t, result)
	require.NotNil(t, taskErr)
	require.Equal(t, "invalid_reference_video", taskErr.Code)
	require.True(t, taskErr.LocalError)
	require.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
	require.Empty(t, upstream.calls())
	for _, table := range []any{&model.Task{}, &model.VideoBatch{}, &model.Log{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 1).Error)
	require.NoError(t, db.First(&token, 2).Error)
	require.Equal(t, 5000, user.Quota)
	require.Equal(t, 5000, token.RemainQuota)
	presented := types.NewErrorWithStatusCode(taskErr.Error, types.ErrorCode(taskErr.Code), taskErr.StatusCode)
	service.PresentRelayErrorForUser(c, presented)
	require.Contains(t, presented.Error(), "331776（432×768）")
	require.Contains(t, presented.Error(), "audio-validation-request")
}
