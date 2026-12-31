package tencent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBuildTokenHubMurekaMusicRequestModes(t *testing.T) {
	info := tokenHubAudioTestInfo("mureka-music-v9.5", relayconstant.RelayModeAudioSpeech)

	t.Run("remix requires prompt and lyrics and maps upload_audio_url", func(t *testing.T) {
		_, _, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Metadata: json.RawMessage(`{"lyrics":"[Verse]\nhello","references":[{"audio_url":"https://media.example.com/src.mp3"}]}`),
		})
		require.ErrorContains(t, err, "prompt")

		_, _, err = buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "mandarin pop ballad, warm male vocal",
			Metadata: json.RawMessage(`{"references":[{"audio_url":"https://media.example.com/src.mp3"}]}`),
		})
		require.ErrorContains(t, err, "新歌词")

		path, body, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "mandarin pop ballad, warm male vocal",
			Metadata: json.RawMessage(`{"lyrics":"[Verse]\n夜晚霓虹照亮街头","references":[{"audio_url":"https://media.example.com/src.mp3"}]}`),
		})
		require.NoError(t, err)
		require.Equal(t, wandMurekaRemixPath, path)
		require.Equal(t, "https://media.example.com/src.mp3", body["upload_audio_url"])
		require.Equal(t, 1, body["n"])
		require.Equal(t, "mandarin pop ballad, warm male vocal", body["prompt"])
		require.Equal(t, "[Verse]\n夜晚霓虹照亮街头", body["lyrics"])
	})

	t.Run("soundtrack with image or video and audio_start/end", func(t *testing.T) {
		path, body, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "cinematic ambient",
			Metadata: json.RawMessage(`{"audio_start":1000,"audio_end":5000,"references":[{"video_url":"https://media.example.com/clip.mp4"}]}`),
		})
		require.NoError(t, err)
		require.Equal(t, wandMurekaSoundtrackPath, path)
		require.Equal(t, "https://media.example.com/clip.mp4", body["video_url"])
		require.Equal(t, 1000, body["audio_start"])
		require.Equal(t, 5000, body["audio_end"])

		_, _, err = buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Metadata: json.RawMessage(`{"audio_start":5000,"audio_end":1000,"references":[{"image_url":"https://media.example.com/s.jpg"}]}`),
		})
		require.ErrorContains(t, err, "audio_end")
	})

	t.Run("instrumental requires prompt and forbids lyrics", func(t *testing.T) {
		path, body, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "lo-fi warm piano",
			Metadata: json.RawMessage(`{"is_instrumental":true,"duration":180}`),
		})
		require.NoError(t, err)
		require.Equal(t, wandMurekaInstrumentalPath, path)
		require.Equal(t, 180, body["duration"])

		_, _, err = buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "piano",
			Metadata: json.RawMessage(`{"is_instrumental":true,"lyrics":"nope"}`),
		})
		require.Error(t, err)
	})

	t.Run("lyrics generation supports gender and duration", func(t *testing.T) {
		path, body, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "pop ballad",
			Metadata: json.RawMessage(`{"lyrics":"[Verse]\n星光","gender":"female","duration":150}`),
		})
		require.NoError(t, err)
		require.Equal(t, wandMurekaGenerationPath, path)
		require.Equal(t, "female", body["gender"])
		require.Equal(t, 150, body["duration"])
	})

	t.Run("rejects out-of-range duration outside 120-300", func(t *testing.T) {
		for _, rawDur := range []string{"30", "119", "301"} {
			_, _, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
				Model:    "mureka-music-v9.5",
				Input:    "pop ballad",
				Metadata: json.RawMessage(`{"lyrics":"[Verse]\n星光","duration":` + rawDur + `}`),
			})
			require.EqualError(t, err, "目标时长（duration）须为 120～300 秒之间的整数")
		}
	})

	t.Run("easy generation supports styles enum", func(t *testing.T) {
		path, body, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "夏日海边轻快情歌",
			Metadata: json.RawMessage(`{"styles":["pop","lo-fi"]}`),
		})
		require.NoError(t, err)
		require.Equal(t, wandMurekaEasyGenerationPath, path)
		require.Equal(t, []string{"pop", "lo-fi"}, body["styles"])

		_, _, err = buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "song",
			Metadata: json.RawMessage(`{"styles":["metal"]}`),
		})
		require.Error(t, err)
	})

	t.Run("rejects multiple refs and non-mp3", func(t *testing.T) {
		_, _, err := buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:    "mureka-music-v9.5",
			Input:    "pop",
			Metadata: json.RawMessage(`{"references":[{"audio_url":"https://a.mp3"},{"image_url":"https://b.jpg"}]}`),
		})
		require.Error(t, err)

		_, _, err = buildTokenHubMurekaMusicRequest(info, dto.AudioRequest{
			Model:          "mureka-music-v9.5",
			Input:          "pop",
			ResponseFormat: "flac",
		})
		require.Error(t, err)
	})
}

