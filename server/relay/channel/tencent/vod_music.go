package tencent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// VODMusicAdaptor exposes a single VOD render through the existing speech API.
// Submission is never retried: query failures retain the original task identity.
// Mapping is explicit, so enabling a model cannot silently select another version.
type VODMusicAdaptor struct {
	openai.Adaptor
	action                    string
	body                      []byte
	appID                     int64
	outputFormat              string
	pollInterval, pollTimeout time.Duration
}

type vodMusicEnvelope struct {
	Response struct {
		TaskID    string                          `json:"TaskId"`
		RequestID string                          `json:"RequestId"`
		Error     *struct{ Code, Message string } `json:"Error"`
		Task      *struct {
			TaskID     string `json:"TaskId"`
			Status     string `json:"Status"`
			ErrCode    int    `json:"ErrCode"`
			ErrCodeExt string `json:"ErrCodeExt"`
			Message    string `json:"Message"`
			Output     struct {
				AudioInfos []struct {
					FileURL string `json:"FileUrl"`
				} `json:"AudioInfos"`
			} `json:"Output"`
		} `json:"AigcAudioTask"`
	} `json:"Response"`
}

type vodMusicResult struct {
	ResultUnknown bool   `json:"result_unknown,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	RequestID     string `json:"request_id,omitempty"`
	AudioURL      string `json:"audio_url,omitempty"`
	Error         string `json:"error,omitempty"`
}

func (a *VODMusicAdaptor) Init(info *relaycommon.RelayInfo) {
	a.Adaptor.Init(info)
	a.pollInterval, a.pollTimeout = 3*time.Second, 8*time.Minute
	if info.ChannelBaseUrl == "" || info.ChannelBaseUrl == "https://hunyuan.tencentcloudapi.com" {
		info.ChannelBaseUrl = vodImageBaseURL
	}
}

func (a *VODMusicAdaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.RelayMode != relayconstant.RelayModeAudioSpeech {
		return "", errors.New("VOD music requires audio.speech")
	}
	return strings.TrimRight(info.ChannelBaseUrl, "/") + "/", nil
}

func (a *VODMusicAdaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, r dto.AudioRequest) (io.Reader, error) {
	return a.buildAudioRequest(c, info, r, true)
}

func (a *VODMusicAdaptor) buildAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, r dto.AudioRequest, requirePrice bool) (io.Reader, error) {
	fail := func(message string) (io.Reader, error) {
		return nil, types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	app, _, _, err := ParseVODCredential(info.ApiKey)
	if err != nil {
		return fail(err.Error())
	}
	if info.RelayMode != relayconstant.RelayModeAudioSpeech {
		return fail("VOD music requires audio.speech")
	}
	parts := strings.Split(tokenHubEffectiveModel(info), "/")
	if len(parts) != 3 || parts[0] != "vod" {
		return fail("invalid VOD music mapping")
	}
	minimax := parts[1] == "MiniMaxMusic" && parts[2] == "2.6"
	mureka := parts[1] == "Mureka" && (parts[2] == "song_8" || parts[2] == "song_9")
	if !minimax && !mureka {
		return fail("unsupported VOD music model/version")
	}
	if requirePrice && (!info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0) {
		return fail("VOD music requires an explicit per-request price")
	}
	if strings.TrimSpace(r.Input) == "" || len([]rune(r.Input)) > 2000 {
		return fail("input must contain 1..2000 characters")
	}
	format, err := normalizeVODMusicFormat(r.ResponseFormat, mureka)
	if err != nil {
		return fail(err.Error())
	}
	if r.StreamFormat != "" && r.StreamFormat != "sse" {
		return fail("stream_format must be sse or omitted")
	}
	if r.Voice != "" || r.Speed != nil || r.Pitch != nil || r.Volume != nil || r.Instructions != "" || len(r.TaskType)+len(r.Language)+len(r.RefAudio)+len(r.RefText)+len(r.XVectorOnlyMode)+len(r.MaxNewTokens)+len(r.InitialCodecChunkFrames) > 0 {
		return fail("unsupported VOD music speech parameter")
	}
	parametersMap := map[string]any{}
	if len(r.Metadata) > 0 {
		var metadata map[string]any
		if common.Unmarshal(r.Metadata, &metadata) != nil || metadata == nil {
			return fail("metadata must be a JSON object")
		}
		var sampleRatePtr, bitratePtr *int
		for key, rawVal := range metadata {
			switch key {
			case "lyrics":
				if rawVal == nil {
					continue
				}
				lyrics, ok := rawVal.(string)
				if !ok {
					return fail("metadata.lyrics must be a string")
				}
				if len([]rune(lyrics)) > 3500 {
					return fail("lyrics must not exceed 3500 characters")
				}
				if trimmed := strings.TrimSpace(lyrics); trimmed != "" {
					parametersMap["lyrics"] = trimmed
				}
			case "is_instrumental":
				if !minimax {
					return fail("VOD Mureka song models require vocals; is_instrumental is not supported")
				}
				if rawVal == nil {
					continue
				}
				flag, ok := rawVal.(bool)
				if !ok {
					return fail("metadata.is_instrumental must be a boolean")
				}
				parametersMap["is_instrumental"] = flag
			case "sample_rate":
				if !minimax {
					return fail("VOD Mureka metadata does not support sample_rate")
				}
				if rawVal == nil {
					continue
				}
				parsed, ok := parseVODMusicInt(rawVal)
				if !ok || !validMiniMaxMusicSampleRate(parsed) {
					return fail("sample_rate must be 16000, 24000, 32000 or 44100")
				}
				sampleRatePtr = &parsed
			case "bitrate":
				if !minimax {
					return fail("VOD Mureka metadata does not support bitrate")
				}
				if rawVal == nil {
					continue
				}
				parsed, ok := parseVODMusicInt(rawVal)
				if !ok || !validMiniMaxMusicBitrate(parsed) {
					return fail("bitrate must be 32000, 64000, 128000 or 256000")
				}
				bitratePtr = &parsed
			case "audio_setting":
				if rawVal == nil {
					continue
				}
				audioSetting, ok := rawVal.(map[string]any)
				if !ok {
					return fail("metadata.audio_setting must be a JSON object")
				}
				for subKey, subVal := range audioSetting {
					switch subKey {
					case "format":
						if subVal == nil {
							continue
						}
						subFormat, ok := subVal.(string)
						if !ok {
							return fail("metadata.audio_setting.format must be a string")
						}
						subFormat, fmtErr := normalizeVODMusicFormat(subFormat, mureka)
						if fmtErr != nil {
							return fail(fmtErr.Error())
						}
						if subFormat != "" {
							if format != "" && format != subFormat {
								return fail("response_format and metadata.audio_setting.format must match")
							}
							format = subFormat
						}
					case "sample_rate":
						if !minimax {
							return fail("VOD Mureka audio_setting does not support sample_rate")
						}
						if subVal == nil {
							continue
						}
						parsed, ok := parseVODMusicInt(subVal)
						if !ok || !validMiniMaxMusicSampleRate(parsed) {
							return fail("sample_rate must be 16000, 24000, 32000 or 44100")
						}
						if sampleRatePtr == nil {
							sampleRatePtr = &parsed
						}
					case "bitrate":
						if !minimax {
							return fail("VOD Mureka audio_setting does not support bitrate")
						}
						if subVal == nil {
							continue
						}
						parsed, ok := parseVODMusicInt(subVal)
						if !ok || !validMiniMaxMusicBitrate(parsed) {
							return fail("bitrate must be 32000, 64000, 128000 or 256000")
						}
						if bitratePtr == nil {
							bitratePtr = &parsed
						}
					default:
						return fail("unsupported VOD music audio_setting field")
					}
				}
			default:
				return fail("unsupported VOD music metadata field")
			}
		}
		if sampleRatePtr != nil {
			parametersMap["sample_rate"] = *sampleRatePtr
		}
		if bitratePtr != nil {
			parametersMap["bitrate"] = *bitratePtr
		}
	}
	if mureka {
		if parametersMap["lyrics"] == nil {
			return fail("Mureka song generation requires metadata.lyrics")
		}
		parametersMap["n"] = 1
	}
	if format == "" {
		format = "mp3"
	}
	parameters, err := common.Marshal(parametersMap)
	if err != nil {
		return nil, err
	}
	// Tencent VOD AIGC Guide 3.13.2 documents OutputConfig.OutputAudioFormat
	// ("mp3", "wav", "flac") for Mureka; SceneType="music" is retained for both
	// MiniMaxMusic and Mureka to preserve live-verified wire compatibility.
	payload := map[string]any{
		"SubAppId":             app,
		"ModelName":            parts[1],
		"ModelVersion":         parts[2],
		"SceneType":            "music",
		"Prompt":               r.Input,
		"OutputConfig":         map[string]string{"StorageMode": "Temporary", "OutputAudioFormat": format},
		"AdditionalParameters": string(parameters),
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	a.appID = app
	a.outputFormat = format
	a.body = body
	return bytes.NewReader(body), nil
}

func normalizeVODMusicFormat(raw string, mureka bool) (string, error) {
	format := strings.ToLower(strings.TrimSpace(raw))
	if format == "" {
		return "", nil
	}
	if mureka {
		if format != "mp3" && format != "wav" && format != "flac" {
			return "", errors.New("VOD Mureka supports mp3, wav or flac")
		}
		return format, nil
	}
	if format != "mp3" {
		return "", errors.New("VOD MiniMaxMusic supports MP3 only")
	}
	return format, nil
}

func parseVODMusicInt(raw any) (int, bool) {
	v, ok := raw.(float64)
	if !ok || math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
		return 0, false
	}
	return int(v), true
}

func validMiniMaxMusicSampleRate(v int) bool {
	return v == 16000 || v == 24000 || v == 32000 || v == 44100
}

func validMiniMaxMusicBitrate(v int) bool {
	return v == 32000 || v == 64000 || v == 128000 || v == 256000
}

func (a *VODMusicAdaptor) SetupRequestHeader(c *gin.Context, header *http.Header, info *relaycommon.RelayInfo) error {
	endpoint, err := a.GetRequestURL(info)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, endpoint, nil)
	if err != nil {
		return err
	}
	if err = SignVODRequest(request, info.ApiKey, a.action, a.body, time.Now().Unix()); err != nil {
		return err
	}
	for name, values := range request.Header {
		(*header)[name] = values
	}
	return nil
}

func (a *VODMusicAdaptor) call(c *gin.Context, info *relaycommon.RelayInfo, action string, body []byte) (vodMusicEnvelope, error) {
	var result vodMusicEnvelope
	a.action, a.body = action, body
	response, err := channel.DoApiRequest(a, c, info, bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	defer service.CloseResponseBodyGracefully(response)
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("VOD returned HTTP %d", response.StatusCode)
	}
	err = common.DecodeJson(io.LimitReader(response.Body, 1<<20), &result)
	if err != nil {
		return result, errors.New("invalid VOD music response")
	}
	if result.Response.Error != nil {
		return result, fmt.Errorf("VOD %s: %s", result.Response.Error.Code, result.Response.Error.Message)
	}
	return result, nil
}

func (a *VODMusicAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (any, error) {
	result := vodMusicResult{}
	// Carry all transport/unknown outcomes through DoResponse, which marks them
	// non-retryable. AudioHelper otherwise retries plain DoRequest errors.
	finish := func(err error) (any, error) {
		if err != nil {
			result.Error = err.Error()
		}
		body, _ := common.Marshal(result)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	body, err := io.ReadAll(io.LimitReader(reader, 64<<10))
	if err != nil {
		return finish(err)
	}
	if a.appID <= 0 || !bytes.Equal(body, a.body) {
		return finish(errors.New("VOD music request must preserve the validated model and output count"))
	}
	overrides, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return finish(err)
	}
	// Do not allow channel headers to alter a signed action or credential.
	for name := range overrides {
		switch strings.ToLower(name) {
		case "authorization", "host", "content-type", "x-tc-action", "x-tc-version", "x-tc-timestamp", "x-tc-region", "x-tc-token":
			return finish(errors.New("VOD signature headers cannot be overridden"))
		}
	}
	// This header must precede the first SSE heartbeat: setting it only when
	// the final error is presented is too late once HTTP headers are committed.
	c.Header("x-should-retry", "false")
	info.IsStream = false
	if info.ClientWantsStream {
		stop, err := channel.StartRequiredDownstreamKeepAlive(c, 15*time.Second)
		if err != nil {
			return finish(err)
		}
		defer stop()
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), a.pollTimeout)
	defer cancel()
	queryContext := c.Copy()
	queryContext.Request = c.Request.WithContext(ctx)
	result.ResultUnknown = true
	submission, err := a.call(queryContext, info, "CreateAigcAudioTask", body)
	result.TaskID, result.RequestID = submission.Response.TaskID, submission.Response.RequestID
	if err != nil {
		if submission.Response.Error != nil && result.TaskID == "" {
			result.ResultUnknown = false // Explicit rejection, no accepted task.
		}
		return finish(fmt.Errorf("music submission failed or result unknown: %w", err))
	}
	if result.TaskID == "" {
		return finish(errors.New("VOD music submission omitted TaskId; result unknown"))
	}
	logger.LogInfo(c.Request.Context(), fmt.Sprintf("VOD music accepted task=%s request=%s", result.TaskID, result.RequestID))
	query, _ := common.Marshal(map[string]any{"SubAppId": a.appID, "TaskId": result.TaskID})
	for {
		timer := time.NewTimer(a.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return finish(errors.New("VOD music result unknown; query the original task"))
		case <-timer.C:
		}
		polled, err := a.call(queryContext, info, "DescribeTaskDetail", query)
		if err != nil {
			return finish(fmt.Errorf("VOD music query failed; query the original task: %w", err))
		}
		task := polled.Response.Task
		if task == nil || task.TaskID != result.TaskID {
			return finish(errors.New("VOD music query returned a missing or different task"))
		}
		switch task.Status {
		case "WAITING", "PROCESSING":
			continue
		case "FINISH":
			if task.ErrCode != 0 || task.ErrCodeExt != "" {
				result.ResultUnknown = false
				return finish(fmt.Errorf("VOD music generation failed (%d %s): %s", task.ErrCode, task.ErrCodeExt, task.Message))
			}
			if len(task.Output.AudioInfos) != 1 {
				return finish(errors.New("VOD music must return exactly one audio result"))
			}
			audioURL := task.Output.AudioInfos[0].FileURL
			parsed, err := url.Parse(audioURL)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
				return finish(errors.New("VOD music returned an invalid audio URL"))
			}
			result.AudioURL = audioURL
			return finish(nil)
		default:
			return finish(fmt.Errorf("VOD music unexpected task status %q", task.Status))
		}
	}
}

func (a *VODMusicAdaptor) DoResponse(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(response)
	var result vodMusicResult
	err := common.DecodeJson(response.Body, &result)
	if err != nil || result.Error != "" || result.AudioURL == "" {
		message := result.Error
		if message == "" {
			message = "invalid VOD music result"
		}
		cause := fmt.Errorf("%s (task_id=%s, request_id=%s)", message, result.TaskID, result.RequestID)
		if result.ResultUnknown || err != nil {
			return nil, vodMusicUnknownError(result, cause)
		}
		return nil, types.NewOpenAIError(cause, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if info.ClientWantsStream {
		format := a.outputFormat
		if format == "" {
			format = "mp3"
		}
		helper.SetEventStreamHeaders(c)
		if err := helper.ObjectData(c, map[string]any{"type": "speech.audio.done", "audio_url": result.AudioURL, "format": format, "task_id": result.TaskID}); err != nil {
			return nil, vodMusicUnknownError(result, err)
		}
	} else {
		c.Header("X-Upstream-Task-Id", result.TaskID)
		c.Redirect(http.StatusFound, result.AudioURL)
	}
	return &dto.Usage{PromptTokens: 1, TotalTokens: 1}, nil
}

// Only our fixed copy is user-facing; raw provider failures stay in diagnostics.
func vodMusicUnknownError(result vodMusicResult, cause error) *types.NewAPIError {
	message := "音频结果尚未确认，供应商可能已收费。不要重新生成，请查询原任务；如无法查询，请联系支持核查。"
	if result.TaskID == "" {
		message += " 未取得上游任务号，请凭本次请求号联系支持核查。"
	}
	message += fmt.Sprintf(" (task_id=%s, request_id=%s)", result.TaskID, result.RequestID)
	apiErr := types.NewOpenAIError(cause, types.ErrorCodeVODMusicResultUnknown, http.StatusUnprocessableEntity,
		types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
	apiErr.OriginalErr = cause
	apiErr.SetMessage(message)
	return apiErr
}
