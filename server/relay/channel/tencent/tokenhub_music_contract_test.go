package tencent

import (
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenHubMusicDefaultsAndValidation(t *testing.T) {
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
	for _, metadata := range []string{"", `{"audio_setting":{"format":"mp3"}}`, `{"audio_setting":null}`} {
		req, err := buildTokenHubMusicRequest(info, dto.AudioRequest{Model: "minimax-music-v3.0", Input: "piano", Metadata: []byte(metadata)})
		require.NoError(t, err)
		require.Equal(t, 256000, *req.AudioSetting.Bitrate)
		require.Equal(t, 44100, *req.AudioSetting.SampleRate)
		require.Equal(t, "mp3", req.AudioSetting.Format)
	}
	for _, req := range []dto.AudioRequest{
		{Input: " "}, {Input: strings.Repeat("字", 2001)},
		{Input: "piano", ResponseFormat: "flac"}, {Input: "piano", ResponseFormat: "wav"},
		{Input: "piano", Metadata: []byte(`{"audio_setting":{"format":"flac"}}`)},
		{Input: "piano", Metadata: []byte(`{"audio_setting":{"bitrate":0}}`)},
		{Input: "piano", Metadata: []byte(`{"audio_setting":{"sample_rate":0}}`)},
		{Input: "piano", StreamFormat: "invalid"},
	} {
		req.Model = "minimax-music-v3.0"
		_, err := buildTokenHubMusicRequest(info, req)
		require.Error(t, err, "%+v", req)
	}
	req, err := buildTokenHubMusicRequest(info, dto.AudioRequest{Model: "minimax-music-v3.0", Input: "piano", Metadata: []byte(`{"audio_setting":{"bitrate":128000,"sample_rate":32000}}`)})
	require.NoError(t, err)
	require.Equal(t, 128000, *req.AudioSetting.Bitrate)
	require.Equal(t, 32000, *req.AudioSetting.SampleRate)
}

func TestTokenHubMusicSSECompletionAndUsage(t *testing.T) {
	for _, audio := range []string{hex.EncodeToString([]byte("ID3music")), "https://cdn.example.com/music.mp3?signature=temporary"} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
		info.ClientWantsStream = true
		body := `{"data":{"audio":"` + audio + `","status":2},"base_resp":{"status_code":0},"tokenhub_usage":{"total_tokens":100000}}`
		usage, apiErr := handleTokenHubAudioResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
		require.Nil(t, apiErr)
		require.Equal(t, 100000, usage.(*dto.Usage).TotalTokens)
		require.Equal(t, http.StatusOK, recorder.Code)
		require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
		require.Empty(t, recorder.Header().Get("Location"))
		require.Contains(t, recorder.Body.String(), `"type":"speech.audio.done"`)
		if strings.HasPrefix(audio, "https") {
			require.Contains(t, recorder.Body.String(), `"audio_url":`)
		} else {
			require.Contains(t, recorder.Body.String(), base64.StdEncoding.EncodeToString([]byte("ID3music")))
		}
	}
}

func TestTokenHubMusicRejectsErrorEmptyAndPartialResults(t *testing.T) {
	for _, body := range []string{
		`{"base_resp":{"status_code":1000},"data":{"audio":"4944336d75736963","status":2}}`,
		`{"base_resp":{"status_code":0},"data":{"audio":"","status":2}}`,
		`{"base_resp":{"status_code":0},"data":{"audio":"invalid hex","status":2}}`,
		`{"base_resp":{"status_code":0},"data":{"audio":"4944336d75736963","status":1}}`,
		`{"error":{"message":"failed"}}`,
		`{}`,
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/audio/speech", nil)
		info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
		info.ClientWantsStream = true
		_, apiErr := handleTokenHubAudioResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
		require.NotNil(t, apiErr, body)
		require.NotContains(t, recorder.Body.String(), "speech.audio.done", body)
	}
}

func TestTokenHubPendingMusicNeverRetriesBeforeResponseCommitted(t *testing.T) {
	for _, audio := range []string{"", "4944336d75736963"} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
		body := `{"base_resp":{"status_code":0},"data":{"audio":"` + audio + `","status":1}}`
		usage, apiErr := handleTokenHubAudioResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
		require.Nil(t, usage)
		require.NotNil(t, apiErr)
		require.False(t, c.Writer.Written(), "ordinary non-SSE response is still uncommitted")
		require.True(t, types.IsSkipRetryError(apiErr), "an accepted pending render must not be submitted again")
		require.Empty(t, recorder.Body.String())
	}
}
