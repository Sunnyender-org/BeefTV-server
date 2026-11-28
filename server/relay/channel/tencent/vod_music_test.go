package tencent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func vodMusicTestInfo(base string) *relaycommon.RelayInfo {
	info := tokenHubAudioTestInfo("vod/MiniMaxMusic/2.6", relayconstant.RelayModeAudioSpeech)
	info.ApiKey = "vod|123|test-id|test-secret"
	info.ChannelBaseUrl = base
	info.PriceData = types.PriceData{UsePrice: true, ModelPrice: 1.9}
	return info
}

func TestVODMusicDispatchAndRequestValidation(t *testing.T) {
	info := vodMusicTestInfo(vodImageBaseURL)
	dispatch := &DispatchAdaptor{}
	dispatch.Init(info)
	require.IsType(t, &VODMusicAdaptor{}, dispatch.Adaptor)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	tests := []struct {
		name    string
		request dto.AudioRequest
	}{
		{"empty prompt", dto.AudioRequest{}},
		{"voice cannot silently disappear", dto.AudioRequest{Input: "piano", Voice: "alloy"}},
		{"explicit zero speed", dto.AudioRequest{Input: "piano", Speed: common.GetPointer(float64(0))}},
		{"unsupported output", dto.AudioRequest{Input: "piano", ResponseFormat: "wav"}},
		{"count override", dto.AudioRequest{Input: "piano", Metadata: []byte(`{"n":3}`)}},
		{"model override", dto.AudioRequest{Input: "piano", Metadata: []byte(`{"ModelVersion":"3.0"}`)}},
		{"unsupported optimizer", dto.AudioRequest{Input: "piano", Metadata: []byte(`{"lyrics_optimizer":true}`)}},
		{"invalid sample_rate", dto.AudioRequest{Input: "piano", Metadata: []byte(`{"sample_rate":48000}`)}},
		{"invalid bitrate", dto.AudioRequest{Input: "piano", Metadata: []byte(`{"bitrate":320000}`)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { _, err := dispatch.ConvertAudioRequest(c, info, tt.request); require.Error(t, err) })
	}
	reader, err := dispatch.ConvertAudioRequest(c, info, dto.AudioRequest{
		Input:    "piano",
		Metadata: []byte(`{"lyrics":"[Verse]\nMorning","is_instrumental":false,"audio_setting":{"sample_rate":44100,"bitrate":256000,"format":"mp3"}}`),
	})
	require.NoError(t, err)
	var mmBody map[string]any
	require.NoError(t, common.DecodeJson(reader, &mmBody))
	require.Equal(t, "music", mmBody["SceneType"])
	require.JSONEq(t, `{"lyrics":"[Verse]\nMorning","is_instrumental":false,"sample_rate":44100,"bitrate":256000}`, mmBody["AdditionalParameters"].(string))
	for _, model := range []string{"minimax-music-v2.6", "vod/MiniMaxMusic/3.0", "vod/Mureka/song_9.5"} {
		info := vodMusicTestInfo(vodImageBaseURL)
		info.UpstreamModelName = model
		a := &VODMusicAdaptor{}
		a.Init(info)
		_, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "piano"})
		require.Error(t, err)
	}
	info.PriceData.UsePrice = false
	_, err = dispatch.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "piano"})
	require.Error(t, err)
}

