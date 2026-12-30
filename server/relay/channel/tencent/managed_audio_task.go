package tencent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Existing task dispatch/poll/funding own the lifecycle. Native audio builders
// own supplier validation; managed execution requests URL output exclusively.
// This adapter never emits audio bytes or polls from the public task GET.
type ManagedAudioTaskAdaptor struct {
	taskcommon.BaseBilling
	info                 *relaycommon.RelayInfo
	body                 []byte
	endpoint             string
	vod                  bool
	selfHosted           bool
	mureka               bool
	selfHostedInputChars int
}

func (a *ManagedAudioTaskAdaptor) Init(info *relaycommon.RelayInfo) {
	copy := *info
	if info.ChannelMeta != nil {
		meta := *info.ChannelMeta
		copy.ChannelMeta = &meta
	}
	copy.RelayMode = relayconstant.RelayModeAudioSpeech
	a.info = &copy
	a.vod = strings.HasPrefix(info.ApiKey, "vod|")
	a.mureka = false
	a.selfHosted = info.ChannelType == constant.ChannelTypeOpenAI && service.ResolveSelfHostedUtilityOpenAIModel(info.OriginModelName, info.UpstreamModelName) == service.SelfHostedQwen3TTSModel
	if a.selfHosted {
		if service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl) == nil {
			a.endpoint = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/") + "/v1/audio/speech"
		} else {
			a.endpoint = ""
		}
		return
	}
	base := strings.TrimRight(ResolveBaseURL(info.ApiKey, info.ChannelBaseUrl), "/")
	if a.vod {
		if base == "" || base == strings.TrimRight(constant.ChannelBaseURLs[constant.ChannelTypeTencent], "/") {
			base = vodImageBaseURL
		}
		a.endpoint = strings.TrimRight(base, "/") + "/"
	} else if isTokenHubSeedAudioModel(info.UpstreamModelName) || isTokenHubSeedAudioModel(info.OriginModelName) {
		a.endpoint = base + wandSeedAudioTTSPath
	} else if isTokenHubSpeechModel(info.UpstreamModelName) || isTokenHubSpeechModel(info.OriginModelName) {
		a.endpoint = base + wandTTSPath
	} else if isTokenHubMurekaMusicModel(info.UpstreamModelName) || isTokenHubMurekaMusicModel(info.OriginModelName) {
		a.mureka = true
		a.endpoint = base + wandMurekaGenerationPath
	} else if isTokenHubMusicModel(info.UpstreamModelName) || isTokenHubMusicModel(info.OriginModelName) {
		a.endpoint = base + wandMusicPath
	}

}
func (a *ManagedAudioTaskAdaptor) GetChannelName() string { return "managed audio" }
func (a *ManagedAudioTaskAdaptor) GetModelList() []string { return nil }
func (a *ManagedAudioTaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	fail := func(err error) *dto.TaskError {
		return service.TaskErrorWrapperLocal(err, "invalid_audio_parameters", 400)
	}
	if a.info == nil || (info.ChannelType != constant.ChannelTypeTencent && info.ChannelType != constant.ChannelTypeOpenAI) {
		return fail(errors.New("this route does not support managed audio"))
	}
	var req dto.AudioRequest
	if common.UnmarshalBodyReusable(c, &req) != nil {
		return fail(errors.New("invalid audio request"))
	}
	// The second validation runs after model mapping. Public aliases cannot alter
	// the selected native model or transport.
	req.Model = info.UpstreamModelName
	if req.Model == "" {
		req.Model = info.OriginModelName
	}
	if err := helper.ModelMappedHelper(c, info, nil); err != nil {
		return fail(err)
	}
	req.Model = info.UpstreamModelName
	if req.Model == "" {
		req.Model = info.OriginModelName
	}
	a.Init(info)
	a.info.UpstreamModelName = req.Model
	if info.ChannelType == constant.ChannelTypeOpenAI && !a.selfHosted {
		return fail(errors.New("this route does not support managed audio"))
	}
	operation := c.GetString("managed_media_operation")
	capability := service.ManagedAudioCapabilityForRoute(info.ChannelType, info.OriginModelName, req.Model)
	if capability == nil || (operation != "" && !common.StringsContains(capability.Operations, operation)) {
		return fail(errors.New("unsupported managed audio operation"))
	}
	if req.Instructions != "" && !isTokenHubSeedAudioModel(req.Model) && !a.selfHosted {
		return fail(errors.New("selected audio route does not support instructions"))
	}
	if req.Pitch != nil && !common.StringsContains(capability.Options, "pitch") {
		return fail(errors.New("selected audio route does not support pitch"))
	}
	if req.Volume != nil && !common.StringsContains(capability.Options, "volume") {
		return fail(errors.New("selected audio route does not support volume"))
	}
	if len(req.Metadata) > 0 {
		var meta map[string]any
		if common.Unmarshal(req.Metadata, &meta) != nil || meta == nil {
			return fail(errors.New("metadata must be a JSON object"))
		}
		for key := range meta {
			if key == "references" {
				if len(capability.ReferenceKinds) == 0 {
					return fail(errors.New("selected audio route does not support references"))
				}
				continue
			}
			if !common.StringsContains(capability.Options, key) {
				return fail(fmt.Errorf("selected audio route does not support %s", key))
			}
		}
	}
	if a.selfHosted {
		if err := service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl); err != nil {
			return service.TaskErrorWrapperLocal(err, "invalid_channel_route", http.StatusServiceUnavailable)
		}
		if operation != "" && operation != "synthesize" {
			return fail(errors.New("audio operation is not supported by selected route"))
		}
		input, voice, refAudioURL, charCount, err := service.ValidateSelfHostedQwen3TTSRequest(req)
		if err != nil {
			return fail(err)
		}
		a.selfHostedInputChars = charCount
		wire := map[string]any{
			"model":           req.Model,
			"input":           input,
			"voice":           voice,
			"response_format": "mp3",
			"output_format":   "url",
		}
		if req.Speed != nil {
			wire["speed"] = *req.Speed
		}
		if refAudioURL == "" {
			if instr := strings.TrimSpace(req.Instructions); instr != "" {
				wire["instructions"] = instr
			}
		}
		if refText := extractOptionalJSONString(req.RefText, req.Metadata, "ref_text"); refText != "" {
			wire["ref_text"] = refText
		}
		if lang := extractOptionalJSONString(req.Language, req.Metadata, "language"); lang != "" {
			wire["language"] = lang
		}
		if refAudioURL != "" {
			wire["metadata"] = map[string]any{
				"references": []map[string]string{{"audio_url": refAudioURL}},
			}
		}
		var marshalErr error
		a.body, marshalErr = common.Marshal(wire)
		if marshalErr != nil {
			return fail(errors.New("invalid audio body"))
		}
		a.endpoint = strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/") + "/v1/audio/speech"
		if operation == "" {
			operation = "synthesize"
		}
		info.Action = "audio_" + operation
		return nil
	}
	if operation == "synthesize" && (a.vod || (!isTokenHubSpeechModel(req.Model) && !isTokenHubSeedAudioModel(req.Model))) || operation == "generate" && (isTokenHubSpeechModel(req.Model) || isTokenHubSeedAudioModel(req.Model)) {
		return fail(errors.New("audio operation is not supported by selected route"))
	}
	a.vod = strings.HasPrefix(info.ApiKey, "vod|")
	var err error
	if a.vod {
		native := &VODMusicAdaptor{}
		native.Init(a.info)
		reader, convertErr := native.buildAudioRequest(c, a.info, req, false)
		if convertErr != nil {
			return fail(convertErr)
		}
		a.body, err = io.ReadAll(reader)
		a.endpoint, convertErr = native.GetRequestURL(a.info)
		if convertErr != nil {
			return fail(convertErr)
		}
	} else if IsTokenHubAPIKey(info.ApiKey) {
		base := strings.TrimRight(ResolveBaseURL(info.ApiKey, info.ChannelBaseUrl), "/")
		switch {
		case isTokenHubSeedAudioModel(req.Model):
			native, e := buildTokenHubSeedAudioRequest(a.info, req)
			if e != nil {
				return fail(e)
			}
			native.OutputFormat = "url"
			a.body, err = common.Marshal(native)
			a.endpoint = base + wandSeedAudioTTSPath
		case isTokenHubSpeechModel(req.Model):
			native, e := buildTokenHubSpeechRequest(a.info, req)
			if e != nil {
				return fail(e)
			}
			native.OutputFormat = "url"
			a.body, err = common.Marshal(native)
			a.endpoint = base + wandTTSPath
		case isTokenHubMurekaMusicModel(req.Model):
			subPath, native, e := buildTokenHubMurekaMusicRequest(a.info, req)
			if e != nil {
				return fail(e)
			}
			a.mureka = true
			a.body, err = common.Marshal(native)
			a.endpoint = base + subPath
		case isTokenHubMusicModel(req.Model):
			native, e := buildTokenHubMusicRequest(a.info, req)
			if e != nil {
				return fail(e)
			}
			native.OutputFormat = "url"
			a.body, err = common.Marshal(native)
			if err == nil && len(req.Metadata) > 0 {
				var fields map[string]any
				var options map[string]any
				if common.Unmarshal(a.body, &fields) == nil && common.Unmarshal(req.Metadata, &options) == nil {
					for _, key := range []string{"is_instrumental", "lyrics_optimizer"} {
						if value, present := options[key]; present {
							fields[key] = value
						}
					}
					a.body, err = common.Marshal(fields)
				}
			}
			a.endpoint = base + wandMusicPath
		default:
			return fail(errors.New("selected native audio route does not support managed URL results"))
		}
	} else {
		return fail(errors.New("selected audio credentials do not support managed tasks"))
	}
	if err != nil {
		return fail(errors.New("invalid audio body"))
	}
	info.Action = "audio_" + operation
	return nil
}
func (a *ManagedAudioTaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if a.selfHosted {
		base := ""
		if info != nil {
			base = info.ChannelBaseUrl
		} else if a.info != nil {
			base = a.info.ChannelBaseUrl
		}
		if err := service.ValidateSelfHostedOpenAIBaseURL(base); err != nil {
			return "", err
		}
	}
	if a.endpoint == "" {
		return "", errors.New("audio route missing")
	}
	return a.endpoint, nil
}
func (a *ManagedAudioTaskAdaptor) BuildRequestBody(_ *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if len(a.body) == 0 || (a.vod && (!info.PriceData.UsePrice || info.PriceData.ModelPrice <= 0)) {
		return nil, errors.New("audio request or fixed VOD price unavailable")
	}
	return bytes.NewReader(a.body), nil
}
func (a *ManagedAudioTaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	if a.vod {
		return SignVODRequest(req, info.ApiKey, "CreateAigcAudioTask", a.body, time.Now().Unix())
	}
	req.Header.Set("Authorization", "Bearer "+info.ApiKey)
	if a.selfHosted && service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl) == nil {
		if service.IsExternalAPIKeyContext(c) {
			req.Header.Set(constant.HeaderBeefTVPriority, "low")
		} else {
			req.Header.Set(constant.HeaderBeefTVPriority, "high")
		}
	}
	return nil
}
func (a *ManagedAudioTaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (*http.Response, error) {
	if a.selfHosted {
		if err := service.ValidateSelfHostedOpenAIBaseURL(info.ChannelBaseUrl); err != nil {
			return nil, service.WrapVideoSubmitPreSendError(c, err)
		}
	}
	raw, err := io.ReadAll(io.LimitReader(reader, service.MaxDirectImageResponseBytes+1))
	if a.body == nil {
		a.body = raw
	}
	if err != nil || !bytes.Equal(raw, a.body) {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio parameter overrides cannot change the validated wire"))
	}
	if a.selfHosted && a.selfHostedInputChars <= 0 && len(raw) > 0 {
		var sent struct {
			Input string `json:"input"`
		}
		if common.Unmarshal(raw, &sent) == nil {
			a.selfHostedInputChars = len([]rune(strings.TrimSpace(sent.Input)))
		}
	}
	if int64(len(raw)) > service.MaxDirectImageResponseBytes {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio control body exceeds limit"))
	}
	if strings.TrimSpace(a.endpoint) == "" {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio route missing"))
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, a.endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio request unavailable"))
	}
	if err = a.BuildRequestHeader(c, req, info); err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	client, err := service.GetHttpClientWithProxy(info.ChannelSetting.Proxy)
	if err != nil || client == nil {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio transport unavailable"))
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	const maxConcurrencyRetries = 3
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			req, err = http.NewRequestWithContext(c.Request.Context(), http.MethodPost, a.endpoint, bytes.NewReader(raw))
			if err != nil {
				return nil, service.WrapVideoSubmitPreSendError(c, errors.New("audio request unavailable"))
			}
			if err = a.BuildRequestHeader(c, req, info); err != nil {
				return nil, service.WrapVideoSubmitPreSendError(c, err)
			}
		}
		resp, doErr := noRedirect.Do(req)
		if doErr != nil || resp == nil {
			return resp, doErr
		}
		// TokenHub sync audio endpoints return HTTP 429 with code 429005 when
		// concurrent slots are full and upstream queueing is disabled. Because
		// this gateway rejection never creates a task or charges quota, bounded
		// jittered retries safely absorb burst spikes before surfacing 429.
		if !a.vod && !a.selfHosted && resp.StatusCode == http.StatusTooManyRequests && attempt < maxConcurrencyRetries {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			_ = resp.Body.Close()
			if readErr == nil && isTokenHubConcurrencyLimitRejection(body) {
				if waitErr := managedAudioRetryWait(c.Request.Context(), attempt); waitErr == nil {
					continue
				}
			}
			resp.Body = io.NopCloser(bytes.NewReader(body))
			return resp, nil
		}
		return resp, nil
	}
}

