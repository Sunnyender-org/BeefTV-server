package tencent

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
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestManagedAudioTaskOpaqueMappingAndNativeURLWire(t *testing.T) {
	for _, spec := range []struct{ model, operation, body, path string }{
		{"minimax-music-v3.0", "generate", `{"input":"piano","metadata":{"is_instrumental":false,"lyrics_optimizer":false}}`, wandMusicPath},
		{"minimax-speech-2.8-hd", "synthesize", `{"input":"hello","voice":"speaker","speed":1}`, wandTTSPath},
		{"custom-model-sa-1.0", "synthesize", `{"input":"hello","voice":"zh_female_cancan_uranus_bigtts","speed":1}`, wandSeedAudioTTSPath},
	} {
		t.Run(spec.model, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(spec.body))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("model_mapping", `{"opaque":"`+spec.model+`"}`)
			c.Set("managed_media_operation", spec.operation)
			info := tokenHubAudioTestInfo("opaque", relayconstant.RelayModeVideoSubmit)
			info.ChannelType = constant.ChannelTypeTencent
			info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
			a := &ManagedAudioTaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.Equal(t, spec.model, gjson.GetBytes(raw, "model").String())
			require.Equal(t, "url", gjson.GetBytes(raw, "output_format").String())
			require.Equal(t, TokenHubBaseURL+spec.path, a.endpoint)
			if spec.operation == "generate" {
				require.Equal(t, "false", gjson.GetBytes(raw, "is_instrumental").Raw)
				require.Equal(t, "false", gjson.GetBytes(raw, "lyrics_optimizer").Raw)
			}
		})
	}
}
func TestManagedAudioNativeResultNeverTurnsUnknownIntoFailure(t *testing.T) {
	for _, body := range []string{`{}`, `{"data":{"status":1}}`, `{"data":{"status":2,"audio":"494433"}}`, `{"data":{"status":2,"audio":"https://media.example/audio.mp3"}}`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		a := &ManagedAudioTaskAdaptor{}
		info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "original"}}
		_, _, err := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, info)
		require.NotNil(t, err, body)
		require.False(t, c.GetBool("video_submission_rejected"), body)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	a := &ManagedAudioTaskAdaptor{}
	id, data, err := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"data":{"status":2,"audio":"https://media.example/audio.mp3"},"extra_info":{"usage_characters":9}}`))}, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "original"}})
	require.Nil(t, err)
	require.Equal(t, "local:original", id)
	result, parseErr := a.ParseTaskResult(data)
	require.NoError(t, parseErr)
	require.Equal(t, string(model.TaskStatusSuccess), result.Status)
	require.Equal(t, 9, result.TotalTokens)

	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	seedInfo := tokenHubAudioTestInfo("custom-model-sa-1.0", relayconstant.RelayModeVideoSubmit)
	seedInfo.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "seed-task"}
	id, data, err = a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"th_1","object":"tts.sa","status":"completed","output":{"data":"https://media.example/seed.mp3"},"usage":{"chars":6,"total_tokens":3139}}`))}, seedInfo)
	require.Nil(t, err)
	require.Equal(t, "local:seed-task", id)
	result, parseErr = a.ParseTaskResult(data)
	require.NoError(t, parseErr)
	require.Equal(t, string(model.TaskStatusSuccess), result.Status)
	require.Equal(t, "https://media.example/seed.mp3", result.Url)
	require.Equal(t, 3139, result.TotalTokens)
}