func TestVODMusicOneSubmissionAndTerminalOutcomes(t *testing.T) {
	service.InitHttpClient()
	for _, scenario := range []string{"success", "sse", "sse query error", "rejected", "query error", "task failed", "empty", "multiple", "wrong task", "bad url", "unknown status", "timeout", "canceled", "invalid submission", "missing task id"} {
		t.Run(scenario, func(t *testing.T) {
			submits, polls := 0, 0
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Contains(t, r.Header.Get("Authorization"), "Credential=test-id/")
				require.Equal(t, "2018-07-17", r.Header.Get("X-TC-Version"))
				var body map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &body))
				switch r.Header.Get("X-TC-Action") {
				case "CreateAigcAudioTask":
					submits++
					require.Equal(t, "MiniMaxMusic", body["ModelName"])
					require.Equal(t, "2.6", body["ModelVersion"])
					require.Equal(t, float64(123), body["SubAppId"])
					require.Equal(t, "music", body["SceneType"])
					require.JSONEq(t, `{"lyrics":"[Verse]\nA new morning"}`, body["AdditionalParameters"].(string))
					if scenario == "rejected" {
						io.WriteString(w, `{"Response":{"RequestId":"rejection","Error":{"Code":"AccessDenied","Message":"not enabled"}}}`)
						return
					}
					if scenario == "missing task id" {
						io.WriteString(w, `{"Response":{"RequestId":"missing-task"}}`)
						return
					}
					if scenario == "invalid submission" {
						io.WriteString(w, `not json`)
						return
					}
					io.WriteString(w, `{"Response":{"TaskId":"original-task","RequestId":"create-request"}}`)
				case "DescribeTaskDetail":
					polls++
					require.Equal(t, "original-task", body["TaskId"])
					if scenario == "query error" || scenario == "sse query error" {
						w.WriteHeader(503)
						return
					}
					if polls == 1 || scenario == "timeout" || scenario == "canceled" {
						io.WriteString(w, `{"Response":{"AigcAudioTask":{"TaskId":"original-task","Status":"PROCESSING"}}}`)
						if scenario == "canceled" {
							cancel()
						}
						return
					}
					taskID, status, code, urls := "original-task", "FINISH", 0, []map[string]string{{"FileUrl": "https://media.example/music.mp3"}}
					switch scenario {
					case "task failed":
						code = 100
					case "empty":
						urls = nil
					case "multiple":
						urls = append(urls, urls[0])
					case "wrong task":
						taskID = "different-task"
					case "bad url":
						urls[0]["FileUrl"] = "javascript:bad"
					case "unknown status":
						status = "ABORTED"
					}
					encoded, err := common.Marshal(map[string]any{"Response": map[string]any{"AigcAudioTask": map[string]any{"TaskId": taskID, "Status": status, "ErrCode": code, "Output": map[string]any{"AudioInfos": urls}}}})
					require.NoError(t, err)
					w.Write(encoded)
				default:
					t.Errorf("unexpected action")
				}
			}))
			defer server.Close()
			info := vodMusicTestInfo(server.URL)
			info.ClientWantsStream = strings.HasPrefix(scenario, "sse")
			info.IsStream = info.ClientWantsStream
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil).WithContext(ctx)
			a := &VODMusicAdaptor{}
			a.Init(info)
			a.pollInterval = time.Millisecond
			a.pollTimeout = time.Second
			if scenario == "timeout" {
				a.pollTimeout = 30 * time.Millisecond
			}
			reader, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "warm guitar", Metadata: []byte(`{"lyrics":"[Verse]\nA new morning"}`)})
			require.NoError(t, err)
			response, err := a.DoRequest(c, info, reader)
			require.NoError(t, err)
			usage, apiErr := a.DoResponse(c, response.(*http.Response), info)
			require.Equal(t, 1, submits)
			if scenario == "success" || scenario == "sse" {
				c.Writer.WriteHeaderNow()
				require.Nil(t, apiErr)
				require.Equal(t, 1, usage.(*dto.Usage).TotalTokens)
				require.True(t, info.PriceData.UsePrice)
				require.Equal(t, 1.9, info.PriceData.ModelPrice)
				require.Len(t, info.PriceData.OtherRatios, 0)
				if scenario == "sse" {
					require.Contains(t, w.Body.String(), `"type":"speech.audio.done"`)
					require.Contains(t, w.Body.String(), `"task_id":"original-task"`)
					require.NotContains(t, w.Body.String(), "speech.audio.delta")
				} else {
					require.Equal(t, http.StatusFound, w.Code)
					require.Equal(t, "https://media.example/music.mp3", w.Header().Get("Location"))
					require.Equal(t, "original-task", w.Header().Get("X-Upstream-Task-Id"))
				}
			} else {
				require.Nil(t, usage)
				require.NotNil(t, apiErr)
				require.True(t, types.IsSkipRetryError(apiErr))
				if scenario == "query error" || scenario == "sse query error" || scenario == "timeout" || scenario == "invalid submission" || scenario == "missing task id" {
					// Exercise the same final presentation + wire writers as controller.Relay,
					// including a channel status mapping before presentation.
					service.ResetStatusCode(apiErr, `{"422":"503"}`)
					service.PresentRelayErrorForUser(c, apiErr)
					require.Equal(t, http.StatusUnprocessableEntity, apiErr.StatusCode)
					if !info.ClientWantsStream || !helper.WriteStreamError(c, types.RelayFormatOpenAIAudio, apiErr) {
						c.JSON(apiErr.StatusCode, gin.H{"error": apiErr.ToOpenAIError()})
					}
					wire := w.Result() // Snapshot of headers actually committed, not late mutations.
					defer wire.Body.Close()
					require.Equal(t, "false", wire.Header.Get("x-should-retry"))
					if info.ClientWantsStream {
						require.Equal(t, http.StatusOK, wire.StatusCode) // heartbeat already committed
						require.Contains(t, w.Body.String(), "event: error")
					} else {
						require.Equal(t, http.StatusUnprocessableEntity, wire.StatusCode)
					}
					require.Contains(t, w.Body.String(), `"code":"vod_music_result_unknown"`)
					require.Contains(t, w.Body.String(), "可能已收费")
					require.Contains(t, w.Body.String(), "不要重新生成")
					require.NotContains(t, w.Body.String(), "upstream_crowded")
					require.NotContains(t, w.Body.String(), "请稍后重试")
					require.NotContains(t, w.Body.String(), "VOD returned HTTP 503")
					if scenario == "invalid submission" {
						require.Contains(t, w.Body.String(), "未取得上游任务号")
					} else if scenario == "missing task id" {
						require.Contains(t, w.Body.String(), "missing-task")
					} else {
						require.Contains(t, w.Body.String(), "original-task")
						require.Contains(t, w.Body.String(), "create-request")
					}
				}
				require.NotContains(t, w.Body.String(), "speech.audio.done")
				if scenario != "rejected" && scenario != "invalid submission" && scenario != "missing task id" {
					require.Contains(t, apiErr.Error(), "original-task")
				}
			}
		})
	}
}