var managedAudioRetryBackoffs = []time.Duration{
	800 * time.Millisecond,
	1800 * time.Millisecond,
	3500 * time.Millisecond,
}

var managedAudioRetryWait = func(ctx context.Context, attempt int) error {
	base := managedAudioRetryBackoffs[len(managedAudioRetryBackoffs)-1]
	if attempt >= 0 && attempt < len(managedAudioRetryBackoffs) {
		base = managedAudioRetryBackoffs[attempt]
	}
	jitter := time.Duration(time.Now().UnixNano()%300) * time.Millisecond
	timer := time.NewTimer(base + jitter)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isTokenHubConcurrencyLimitRejection(body []byte) bool {
	lower := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.Contains(lower, "429005") || strings.Contains(lower, "concurrency limit reached")
}

func extractOptionalJSONString(topLevel []byte, metadata []byte, key string) string {
	if len(topLevel) > 0 && string(topLevel) != "null" {
		var val string
		if common.Unmarshal(topLevel, &val) == nil && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val)
		}
	}
	if len(metadata) > 0 {
		var m map[string]any
		if common.Unmarshal(metadata, &m) == nil {
			if raw, ok := m[key].(string); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	return ""
}
func (a *ManagedAudioTaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	if a.selfHosted && resp != nil {
		if pool := relaycommon.NormalizeSelfHostedExecPool(resp.Header.Get(constant.HeaderBeefTVExecPool)); pool != "" {
			common.SetContextKey(c, constant.ContextKeyExecPool, pool)
		}
		resp.Header.Del(constant.HeaderBeefTVExecPool)
		if resp.StatusCode == http.StatusTooManyRequests {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
			if len(raw) > 0 {
				c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(raw)))
			}
			c.Set("video_submission_rejected", true)
			if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" {
				c.Set("video_provider_retry_after", retryAfter)
			}
			return "", nil, service.TaskErrorWrapperLocal(errors.New("当前音频生成通道繁忙，本次未扣费，请稍后重试"), "audio_rate_limited", http.StatusTooManyRequests)
		}
	}
	fail := func(message string) (string, []byte, *dto.TaskError) {
		return "", nil, service.TaskErrorWrapperLocal(errors.New(message), "audio_result_unknown", 502)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, service.MaxDirectImageResponseBytes+1))
	if err != nil || int64(len(raw)) > service.MaxDirectImageResponseBytes {
		return fail("audio control result unavailable; retain original attempt")
	}
	id := ""
	var data []byte
	if a.vod {
		var envelope vodMusicEnvelope
		if common.Unmarshal(raw, &envelope) != nil {
			return fail("invalid audio submission result")
		}
		if envelope.Response.Error != nil {
			c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(raw)))
			c.Set("video_submission_rejected", true)
			return fail(describeVODAudioRejection(envelope.Response.Error.Code, envelope.Response.Error.Message))
		}
		id = envelope.Response.TaskID
		if id == "" {
			return fail("audio provider identity unavailable")
		}
		data, _ = common.Marshal(relaycommon.TaskInfo{TaskID: id, Status: model.TaskStatusSubmitted})
	} else if a.mureka || (info != nil && ((info.ChannelMeta != nil && isTokenHubMurekaMusicModel(info.UpstreamModelName)) || isTokenHubMurekaMusicModel(info.OriginModelName))) {
		audioURL, usage, failedMsg, rejected, parseErr := parseTokenHubMurekaAudioResponse(raw)
		if parseErr != nil {
			return fail("invalid native audio result")
		}
		if failedMsg != "" {
			if rejected {
				c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(raw)))
				c.Set("video_submission_rejected", true)
			}
			return fail(failedMsg)
		}
		if !service.IsDirectImageHTTPS(audioURL) {
			return fail("original audio result is unconfirmed or not a public URL")
		}
		if info == nil || info.TaskRelayInfo == nil {
			return fail("audio task metadata unavailable")
		}
		if !info.PriceData.UsePrice && usage <= 0 {
			return fail("original audio usage is unconfirmed")
		}
		id = "local:" + info.PublicTaskID
		data, _ = common.Marshal(relaycommon.TaskInfo{TaskID: id, Status: model.TaskStatusSuccess, Url: audioURL, TotalTokens: usage})
	} else {
		var upstream tokenHubAudioResponse
		if common.Unmarshal(raw, &upstream) != nil {
			if a.selfHosted {
				var simpleErr struct {
					Error string `json:"error"`
				}
				if common.Unmarshal(raw, &simpleErr) == nil && strings.TrimSpace(simpleErr.Error) != "" {
					c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(raw)))
					c.Set("video_submission_rejected", true)
					return fail(describeManagedAudioUpstreamRejection(tokenHubAudioResponse{
						Error: &tokenHubUpstreamError{Message: strings.TrimSpace(simpleErr.Error)},
					}))
				}
			}
			return fail("invalid native audio result")
		}
		if upstream.Error.isSet() || upstream.BaseResp.StatusCode != 0 || upstream.Code != 0 {
			c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(raw)))
			c.Set("video_submission_rejected", true)
			return fail(describeManagedAudioUpstreamRejection(upstream))
		}
		audioURL := upstream.Data.Audio
		completed := upstream.Data.Status == 2
		if strings.EqualFold(strings.TrimSpace(upstream.Object), "tts.sa") || strings.TrimSpace(upstream.Status) != "" {
			completed = strings.EqualFold(strings.TrimSpace(upstream.Status), "completed")
			if strings.TrimSpace(upstream.Output.Data) != "" {
				audioURL = strings.TrimSpace(upstream.Output.Data)
			}
		}
		if !completed || !service.IsDirectImageHTTPS(audioURL) {
			return fail("original audio result is unconfirmed or not a public URL")
		}
		var usage int
		if a.selfHosted {
			switch {
			case upstream.ExtraInfo.UsageCharacters > 0:
				usage = int(upstream.ExtraInfo.UsageCharacters)
			case upstream.Usage.Chars > 0:
				usage = upstream.Usage.Chars
			case a.selfHostedInputChars > 0:
				usage = a.selfHostedInputChars
			}
			if usage <= 0 && len(a.body) > 0 {
				var sent struct {
					Input string `json:"input"`
				}
				if common.Unmarshal(a.body, &sent) == nil {
					usage = len([]rune(strings.TrimSpace(sent.Input)))
				}
			}
		} else {
			usage = upstream.Usage.TotalTokens
			if usage == 0 {
				usage = upstream.Usage.MusicTotalTokens
			}
			if usage == 0 {
				usage = upstream.TokenHubUsage.TotalTokens
			}
			if upstream.ExtraInfo.UsageCharacters > 0 {
				usage = int(upstream.ExtraInfo.UsageCharacters)
			}
			if !info.PriceData.UsePrice && info.ChannelMeta != nil && isTokenHubSpeechModel(info.UpstreamModelName) && upstream.ExtraInfo.UsageCharacters <= 0 {
				return fail("original speech character usage is unconfirmed")
			}
		}
		if !info.PriceData.UsePrice && usage <= 0 {
			return fail("original audio usage is unconfirmed")
		}
		id = "local:" + info.PublicTaskID
		data, _ = common.Marshal(relaycommon.TaskInfo{TaskID: id, Status: model.TaskStatusSuccess, Url: audioURL, TotalTokens: usage})
	}
	c.JSON(202, gin.H{"task_id": info.PublicTaskID})
	return id, data, nil
}
func (a *ManagedAudioTaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}
func (a *ManagedAudioTaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	if id == "" {
		return nil, errors.New("audio provider identity missing")
	}
	var result relaycommon.TaskInfo
	if strings.HasPrefix(id, "local:") {
		var task model.Task
		if err := model.DB.WithContext(ctx).Select("data").Where("task_id = ? AND platform = ?", strings.TrimPrefix(id, "local:"), constant.TaskPlatformManagedAudio).First(&task).Error; err != nil {
			return nil, err
		}
		if common.Unmarshal(task.Data, &result) != nil || result.TaskID != id {
			return nil, errors.New("original audio result missing")
		}
	} else {
		app, _, _, err := ParseVODCredential(key)
		if err != nil {
			return nil, errors.New("original audio credential unavailable")
		}
		payload, _ := common.Marshal(map[string]any{"SubAppId": app, "TaskId": id})
		if base == "" || base == constant.ChannelBaseURLs[constant.ChannelTypeTencent] {
			base = vodImageBaseURL
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/", bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		if err = SignVODRequest(req, key, "DescribeTaskDetail", payload, time.Now().Unix()); err != nil {
			return nil, err
		}
		client, err := service.GetHttpClientWithProxy(proxy)
		if err != nil {
			return nil, err
		}
		noRedirect := *client
		noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := noRedirect.Do(req)
		if err != nil {
			return nil, errors.New("original audio task query unavailable")
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, service.MaxDirectImageResponseBytes+1))
		if err != nil || resp.StatusCode != 200 || int64(len(raw)) > service.MaxDirectImageResponseBytes {
			return nil, errors.New("original audio task query unavailable")
		}
		var envelope vodMusicEnvelope
		if common.Unmarshal(raw, &envelope) != nil || envelope.Response.Error != nil || envelope.Response.Task == nil || envelope.Response.Task.TaskID != id {
			return nil, errors.New("original audio query identity mismatch")
		}
		task := envelope.Response.Task
		result.TaskID = id
		switch task.Status {
		case "WAITING":
			result.Status = model.TaskStatusSubmitted
		case "PROCESSING":
			result.Status = model.TaskStatusInProgress
		case "FINISH":
			if task.ErrCode != 0 || task.ErrCodeExt != "" {
				result.Status = model.TaskStatusFailure
				result.Reason = describeVODAudioTaskFailure(task.ErrCode, task.ErrCodeExt, task.Message)
			} else {
				if len(task.Output.AudioInfos) != 1 || !service.IsDirectImageHTTPS(task.Output.AudioInfos[0].FileURL) {
					return nil, relaycommon.NewTerminalSuccessMissingOutputError("original audio output unavailable")
				}
				result.Status = model.TaskStatusSuccess
				result.Url = task.Output.AudioInfos[0].FileURL
			}
		default:
			return nil, errors.New("original audio status unknown")
		}
	}
	raw, err := common.Marshal(result)
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(raw))}, err
}
func (a *ManagedAudioTaskAdaptor) ParseTaskResult(raw []byte) (*relaycommon.TaskInfo, error) {
	var result relaycommon.TaskInfo
	if common.Unmarshal(raw, &result) != nil || result.TaskID == "" {
		return nil, fmt.Errorf("invalid original audio task")
	}
	switch model.TaskStatus(result.Status) {
	case model.TaskStatusSubmitted, model.TaskStatusInProgress, model.TaskStatusFailure:
	case model.TaskStatusSuccess:
		if !relaycommon.IsDeliverableHTTPSMediaURL(result.Url) {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("original audio output unavailable")
		}
	default:
		return nil, errors.New("unknown audio status")
	}
	return &result, nil
}

