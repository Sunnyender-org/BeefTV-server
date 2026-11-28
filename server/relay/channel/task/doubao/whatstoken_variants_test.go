package doubao

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCurrentWhatsToken25FirstFrameAdaptiveRatio(t *testing.T) {
	for _, model := range []string{"seedance-2.5", "seedance-2-5-NSFW"} {
		a := TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
		body := requestPayload{Model: model, Ratio: "adaptive", Content: []ContentItem{{Type: "image_url", Role: "first_frame", ImageURL: &MediaURL{URL: "https://example.com/portrait.jpg"}}}}
		require.NoError(t, a.adaptWhatsTokenRatio(nil, &body))
		require.Empty(t, body.Ratio)
		body.Ratio = "16:9"
		require.NoError(t, a.adaptWhatsTokenRatio(nil, &body))
		require.Equal(t, "16:9", body.Ratio, "do not silently replace an explicit composition")
		body.Content[0].Role = "reference_image"
		body.Ratio = "adaptive"
		require.NoError(t, a.adaptWhatsTokenRatio(nil, &body))
		require.Equal(t, "adaptive", body.Ratio)
		body.Content[0].Role = "first_frame"
		a.baseURL = "https://ark.cn-beijing.volces.com"
		require.NoError(t, a.adaptWhatsTokenRatio(nil, &body))
		require.Equal(t, "adaptive", body.Ratio)
	}
}

func TestForcedWhatsTokenChannelStillEnforcesMeasuredLimits(t *testing.T) {
	a := TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
	off := dto.BoolValue(false)
	require.ErrorContains(t, a.catalogPayloadError(&requestPayload{Model: "seedance-2.0-proxy", GenerateAudio: &off}, nil, nil), "disable generated audio")
	require.ErrorContains(t, a.catalogPayloadError(&requestPayload{Model: "seedance-2.0-self-developed", Resolution: "480p"}, nil, nil), "480p")
}

func TestOfficialRelayFinalPayloadCannotBypassPricedResolutions(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	a := TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
	off, seconds := dto.BoolValue(false), dto.IntValue(5)
	body := requestPayload{Model: "seedance-2.5-official-relay", Resolution: "480p", Ratio: "16:9", Duration: &seconds, GenerateAudio: &off,
		Content: []ContentItem{{Type: "image_url", Role: "reference_image", ImageURL: &MediaURL{URL: "https://example.test/adult.jpg"}}, {Type: "text", Text: "portrait"}}}
	require.NoError(t, a.catalogPayloadError(&body, c, nil))
	restore := service.SetVideoCallbackSigningKeyForTest("official-relay-test-key")
	t.Cleanup(restore)
	t.Setenv("VIDEO_CALLBACK_BASE_URL", "https://callback.example.test")
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_official_relay"}}
	applyVideoCallbackFallback(&body, relaycommon.SeedanceEffective{}, info)
	require.NotEmpty(t, body.CallbackURL)
	require.NoError(t, a.catalogPayloadError(&body, c, info), "the managed callback is attached after channel selection")
	body.CallbackURL = "https://customer.test/hook"
	require.Error(t, a.catalogPayloadError(&body, c, info))
	body.CallbackURL = ""
	body.Resolution = "1080p"
	require.ErrorContains(t, a.catalogPayloadError(&body, c, nil), "480p")
	body.Resolution = "480p"
	body.GenerateAudio = nil
	require.NoError(t, a.catalogPayloadError(&body, c, nil), "omitted audio follows normal Seedance defaults")
	body.Resolution, body.Ratio = "720p", "9:16"
	require.NoError(t, a.catalogPayloadError(&body, c, nil))
	body.Content = append(body.Content, ContentItem{Type: "video_url", Role: "reference_video", VideoURL: &MediaURL{URL: "https://example.test/reference.mp4"}})
	require.NoError(t, a.catalogPayloadError(&body, c, nil))
	body.Content[2].VideoURL.URL = "asset://private"
	require.Error(t, a.catalogPayloadError(&body, c, nil))
	body.Content = body.Content[:2]
	firstSeconds, on, watermark := dto.IntValue(6), dto.BoolValue(true), dto.BoolValue(false)
	body.Duration, body.GenerateAudio, body.Watermark = &firstSeconds, &on, &watermark
	body.Ratio, body.Content[0].Role = "adaptive", "first_frame"
	require.NoError(t, a.catalogPayloadError(&body, c, nil))
}