func TestVODMusicRefusesBodyChangesBeforeSubmission(t *testing.T) {
	info := vodMusicTestInfo("http://127.0.0.1:1")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	a := &VODMusicAdaptor{}
	a.Init(info)
	reader, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "piano"})
	require.NoError(t, err)
	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, strings.NewReader(strings.ReplaceAll(string(body), "2.6", "3.0")))
	require.NoError(t, err)
	usage, apiErr := a.DoResponse(c, response.(*http.Response), info)
	c.Writer.WriteHeaderNow()
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Contains(t, apiErr.Error(), "preserve")
}

func TestVODMusicMurekaPinsOneSongAndRequiresLyrics(t *testing.T) {
	for _, version := range []string{"song_8", "song_9"} {
		info := vodMusicTestInfo(vodImageBaseURL)
		info.UpstreamModelName = "vod/Mureka/" + version
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
		a := &VODMusicAdaptor{}
		a.Init(info)
		_, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "warm guitar"})
		require.Error(t, err)
		reader, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "warm guitar", ResponseFormat: "wav", Metadata: []byte(`{"lyrics":"[Verse]\nNew morning"}`)})
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, common.DecodeJson(reader, &body))
		require.Equal(t, "Mureka", body["ModelName"])
		require.Equal(t, version, body["ModelVersion"])
		require.Equal(t, "music", body["SceneType"])
		require.Equal(t, "wav", body["OutputConfig"].(map[string]any)["OutputAudioFormat"])
		require.JSONEq(t, `{"lyrics":"[Verse]\nNew morning","n":1}`, body["AdditionalParameters"].(string))
	}
}

func TestVODMusicRejectsSignedHeaderOverrideBeforeSending(t *testing.T) {
	info := vodMusicTestInfo("http://127.0.0.1:1")
	info.HeadersOverride = map[string]interface{}{"x-tc-action": "CreateAigcVideoTask"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	a := &VODMusicAdaptor{}
	a.Init(info)
	reader, err := a.ConvertAudioRequest(c, info, dto.AudioRequest{Input: "piano"})
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, reader)
	require.NoError(t, err)
	usage, apiErr := a.DoResponse(c, response.(*http.Response), info)
	require.Nil(t, usage)
	require.NotNil(t, apiErr)
	require.True(t, types.IsSkipRetryError(apiErr))
	require.Contains(t, apiErr.Error(), "signature headers")
}