// Request/trace/session ID fields are gateway data the user cannot act on.
// A message that mentions one is not shown at all rather than cut apart; the
// full supplier body stays in the task's private diagnostic.
var managedAudioTraceIDPattern = regexp.MustCompile(`(?i)\b(?:x-)?(?:request|trace|log|session)[_\s-]*id\b`)

const managedAudioRejectedMessage = "音频服务拒绝了这次请求，请调整内容后重试"

func describeManagedAudioUpstreamRejection(upstream tokenHubAudioResponse) string {
	var raw string
	if upstream.Error.isSet() {
		raw = upstream.Error.Message + " " + upstream.Error.MessageZH + " " + upstream.Error.Code
	}
	if upstream.BaseResp.StatusMsg != "" {
		raw += " " + upstream.BaseResp.StatusMsg
	}
	if upstream.Message != "" {
		raw += " " + upstream.Message
	}
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(lower, "readabletextratiotoolow") || strings.Contains(lower, "readable text ratio") || strings.Contains(lower, "no readable text") || strings.Contains(lower, "45002001"):
		return "提示词中可朗读的台词占比过低，请补充需要朗读的台词内容后重试"
	case strings.Contains(lower, "audio reference duration") || strings.Contains(lower, "reference duration") || strings.Contains(lower, "45001117"):
		return "参考音频时长超出限制（需在 1～30 秒之间），请裁剪参考音频后重试"
	case strings.Contains(lower, "text length too long"):
		if strings.EqualFold(strings.TrimSpace(upstream.Object), "tts.sa") {
			return seedAudioTextTooLongMessage
		}
		return "文字太长了，请删减或分成几段生成"
	case strings.Contains(lower, "durationoutofrange") || strings.Contains(lower, "40000020"):
		return "生成的音频预计时长超出上限（单次最长 2 分钟），请缩短台词后重试"
	case strings.Contains(lower, "reference size") || strings.Contains(lower, "45001001"):
		return "参考素材文件大小超出限制，请压缩或裁剪后重试"
	case strings.Contains(lower, "llmsafetyfiltertriggered") || strings.Contains(lower, "sensitivecontentdetected") || strings.Contains(lower, "safety filter") || strings.Contains(lower, "audit") || strings.Contains(lower, "45001130") || strings.Contains(lower, "45001127") || strings.Contains(lower, "sensitive"):
		return "提示词或参考素材触发安全审核拦截，请调整内容后重试"
	case strings.Contains(lower, "429005") || strings.Contains(lower, "concurrency limit reached"):
		return "当前语音服务并发已满，本次未扣费，请稍后重试"
	case strings.Contains(lower, "504001") || strings.Contains(lower, "codegatewaytimeout") || strings.Contains(lower, "upstream response timed out"):
		return "语音合成上游响应超时，请稍后查询任务状态或缩短文本后重试"
	case strings.Contains(lower, "45000030") || strings.Contains(lower, "fail to convert model to resource_id"):
		return "音频服务暂时无法匹配当前模型资源，本次未扣费，请稍后重试或切换其他音频模型"
	case strings.Contains(lower, "45001115") || strings.Contains(lower, "invalid voice") || strings.Contains(lower, "invalid speaker") || strings.Contains(lower, "45002000") || strings.Contains(lower, "access to this voice_id") || strings.Contains(lower, "voice id not exist") || strings.Contains(lower, "voice_id not exist") || strings.Contains(lower, "voice does not exist") || (strings.Contains(lower, "speaker") && strings.Contains(lower, "not found")):
		return "所选音色不存在或不可用，本次未扣费，请切换其他预设音色或使用全能参考模式"
	case strings.Contains(lower, "image") && (strings.Contains(lower, "invalid") || strings.Contains(lower, "decode") || strings.Contains(lower, "download")):
		return "参考图片无法识别，请更换清晰的人物或角色图片后重试"
	case strings.Contains(lower, "audio") && (strings.Contains(lower, "decode") || strings.Contains(lower, "download") || strings.Contains(lower, "format")):
		return "参考音频无法读取或格式不支持，请更换有效的 MP3 或 WAV 音频后重试"
	case isManagedAudioInternalUpstreamFailure(upstream, lower):
		return relaycommon.ManagedAudioInternalTaskPublicMessage
	default:
		// An unrecognised rejection keeps the supplier's own words so the user
		// still sees why; message_zh is a generic label and adds nothing.
		var detail string
		if upstream.Error.isSet() {
			detail = upstream.Error.Message
		}
		detail = firstNonEmpty(strings.TrimSpace(detail), strings.TrimSpace(upstream.BaseResp.StatusMsg), strings.TrimSpace(upstream.Message))
		if managedAudioTraceIDPattern.MatchString(detail) {
			return managedAudioRejectedMessage
		}
		detail = strings.TrimSpace(common.MaskSensitiveInfo(detail))
		if runes := []rune(detail); len(runes) > 200 {
			detail = string(runes[:200]) + "…"
		}
		if strings.IndexFunc(detail, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
			return managedAudioRejectedMessage
		}
		// The task read path applies the same normalisation; running it to a
		// fixed point here keeps the stored reason identical to what the user
		// is shown (one pass can leave a trailing "." once a URL is removed).
		// Each changing pass shortens the capped text, so 256 passes suffice.
		message := "音频服务拒绝了这次请求：" + detail
		stable := false
		for i := 0; i < 256 && !stable; i++ {
			next, _ := relaycommon.NormalizeTaskPublicError(message, "")
			stable = next == message
			message = next
		}
		if !stable || strings.TrimSpace(message) == "" {
			return managedAudioRejectedMessage
		}
		return message
	}
}