func TestManagedAudioTaskMurekaDoResponse(t *testing.T) {
	service.InitHttpClient()
	a := &ManagedAudioTaskAdaptor{}
	info := tokenHubAudioTestInfo("mureka-music-v9.5", relayconstant.RelayModeVideoSubmit)
	info.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "pub-mureka-1"}
	a.Init(info)

	raw := `{"id":"1","model":"mureka-9.5","status":"succeeded","choices":[{"url":"https://aigc-output.cos.ap-guangzhou.myqcloud.com/out.mp3","duration":62230}],"watermarked":true,"tokenhub_usage":{"total_tokens":300000}}`
	resp := &http.Response{StatusCode: 200, Body: ioNopCloser(raw), Header: make(http.Header)}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	id, data, taskErr := a.DoResponse(c, resp, info)
	require.Nil(t, taskErr)
	require.Equal(t, "local:pub-mureka-1", id)
	var ti relaycommon.TaskInfo
	require.NoError(t, json.Unmarshal(data, &ti))
	require.Equal(t, "https://aigc-output.cos.ap-guangzhou.myqcloud.com/out.mp3", ti.Url)
	require.Equal(t, 300000, ti.TotalTokens)

	failRaw := `{"status":"failed","failed_reason":"sensitive content detected"}`
	respFail := &http.Response{StatusCode: 200, Body: ioNopCloser(failRaw), Header: make(http.Header)}
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	_, _, taskErr = a.DoResponse(c2, respFail, info)
	require.NotNil(t, taskErr)
	require.Contains(t, taskErr.Message, "审核")
	require.True(t, c2.GetBool("video_submission_rejected"))

	// Timeout or 5xx/429005 must NOT mark video_submission_rejected=true (preserve hold)
	for _, uncertain := range []string{
		`{"status":"timeouted"}`,
		`{"code":504001,"message":"gateway timeout"}`,
		`{"code":429005,"message":"rate limit exceeded"}`,
		`{"error":{"code":"55001309","message":"internal error"}}`,
	} {
		w3 := httptest.NewRecorder()
		c3, _ := gin.CreateTestContext(w3)
		_, _, err3 := a.DoResponse(c3, &http.Response{StatusCode: 200, Body: ioNopCloser(uncertain), Header: make(http.Header)}, info)
		require.NotNil(t, err3, uncertain)
		require.False(t, c3.GetBool("video_submission_rejected"), uncertain)
	}

	// Non-array references rejected on pure-text music models
	require.Error(t, rejectPureTextMusicReferences(json.RawMessage(`{"references":"https://bad"}`)))
	// Sync path rejects missing usage before emitting redirect/SSE
	syncResp := &http.Response{StatusCode: 200, Body: ioNopCloser(`{"status":"succeeded","choices":[{"url":"https://aigc-output.cos.ap-guangzhou.myqcloud.com/out.mp3"}]}`), Header: make(http.Header)}
	wSync := httptest.NewRecorder()
	cSync, _ := gin.CreateTestContext(wSync)
	_, syncErr := handleTokenHubAudioResponse(cSync, syncResp, info)
	require.NotNil(t, syncErr)
	require.Equal(t, http.StatusBadGateway, syncErr.StatusCode)
	require.Empty(t, wSync.Header().Get("Location"))

	// Output-bearing response with warning code never triggers rejection/refund
	audioURL, usage, failedMsg, rejected, parseErr := parseTokenHubMurekaAudioResponse([]byte(`{"code":100,"status":"succeeded","choices":[{"url":"https://aigc-output.cos.ap-guangzhou.myqcloud.com/out.mp3"}],"tokenhub_usage":{"total_tokens":100000}}`))
	require.NoError(t, parseErr)
	require.Equal(t, "https://aigc-output.cos.ap-guangzhou.myqcloud.com/out.mp3", audioURL)
	require.Equal(t, 100000, usage)
	require.Empty(t, failedMsg)
	require.False(t, rejected)
}

func TestPureTextMusicRejectsReferences(t *testing.T) {
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeAudioSpeech)
	_, err := buildTokenHubMusicRequest(info, dto.AudioRequest{
		Model:    "minimax-music-v3.0",
		Input:    "pop ballad",
		Metadata: json.RawMessage(`{"references":[{"audio_url":"https://media.example/src.mp3"}]}`),
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "mureka-music-v9.5")

	// Empty references still pass
	_, err = buildTokenHubMusicRequest(info, dto.AudioRequest{
		Model:    "minimax-music-v3.0",
		Input:    "pop ballad",
		Metadata: json.RawMessage(`{"references":[]}`),
	})
	require.NoError(t, err)

	// VOD Mureka rejects references in ManagedAudioTaskAdaptor
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(`{"input":"pop ballad","metadata":{"references":[{"audio_url":"https://media.example/src.mp3"}]}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("managed_media_operation", "generate")
	vodInfo := tokenHubAudioTestInfo("vod/Mureka/song_8", relayconstant.RelayModeVideoSubmit)
	vodInfo.ApiKey = "vod|id|key"
	vodInfo.ChannelType = constant.ChannelTypeTencent
	vodInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "vod-ref-1"}
	a := &ManagedAudioTaskAdaptor{}
	a.Init(vodInfo)
	taskErr := a.ValidateRequestAndSetAction(c, vodInfo)
	require.NotNil(t, taskErr)
	require.Contains(t, taskErr.Message, "does not support references")
}

func ioNopCloser(s string) *nopReadCloser { return &nopReadCloser{strings.NewReader(s)} }

type nopReadCloser struct{ *strings.Reader }

func (n *nopReadCloser) Close() error { return nil }