// The body is the supplier's reply to task_htRbcUJuc2KArIxXICUYPbBqtMDpnlPY.
func TestManagedAudioTextLengthRejectionIsReadable(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	body := `{"created_at":0,"error":{"code":"502001","message":"check request failed: text length too long, 2271 > 2000","message_zh":"后端语音服务返回业务错误","type":"CodeUpstreamError","source":"upstream","upstream_status":"502","request_id":""},"id":"","object":"tts.sa","output":null,"request_id":"6dc13ccc-9526-448b-b797-d7373180d980","status":"failed","usage":null}`
	_, _, taskErr := (&ManagedAudioTaskAdaptor{}).DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "original"}})
	require.NotNil(t, taskErr)
	require.Equal(t, seedAudioTextTooLongMessage, taskErr.Message)
	require.True(t, c.GetBool("video_submission_rejected"))
	for _, copy := range []string{seedAudioTextTooLongMessage, seedAudioTextWithInstructionsTooLongMessage} {
		read, _ := relaycommon.NormalizeTaskPublicError(copy, "")
		require.Equal(t, copy, read)
	}

	unknown := tokenHubAudioResponse{Object: "tts.sa", Error: &tokenHubUpstreamError{Code: "502001", Message: "check request failed: unexpected field see https://internal.example.invalid/doc", MessageZH: "后端语音服务返回业务错误"}}
	got := describeManagedAudioUpstreamRejection(unknown)
	require.True(t, strings.HasPrefix(got, "音频服务拒绝了这次请求：check request failed: unexpected field"), got)
	require.NotContains(t, got, "internal.example.invalid")
	read, _ := relaycommon.NormalizeTaskPublicError(got, "")
	require.Equal(t, got, read)
	for _, raw := range []string{"voice config rejected. https://internal.example.invalid/doc", "voice config rejected. . . . . . . ."} {
		unknown.Error.Message = raw
		got = describeManagedAudioUpstreamRejection(unknown)
		require.NotContains(t, got, "internal.example.invalid")
		require.Equal(t, "音频服务拒绝了这次请求：voice config rejected", got, raw)
		read, _ = relaycommon.NormalizeTaskPublicError(got, "")
		require.Equal(t, got, read, raw)
	}
	for raw, want := range map[string]string{
		`voice config rejected`:                                       "音频服务拒绝了这次请求：voice config rejected",
		`You have reached the maximum concurrency`:                    "当前视频生成通道繁忙，本次未扣费，请稍后重试",
		`voice config rejected, request_id="abc-123" (trace_id: t-9)`: managedAudioRejectedMessage,
		`voice config rejected, x-request-id: 7f3a-11`:                managedAudioRejectedMessage,
		`voice config rejected; session_id=abc-123`:                   managedAudioRejectedMessage,
		`voice config rejected requestId=9f2c`:                        managedAudioRejectedMessage,
		`request_id: must be 32 characters`:                           managedAudioRejectedMessage,
		` ; `:                                                         managedAudioRejectedMessage,
	} {
		unknown.Error.Message = raw
		got := describeManagedAudioUpstreamRejection(unknown)
		require.Equal(t, want, got, raw)
		// The task read path must show the same sentence.
		read, _ := relaycommon.NormalizeTaskPublicError(got, "")
		require.Equal(t, got, read, raw)
	}
	var bare tokenHubAudioResponse
	require.NoError(t, common.Unmarshal([]byte(`{"base_resp":{"status_code":1}}`), &bare))
	require.Equal(t, "音频服务拒绝了这次请求，请调整内容后重试", describeManagedAudioUpstreamRejection(bare))
}
func TestManagedAudioCreateRedirectIsNotReplayed(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Location", "/second-create")
		w.WriteHeader(307)
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", nil)
	info := tokenHubAudioTestInfo("minimax-music-v3.0", relayconstant.RelayModeVideoSubmit)
	info.ChannelType = constant.ChannelTypeTencent
	info.ChannelBaseUrl = server.URL
	a := &ManagedAudioTaskAdaptor{}
	a.Init(info)
	response, err := a.DoRequest(c, info, strings.NewReader(`{"model":"minimax-music-v3.0","prompt":"piano","output_format":"url"}`))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, 307, response.StatusCode)
	require.Equal(t, 1, calls)
}

func TestManagedSpeechBillingNeverSubstitutesTokensForCharacters(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	a := &ManagedAudioTaskAdaptor{}
	info := tokenHubAudioTestInfo("minimax-speech-2.8-hd", relayconstant.RelayModeVideoSubmit)
	info.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "original"}
	_, _, err := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"data":{"status":2,"audio":"https://media.example/audio.mp3"},"usage":{"total_tokens":5000}}`))}, info)
	require.NotNil(t, err)
	require.False(t, c.GetBool("video_submission_rejected"))
}

func TestManagedAudioVODRejectionPreservesActionableReasonAndMasksAuth(t *testing.T) {
	a := &ManagedAudioTaskAdaptor{vod: true}
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "vod-1"}}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	_, _, taskErr := a.DoResponse(c, &http.Response{Body: io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"r1","Error":{"Code":"InvalidParameterValue.Lyrics","Message":"lyrics contains sensitive content"}}}`))}, info)
	require.NotNil(t, taskErr)
	require.True(t, c.GetBool("video_submission_rejected"))
	require.Contains(t, taskErr.Message, "安全审核")

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest("POST", "/", nil)
	_, _, authErr := a.DoResponse(c2, &http.Response{Body: io.NopCloser(strings.NewReader(`{"Response":{"RequestId":"r2","Error":{"Code":"AuthFailure.SignatureFailure","Message":"secret id invalid"}}}`))}, info)
	require.NotNil(t, authErr)
	require.Equal(t, managedAudioRejectedMessage, authErr.Message)
	require.NotContains(t, authErr.Message, "secret")

	require.Equal(t, "音频生成失败：lyrics format invalid", describeVODAudioTaskFailure(100, "", "lyrics format invalid https://internal.vod.invalid/doc"))
	require.Equal(t, "音频生成失败，请稍后重试", describeVODAudioTaskFailure(10001, "InternalError", "upstream worker crash"))
	require.Equal(t, "音频生成失败，请稍后重试", describeVODAudioTaskFailure(70000, "", "内部服务错误"))
	require.Equal(t, "音频生成失败，请稍后重试", describeVODAudioTaskFailure(70000, "", ""))
	require.Equal(t, "音频生成失败，请稍后重试", describeVODAudioTaskFailure(100, "AuthFailure.SignatureFailure", "SecretId xyz invalid"))
	require.Equal(t, "提示词或歌词触发安全审核拦截，请调整内容后重试", describeVODAudioTaskFailure(100, "FailedOperation.SensitiveContent", "blocked"))
}