func isManagedAudioInternalUpstreamFailure(upstream tokenHubAudioResponse, lower string) bool {
	if upstream.Code == 55001309 || upstream.Code == 500 || upstream.Code == 502 || upstream.Code == 503 || upstream.Code == 504 {
		return true
	}
	if upstream.Error != nil {
		switch strings.ToLower(strings.TrimSpace(upstream.Error.Code)) {
		case "55001309", "500", "502", "503", "504", "internal_error", "internalerror", "internal_server_error", "service_unavailable":
			return true
		}
	}
	return strings.Contains(lower, "api status 5") ||
		strings.Contains(lower, "internal server error") ||
		strings.Contains(lower, "internalserviceerror") ||
		strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, ", body: {")
}

// SanitizeManagedAudioSubmitError maps a non-200 managed audio upstream response
// (such as TokenHub 429005 concurrency limits or 502 business rejections) into
// caller-safe Chinese copy so raw supplier JSON never leaks to end users.
func SanitizeManagedAudioSubmitError(statusCode int, raw []byte) (string, string, int) {
	var upstream tokenHubAudioResponse
	if common.Unmarshal(raw, &upstream) != nil || (!upstream.Error.isSet() && upstream.BaseResp.StatusCode == 0 && upstream.Code == 0 && strings.TrimSpace(upstream.Message) == "") {
		var simpleErr struct {
			Error string `json:"error"`
		}
		if common.Unmarshal(raw, &simpleErr) == nil && strings.TrimSpace(simpleErr.Error) != "" {
			upstream.Error = &tokenHubUpstreamError{Message: strings.TrimSpace(simpleErr.Error)}
		} else {
			if statusCode == http.StatusTooManyRequests {
				return "当前语音服务并发已满，本次未扣费，请稍后重试", "audio_rate_limited", statusCode
			}
			if statusCode == http.StatusGatewayTimeout {
				return "语音合成上游响应超时，请稍后查询任务状态或缩短文本后重试", "audio_provider_error", statusCode
			}
			if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
				return relaycommon.ManagedAudioInternalTaskPublicMessage, "audio_provider_error", http.StatusBadGateway
			}
			if statusCode >= 500 {
				return relaycommon.ManagedAudioInternalTaskPublicMessage, "audio_provider_error", statusCode
			}
			return managedAudioRejectedMessage, "invalid_audio_parameters", statusCode
		}
	}
	msg := describeManagedAudioUpstreamRejection(upstream)
	code := "invalid_audio_parameters"
	callerStatus := statusCode
	switch {
	case statusCode == http.StatusTooManyRequests || isTokenHubConcurrencyLimitRejection(raw):
		code = "audio_rate_limited"
	case statusCode >= 500 && !service.ManagedAudioExplicitlyRejected(statusCode, raw):
		code = "audio_provider_error"
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		code = "audio_provider_error"
		callerStatus = http.StatusBadGateway
		msg = relaycommon.ManagedAudioInternalTaskPublicMessage
	}
	return msg, code, callerStatus
}

func isVODInternalOrSupplierErrorCode(code string) bool {
	lower := strings.ToLower(strings.TrimSpace(code))
	for _, prefix := range []string{
		"authfailure", "unauthorizedoperation", "accessdenied", "internalerror",
		"resourceinsufficient", "resourceunavailable", "failedoperation.balanceinsufficient",
		"failedoperation.arrears", "serviceunavailable",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func describeVODAudioRejection(code, message string) string {
	lowerCode := strings.ToLower(strings.TrimSpace(code))
	lowerMsg := strings.ToLower(strings.TrimSpace(message))
	if isVODInternalOrSupplierErrorCode(code) {
		return managedAudioRejectedMessage
	}
	if strings.HasPrefix(lowerCode, "requestlimitexceeded") || strings.HasPrefix(lowerCode, "limitexceeded") || strings.Contains(lowerMsg, "concurrency") || strings.Contains(lowerMsg, "too many requests") {
		return "当前音频生成通道繁忙，本次未扣费，请稍后重试"
	}
	if strings.Contains(lowerCode, "sensitive") || strings.Contains(lowerCode, "safety") || strings.Contains(lowerCode, "audit") ||
		strings.Contains(lowerMsg, "sensitive") || strings.Contains(lowerMsg, "safety") || strings.Contains(lowerMsg, "audit") ||
		strings.Contains(message, "敏感") || strings.Contains(message, "审核") || strings.Contains(message, "违规") {
		return "提示词或歌词触发安全审核拦截，请调整内容后重试"
	}
	return describeManagedAudioUpstreamRejection(tokenHubAudioResponse{
		Error: &tokenHubUpstreamError{Code: strings.TrimSpace(code), Message: strings.TrimSpace(message)},
	})
}

func isVODInternalTaskFailure(errCode int, errCodeExt, message string) bool {
	if isVODInternalOrSupplierErrorCode(errCodeExt) {
		return true
	}
	// Tencent VOD reserves negative, 10000..19999, and 70000+ numeric codes
	// (e.g. 70000 = InternalError) for service/system failures rather than caller input errors.
	if errCode < 0 || (errCode >= 10000 && errCode < 20000) || errCode >= 70000 {
		return true
	}
	trimmed := strings.TrimSpace(message)
	lowerMsg := strings.ToLower(trimmed)
	for _, keyword := range []string{
		"internal error", "internalerror", "secretid", "secretkey", "authorization",
		"signature", "accessdenied", "unauthorized", "balance insufficient", "arrears",
		"内部服务错误", "内部错误", "系统错误", "服务异常", "鉴权", "密钥", "欠费", "余额不足", "无权限",
	} {
		if strings.Contains(lowerMsg, keyword) || strings.Contains(trimmed, keyword) {
			return true
		}
	}
	return false
}

func describeVODAudioTaskFailure(errCode int, errCodeExt, message string) string {
	if isVODInternalTaskFailure(errCode, errCodeExt, message) {
		return "音频生成失败，请稍后重试"
	}
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return "音频生成失败，请调整提示词或歌词后重试"
	}
	lowerExt := strings.ToLower(strings.TrimSpace(errCodeExt))
	lower := strings.ToLower(trimmed)
	if strings.Contains(lowerExt, "sensitive") || strings.Contains(lowerExt, "safety") || strings.Contains(lowerExt, "audit") ||
		strings.Contains(lower, "sensitive") || strings.Contains(lower, "safety") || strings.Contains(lower, "audit") ||
		strings.Contains(trimmed, "敏感") || strings.Contains(trimmed, "审核") || strings.Contains(trimmed, "违规") {
		return "提示词或歌词触发安全审核拦截，请调整内容后重试"
	}
	if managedAudioTraceIDPattern.MatchString(trimmed) {
		return "音频生成失败，请调整提示词或歌词后重试"
	}
	detail := strings.TrimSpace(common.MaskSensitiveInfo(trimmed))
	if runes := []rune(detail); len(runes) > 200 {
		detail = string(runes[:200]) + "…"
	}
	if strings.IndexFunc(detail, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) < 0 {
		return "音频生成失败，请调整提示词或歌词后重试"
	}
	out := "音频生成失败：" + detail
	stable := false
	for i := 0; i < 256 && !stable; i++ {
		next, _ := relaycommon.NormalizeTaskPublicError(out, "")
		stable = next == out
		out = next
	}
	if !stable || strings.TrimSpace(out) == "" {
		return "音频生成失败，请调整提示词或歌词后重试"
	}
	return out
}