func TestManagedAudioSeedAudioInternal500SanitizesRawBodyAndStaysIdempotent(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	body := `{"created_at":0,"error":{"code":"55001309","message":"seedaudi api status 500, body: {\"code\":55001309,\"message\":\"internal server error\"}","message_zh":"后端语音服务返回业务错误","type":"CodeUpstreamError","source":"upstream","upstream_status":"500"},"object":"tts.sa","status":"failed"}`
	_, _, taskErr := (&ManagedAudioTaskAdaptor{}).DoResponse(c, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "seed-500"}})
	require.NotNil(t, taskErr)
	require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, taskErr.Message)
	require.NotContains(t, taskErr.Message, "55001309")
	require.NotContains(t, taskErr.Message, "seedaudi")
	read, code := relaycommon.NormalizeTaskPublicError(taskErr.Message, "")
	require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, read)
	require.Equal(t, "upstream_error", code)

	// Terse 55001309 without body dump still classifies as internal, whereas other 55xxxxxx actionable parameter rejections pass through.
	require.Equal(t, relaycommon.ManagedAudioInternalTaskPublicMessage, describeManagedAudioUpstreamRejection(tokenHubAudioResponse{
		Object: "tts.sa",
		Error:  &tokenHubUpstreamError{Code: "55001309", Message: "upstream worker failed"},
	}))
	actionable55 := describeManagedAudioUpstreamRejection(tokenHubAudioResponse{
		Object: "tts.sa",
		Error:  &tokenHubUpstreamError{Code: "55001001", Message: "pitch parameter must be between -12 and 12"},
	})
	require.Equal(t, "音频服务拒绝了这次请求：pitch parameter must be between -12 and 12", actionable55)
}

func TestManagedAudioParseTaskResultClassifiesMissingURLOnSuccess(t *testing.T) {
	a := &ManagedAudioTaskAdaptor{}
	res, err := a.ParseTaskResult([]byte(`{"task_id":"vod-audio-1","status":"SUCCESS","url":""}`))
	require.Nil(t, res)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)
}

func TestManagedAudioMurekaMusicV95RemixAndDoResponse(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := `{"input":"华语抒情流行，温暖男声","metadata":{"lyrics":"第一句新歌词\n第二句新歌词","references":[{"audio_url":"https://media.example/src.mp3"}]}}`
	c.Request = httptest.NewRequest("POST", "/v1/audio/speech", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("model_mapping", `{"opaque":"mureka-music-v9.5"}`)
	c.Set("managed_media_operation", "generate")
	info := tokenHubAudioTestInfo("opaque", relayconstant.RelayModeVideoSubmit)
	info.ChannelType = constant.ChannelTypeTencent
	info.TaskRelayInfo = &relaycommon.TaskRelayInfo{PublicTaskID: "mureka-task-1"}
	a := &ManagedAudioTaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.True(t, a.mureka)
	require.Equal(t, TokenHubBaseURL+wandMurekaRemixPath, a.endpoint)
	rawReq, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	reqBytes, err := io.ReadAll(rawReq)
	require.NoError(t, err)
	require.Equal(t, "mureka-music-v9.5", gjson.GetBytes(reqBytes, "model").String())
	require.Equal(t, int64(1), gjson.GetBytes(reqBytes, "n").Int())
	require.Equal(t, "https://media.example/src.mp3", gjson.GetBytes(reqBytes, "upload_audio_url").String())
	require.Equal(t, "华语抒情流行，温暖男声", gjson.GetBytes(reqBytes, "prompt").String())

	// Success with tokenhub_usage
	cResp, _ := gin.CreateTestContext(httptest.NewRecorder())
	cResp.Request = httptest.NewRequest("POST", "/", nil)
	id, data, taskErr := a.DoResponse(cResp, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"mk_1","status":"succeeded","choices":[{"url":"https://media.example/out.mp3","duration":62230}],"watermarked":true,"tokenhub_usage":{"total_tokens":300000}}`))}, info)
	require.Nil(t, taskErr)
	require.Equal(t, "local:mureka-task-1", id)
	parsed, pErr := a.ParseTaskResult(data)
	require.NoError(t, pErr)
	require.Equal(t, string(model.TaskStatusSuccess), parsed.Status)
	require.Equal(t, "https://media.example/out.mp3", parsed.Url)
	require.Equal(t, 300000, parsed.TotalTokens)

	// Failed response marks submission rejected
	cFail, _ := gin.CreateTestContext(httptest.NewRecorder())
	cFail.Request = httptest.NewRequest("POST", "/", nil)
	_, _, failErr := a.DoResponse(cFail, &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"mk_2","status":"failed","failed_reason":"content blocked"}`))}, info)
	require.NotNil(t, failErr)
	require.True(t, cFail.GetBool("video_submission_rejected"))
}
