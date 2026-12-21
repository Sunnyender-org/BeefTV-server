package vod

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/ali"
	tasksandai "github.com/QuantumNous/new-api/relay/channel/task/sandai"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const BaseURL = "https://vod.tencentcloudapi.com"

type TaskAdaptor struct {
	taskcommon.BaseBilling
	key, baseURL  string
	plan          *ali.AliVideoRequest
	vega          *vegaPlan
	magi          *tasksandai.SubmitPlan
	kling         *vodKlingPlan
	pixverse      *vodPixVersePlan
	upstream      string
	action        string
	materialOwner string
	materialProxy string
	wandBilling   *relaycommon.WandVideoBilling
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.key, a.baseURL = info.ApiKey, info.ChannelBaseUrl
	if a.baseURL == "" || a.baseURL == constant.ChannelBaseURLs[constant.ChannelTypeTencent] {
		a.baseURL = BaseURL
	}
	info.ChannelBaseUrl = a.baseURL
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if isVODMagi2Request(c, info) {
		return a.validateMagi2(c, info)
	}
	if isVODKlingRequest(c, info) || (info != nil && constant.IsKlingV4VideoModel(info.OriginModelName)) {
		return a.validateVODKling(c, info)
	}
	if isVODPixVerseRequest(c, info) || (info != nil && constant.IsPixVerseV7Model(info.OriginModelName)) {
		return a.validateVODPixVerse(c, info)
	}
	if err := relaycommon.ValidateMultipartDirect(c, info); err != nil {
		return err
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_request", http.StatusBadRequest)
	}
	if relaycommon.IsVODVegaUpstream(relaycommon.ResolveWandVideoUpstream(c, info)) || relaycommon.WandVideoMapping(info.OriginModelName) != "" {
		return a.validateVega(c, info, req)
	}
	if req.Model != ratio_setting.Wan3VideoModel || (info.UpstreamModelName != "" && info.UpstreamModelName != ratio_setting.Wan3VideoModel && info.UpstreamModelName != "vod/Wan/3.0") {
		return service.TaskErrorWrapperLocal(errors.New("VOD Wan requires wan3.0-video mapped to vod/Wan/3.0"), "invalid_video_parameters", http.StatusBadRequest)
	}
	a.plan, err = ali.BuildWan3Request(req)
	if err == nil {
		err = validatePlan(a.plan)
	}
	if err == nil {
		if refErr := ali.ValidateWan3ReferenceVideos(c.Request.Context(), a.plan); refErr != nil {
			return service.TaskErrorWrapperLocal(refErr, "invalid_reference_video", http.StatusBadRequest)
		}
	}
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	info.Action = ali.Wan3TaskAction(a.plan)
	info.ReferenceMediaKinds = ali.Wan3MediaKinds(a.plan)
	return nil
}

func validatePlan(p *ali.AliVideoRequest) error {
	if p.Parameters.Seed != nil {
		return errors.New("VOD Wan does not document seed support")
	}
	if !common.StringsContains(ratio_setting.Wan3VODRatios(), p.Parameters.Ratio) {
		return errors.New("VOD Wan supports adaptive, 16:9, 9:16, 4:3, 3:4 and 1:1")
	}
	for _, media := range p.Input.Media {
		if media.Type == "file" || media.Type == "link" {
			return errors.New("VOD Wan supports image, video and audio references; file/link inputs are not documented")
		}
		if strings.HasPrefix(media.URL, "data:") {
			if _, _, err := service.ValidateInlineReferenceImage(media.URL); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.vega != nil {
		return a.estimateVega(c, info)
	}
	if a.magi != nil {
		return a.estimateMagi2(c, info)
	}
	if a.kling != nil {
		return a.estimateVODKling(c, info)
	}
	if a.pixverse != nil {
		return a.estimateVODPixVerse(c, info)
	}
	if a.plan == nil {
		return nil
	}
	hasReferenceVideo := false
	for _, media := range a.plan.Input.Media {
		if media.Type == "reference_video" {
			hasReferenceVideo = true
			break
		}
	}
	measuredRefSeconds := ali.MeasuredReferenceVideoSeconds(c, a.plan.Input.Media)
	seconds := ratio_setting.Wan3EstimatedReserveSecondsWithMeasured(a.plan.Parameters.Duration, hasReferenceVideo, measuredRefSeconds)
	ratio, _ := ratio_setting.Wan3ResolutionRatio(a.plan.Parameters.Resolution)
	return map[string]float64{"seconds": float64(seconds), "resolution-" + a.plan.Parameters.Resolution: ratio}
}

// ReferenceVideoURLsForReserve exposes normalized Wan 3.0 reference_video URLs
// already parsed into a.plan so managed COS durations can be probed before reservation.
func (a *TaskAdaptor) ReferenceVideoURLsForReserve(_ *gin.Context, _ *relaycommon.RelayInfo) []string {
	if a.pixverse != nil {
		return a.pixverse.ReferenceVideoURL
	}
	if a.vega != nil {
		if relaycommon.IsWandVega15LiteVersion(a.vega.version) {
			urls := make([]string, 0, len(a.vega.files))
			for _, f := range a.vega.files {
				if strings.EqualFold(f["Category"], "Video") {
					if u := strings.TrimSpace(f["Url"]); u != "" {
						urls = append(urls, u)
					}
				}
			}
			return urls
		}
		return nil
	}
	if a.plan == nil {
		return nil
	}
	urls := make([]string, 0, len(a.plan.Input.Media))
	for _, media := range a.plan.Input.Media {
		if media.Type == "reference_video" {
			if u := strings.TrimSpace(media.URL); u != "" {
				urls = append(urls, u)
			}
		}
	}
	return urls
}

func (a *TaskAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return strings.TrimRight(a.baseURL, "/") + "/", nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.vega != nil {
		return a.buildVegaBody(info)
	}
	if a.magi != nil || isVODMagi2Request(c, info) {
		return a.buildMagi2Body(c, info)
	}
	if a.kling != nil || isVODKlingRequest(c, info) {
		return a.buildVODKlingBody(c, info)
	}
	if a.pixverse != nil || isVODPixVerseRequest(c, info) {
		return a.buildVODPixVerseBody(c, info)
	}
	if a.plan == nil {
		req, err := relaycommon.GetTaskRequest(c)
		if err != nil {
			return nil, err
		}
		a.plan, err = ali.BuildWan3Request(req)
		if err != nil {
			return nil, err
		}
	}
	if err := validatePlan(a.plan); err != nil {
		return nil, err
	}
	app, _, _, err := tencent.ParseVODCredential(a.key)
	if err != nil {
		return nil, err
	}
	p := a.plan.Parameters
	out := map[string]any{"StorageMode": "Temporary", "Duration": p.Duration, "Resolution": p.Resolution}
	if p.Ratio != "" && p.Ratio != "adaptive" {
		out["AspectRatio"] = p.Ratio
	}
	if p.Watermark != nil {
		out["LogoAdd"] = enabled(*p.Watermark)
	}
	if p.Audio != nil {
		out["AudioGeneration"] = enabled(*p.Audio)
	}
	body := map[string]any{"SubAppId": app, "ModelName": "Wan", "ModelVersion": "3.0", "Prompt": a.plan.Input.Prompt, "OutputConfig": out}
	if a.plan.Input.NegativePrompt != "" {
		body["NegativePrompt"] = a.plan.Input.NegativePrompt
	}
	if p.PromptExtend != nil {
		body["EnhancePrompt"] = enabled(*p.PromptExtend)
	}
	files := []map[string]string{}
	for _, media := range a.plan.Input.Media {
		category, usage := "Image", "Reference"
		switch media.Type {
		case "first_frame":
			usage = "FirstFrame"
		case "last_frame":
			usage = "LastFrame"
		case "reference_video":
			category = "Video"
		case "reference_audio":
			category = "Audio"
		}
		files = append(files, map[string]string{"Type": "Url", "Url": media.URL, "Category": category, "Usage": usage})
	}
	if len(files) > 0 {
		body["FileInfos"] = files
	}
	if info != nil && info.TaskRelayInfo != nil && info.PublicTaskID != "" {
		if _, exists := body["SessionContext"]; !exists {
			if ctxToken := service.SignedTaskCallbackContext(info.PublicTaskID, 0); ctxToken != "" {
				body["SessionContext"] = ctxToken
			}
		}
	}
	data, err := common.Marshal(body)
	return bytes.NewReader(data), err
}

var vodStandaloneVSTokenPattern = regexp.MustCompile(`\bvs\b`)

func containsVODSupplierToken(lower string) bool {
	for _, tok := range []string{
		"wand-vega", "tencent", "sv25", "vega15", "vega1",
		"1.5-flash", "2.5-flash", "1.5-pro", "1.0-pro", "1.0-lite", "1.5-lite",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return vodStandaloneVSTokenPattern.MatchString(lower)
}

func enabled(b bool) string {
	if b {
		return "Enabled"
	}
	return "Disabled"
}

func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return err
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	overrides, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return err
	}
	if len(overrides) > 0 {
		return errors.New("VOD video signature headers cannot be overridden")
	}
	return tencent.SignVODRequest(req, a.key, "CreateAigcVideoTask", body, time.Now().Unix())
}

func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (*http.Response, error) {
	body, err := a.prepareMaterials(c, info, body)
	if err != nil {
		if c != nil {
			c.Set(service.VideoProviderDiagnosticKey, err.Error())
		}
		common.SysError(fmt.Sprintf("video material preparation failed owner=%s: %v", info.PublicTaskID, err))
		globalVODMaterialRegistry.ReleaseTaskPins(info.PublicTaskID)
		cleanupMaterials(a.baseURL, a.key, info.ChannelSetting.Proxy, a.materialOwner)
		return nil, &service.VideoSubmitPreSendError{Err: errors.New(relaycommon.FormatReferenceAssetPrepError(c, info, err))}
	}
	resp, err := channel.DoTaskApiRequest(a, c, info, body)
	if err == nil && resp != nil {
		switch resp.StatusCode {
		case 400, 401, 402, 403, 404, 413, 422, 429:
			globalVODMaterialRegistry.ReleaseTaskPins(info.PublicTaskID)
			cleanupMaterials(a.baseURL, a.key, info.ChannelSetting.Proxy, a.materialOwner)
		}
	}
	return resp, err
}

type envelope struct {
	Response struct {
		TaskID    string                          `json:"TaskId"`
		RequestID string                          `json:"RequestId"`
		Error     *struct{ Code, Message string } `json:"Error"`
		Task      *videoTask                      `json:"AigcVideoTask"`
	} `json:"Response"`
}
type videoTask struct {
	TaskID     string `json:"TaskId"`
	Status     string `json:"Status"`
	ErrCode    int    `json:"ErrCode"`
	ErrCodeExt string `json:"ErrCodeExt"`
	Message    string `json:"Message"`
	Input      struct {
		ModelName    string `json:"ModelName"`
		ModelVersion string `json:"ModelVersion"`
		Files        []struct {
			Category string `json:"Category"`
		} `json:"FileInfos"`
		OutputConfig struct {
			Duration   float64 `json:"Duration"`
			Resolution string  `json:"Resolution"`
		} `json:"OutputConfig"`
	} `json:"Input"`
	Output struct {
		Files []struct {
			URL       string `json:"FileUrl"`
			UsageType string `json:"UsageType"`
			MetaData  *struct {
				Width         int     `json:"Width"`
				Height        int     `json:"Height"`
				VideoDuration float64 `json:"VideoDuration"`
				VideoStreams  []struct {
					Width  int     `json:"Width"`
					Height int     `json:"Height"`
					FPS    float64 `json:"Fps"`
				} `json:"VideoStreamSet"`
			} `json:"MetaData"`
		} `json:"FileInfos"`
		Usage struct {
			TotalSeconds     float64  `json:"TotalSeconds"`
			InputSeconds     *float64 `json:"InputSeconds"`
			OutputSeconds    *float64 `json:"OutputSeconds"`
			CompletionTokens *int     `json:"CompletionTokens"`
			TotalTokens      *int     `json:"TotalTokens"`
		} `json:"Usage"`
	} `json:"Output"`
}

// vodRequestParameterRejection names the documented request-parameter codes for
// CreateAigcVideoTask. An exact list, not a prefix: a prefix would also swallow
// the dedup rejections (InvalidParameterValue.SessionId and
// InvalidParameterValue.UniqueIdentifier), which mean a paid task for that
// identifier may already exist, and unknown subcodes this gateway cannot judge.
// Those keep the unknown/reconciliation path instead.
// Codes: https://cloud.tencent.com/product/266/126239 and
// https://cloud.tencent.com/document/api/266/31774
func vodRequestParameterRejection(code string) bool {
	switch code {
	case "InvalidParameter",
		"InvalidParameterValue",
		"MissingParameter",
		"InvalidParameterValue.FileId",
		"InvalidParameterValue.SessionContextTooLong",
		"InvalidParameterValue.SessionIdTooLong",
		"InvalidParameterValue.SubAppId":
		return true
	}
	return false
}

func vodRateLimitRejection(code string) bool {
	return strings.HasPrefix(code, "RequestLimitExceeded") ||
		strings.HasPrefix(code, "LimitExceeded") ||
		strings.HasPrefix(code, "ResourceInsufficient")
}

// vodAccountRejection names service-level refusals that arrive before any task
// exists, so the reservation can be released without guessing about creation.
// They are not the caller's parameter mistake, so they keep the channel-failure
// presentation.
func vodAccountRejection(code string) bool {
	switch {
	case strings.HasPrefix(code, "AuthFailure"),
		strings.HasPrefix(code, "UnauthorizedOperation"),
		vodRateLimitRejection(code):
		return true
	}
	return false
}

func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var result envelope
	if err != nil || common.Unmarshal(body, &result) != nil {
		return "", nil, service.TaskErrorWrapper(errors.New("VOD submission result is unknown"), "invalid_response", http.StatusBadGateway)
	}
	if result.Response.Error != nil {
		if c != nil {
			c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(body)))
			c.Set(service.VideoProviderStatusKey, resp.StatusCode)
		}
		code := strings.TrimSpace(result.Response.Error.Code)
		// A rejection only proves that this create did not start when the reply
		// carries no task identity. An error next to a TaskId means the supplier
		// already owns a task, so acceptance stays unknown for reconciliation.
		if strings.TrimSpace(result.Response.TaskID) != "" {
			return "", body, service.TaskErrorWrapper(fmt.Errorf("VOD create answered %s with task identity; submission result is unknown", code), "invalid_response", http.StatusBadGateway)
		}
		// Marking the submission rejected releases the reservation, so it needs
		// proof that no task was created: either a documented request-parameter
		// code or a service-level refusal. Dedup and unknown subcodes prove
		// neither and keep reconciliation.
		switch {
		case vodRequestParameterRejection(code):
			c.Set("video_submission_rejected", true)
			cleanupMaterials(a.baseURL, a.key, info.ChannelSetting.Proxy, a.materialOwner)
			// The caller can fix this by changing the request — most often a
			// prompt the supplier will not take — so say so and name the code.
			return "", body, service.TaskErrorWrapperLocal(
				errors.New(i18n.TForSite(c, i18n.MsgRelayVideoCreateRejected, map[string]any{"Code": code})),
				"vod_create_error", http.StatusBadRequest)
		case vodRateLimitRejection(code) && (a.magi != nil || isVODMagi2Request(c, info) || a.kling != nil || isVODKlingRequest(c, info) || a.pixverse != nil || isVODPixVerseRequest(c, info)):
			c.Set("video_submission_rejected", true)
			cleanupMaterials(a.baseURL, a.key, info.ChannelSetting.Proxy, a.materialOwner)
			return "", body, service.TaskErrorWrapper(errors.New("Video generation service is temporarily busy; please retry shortly"), "upstream_crowded", http.StatusTooManyRequests)
		case vodAccountRejection(code):
			c.Set("video_submission_rejected", true)
			cleanupMaterials(a.baseURL, a.key, info.ChannelSetting.Proxy, a.materialOwner)
		}
		return "", body, service.TaskErrorWrapper(fmt.Errorf("VOD create error: %s", code), "vod_create_error", http.StatusBadGateway)
	}
	if strings.TrimSpace(result.Response.TaskID) == "" {
		return "", body, service.TaskErrorWrapper(errors.New("VOD omitted TaskId; submission result is unknown"), "invalid_response", http.StatusBadGateway)
	}
	video := dto.NewOpenAIVideo()
	video.ID = info.PublicTaskID
	video.TaskID = info.PublicTaskID
	video.Model = info.OriginModelName
	video.CreatedAt = common.GetTimestamp()
	c.JSON(http.StatusOK, video)
	return result.Response.TaskID, body, nil
}

func (a *TaskAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}
func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, base, key string, body map[string]any, proxy string) (*http.Response, error) {
	a.wandBilling, _ = body["wand_video_billing"].(*relaycommon.WandVideoBilling)
	a.upstream, _ = body["model"].(string)
	a.action, _ = body["action"].(string)
	id, _ := body["task_id"].(string)
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("VOD query requires task_id")
	}
	app, _, _, err := tencent.ParseVODCredential(key)
	if err != nil {
		return nil, err
	}
	if base == "" || base == constant.ChannelBaseURLs[constant.ChannelTypeTencent] {
		base = BaseURL
	}
	payload, err := common.Marshal(map[string]any{"SubAppId": app, "TaskId": id})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if err = tencent.SignVODRequest(req, key, "DescribeTaskDetail", payload, time.Now().Unix()); err != nil {
		return nil, err
	}
	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, err
	}
	a.baseURL, a.key, a.materialProxy = base, key, proxy
	return client.Do(req)
}

func (a *TaskAdaptor) ParseTaskResult(body []byte) (*relaycommon.TaskInfo, error) {
	var result envelope
	if err := common.Unmarshal(body, &result); err != nil {
		return nil, errors.New("invalid VOD query result")
	}
	if result.Response.Error != nil {
		return nil, fmt.Errorf("VOD query error: %s", result.Response.Error.Code)
	}
	t := result.Response.Task
	if t == nil || t.TaskID == "" {
		return nil, errors.New("VOD query omitted video task")
	}
	r := &relaycommon.TaskInfo{TaskID: t.TaskID}
	switch t.Status {
	case "WAITING":
		r.Status = model.TaskStatusQueued
		r.Progress = "10%"
	case "PROCESSING":
		r.Status = model.TaskStatusInProgress
		r.Progress = "50%"
	case "FINISH":
		if t.ErrCode != 0 || t.ErrCodeExt != "" {
			r.Status = model.TaskStatusFailure
			r.Progress = "100%"
			r.ErrorCode = t.ErrCodeExt
			r.Reason = relaycommon.SanitizePollFailureReason(t.Message)
			if relaycommon.IsVODVegaUpstream(a.upstream) {
				normalized, _ := relaycommon.NormalizeTaskPublicError(r.Reason, t.ErrCodeExt)
				lowerNorm := strings.ToLower(normalized)
				if normalized != "" && !containsVODSupplierToken(lowerNorm) {
					r.Reason = normalized
				} else {
					r.Reason = "视频生成失败，请保留任务编号联系支持"
				}
			} else if _, _, isWanMedia := relaycommon.NormalizeWan3MediaError(r.Reason, t.ErrCodeExt, nil, true); isWanMedia {
				// Preserve sanitized raw Wan 3.0 media[N] reason so read-time
				// projection can attribute exact ReferenceMediaKinds slots and zh/en copy.
			} else if normalized, _ := relaycommon.NormalizeTaskPublicError(r.Reason, t.ErrCodeExt); normalized != "" {
				r.Reason = normalized
			}
			return r, nil
		}
		if relaycommon.IsVODVegaUpstream(a.upstream) {
			return parseVegaResultWithBilling(t, a.upstream, a.wandBilling)
		}
		if isVODMagi2Upstream(a.upstream) || (strings.EqualFold(strings.TrimSpace(t.Input.ModelName), "MAGI") && strings.TrimSpace(t.Input.ModelVersion) == "2.0") {
			return parseMagi2Result(t)
		}
		if isVODKlingUpstream(a.upstream) || isVODKlingTaskModel(t.Input.ModelName, t.Input.ModelVersion) {
			return parseVODKlingResult(t, a.upstream)
		}
		if isVODPixVerseUpstream(a.upstream) || isVODPixVerseTaskModel(t.Input.ModelName, t.Input.ModelVersion) {
			return parseVODPixVerseResult(t, a.upstream)
		}
		return parseWan3Result(t, a.action)
	default:
		return nil, errors.New("VOD task status is unknown; retain original task")
	}
	return r, nil
}

func parseWan3Result(t *videoTask, action string) (*relaycommon.TaskInfo, error) {
	if t.Input.ModelName != "Wan" || t.Input.ModelVersion != "3.0" {
		return nil, errors.New("VOD task model does not match Wan 3.0")
	}
	var (
		videoURL      string
		videoDuration float64
	)
	for _, f := range t.Output.Files {
		u := strings.TrimSpace(f.URL)
		if u == "" || strings.EqualFold(strings.TrimSpace(f.UsageType), "last_frame_url") {
			continue
		}
		videoURL = u
		if f.MetaData != nil && !math.IsNaN(f.MetaData.VideoDuration) && !math.IsInf(f.MetaData.VideoDuration, 0) && f.MetaData.VideoDuration > 0 {
			videoDuration = f.MetaData.VideoDuration
		}
		break
	}
	if videoURL == "" {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD task is missing its video")
	}
	parsedURL, urlErr := url.Parse(videoURL)
	if urlErr != nil || parsedURL.Scheme != "https" || parsedURL.Host == "" || parsedURL.User != nil {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD task has no valid HTTPS video URL")
	}
	if _, ok := ratio_setting.Wan3ResolutionRatio(t.Input.OutputConfig.Resolution); !ok {
		return nil, errors.New("finished VOD task has an unpriced resolution")
	}
	maxOut := float64(ratio_setting.Wan3MaxDuration)
	if d := t.Input.OutputConfig.Duration; !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 && d < maxOut {
		maxOut = d
	}
	noRefVideo := action == constant.TaskActionText2Video ||
		action == constant.TaskActionImage2Video ||
		action == constant.TaskActionFirstTailGenerate
	if !noRefVideo && len(t.Input.Files) > 0 {
		allTyped := true
		hasRefVideo := false
		for _, f := range t.Input.Files {
			cat := strings.TrimSpace(f.Category)
			if cat == "" {
				allTyped = false
				continue
			}
			if strings.EqualFold(cat, "Video") {
				hasRefVideo = true
				break
			}
		}
		if allTyped && !hasRefVideo {
			noRefVideo = true
		}
	}
	usage := t.Output.Usage
	total := usage.TotalSeconds
	if math.IsNaN(total) || math.IsInf(total, 0) || total < 0 {
		return nil, errors.New("finished VOD task is missing valid TotalSeconds")
	}
	var outSec float64
	hasOutSec := false
	if usage.OutputSeconds != nil {
		outSec = *usage.OutputSeconds
		if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec < 0 {
			return nil, errors.New("finished VOD task has invalid OutputSeconds")
		}
		if outSec > maxOut+0.05 {
			return nil, fmt.Errorf("finished VOD task OutputSeconds %.2f exceeds cap %.0f", outSec, maxOut)
		}
		if outSec > maxOut {
			outSec = maxOut
		}
		hasOutSec = outSec > 0
	}
	var inSec float64
	hasInSec := false
	if !noRefVideo && usage.InputSeconds != nil {
		inSec = *usage.InputSeconds
		if math.IsNaN(inSec) || math.IsInf(inSec, 0) || inSec < 0 {
			return nil, errors.New("finished VOD task has invalid InputSeconds")
		}
		if inSec > float64(ratio_setting.Wan3MaxBillableReferenceSeconds)+0.05 {
			return nil, fmt.Errorf("finished VOD task InputSeconds %.2f exceeds cap %d", inSec, ratio_setting.Wan3MaxBillableReferenceSeconds)
		}
		if inSec > float64(ratio_setting.Wan3MaxBillableReferenceSeconds) {
			inSec = float64(ratio_setting.Wan3MaxBillableReferenceSeconds)
		}
		hasInSec = true
	}

	// VOD procurement usage can arrive as a zeroed/split stub. Derive a missing
	// TotalSeconds from the output/input split or output metadata instead of
	// stranding a finished video in infinite query_error retries.
	if total == 0 {
		switch {
		case noRefVideo && hasOutSec:
			total = outSec
		case noRefVideo && videoDuration > 0:
			derived := math.Round(videoDuration)
			if derived < 1 {
				derived = 1
			}
			if derived > maxOut {
				derived = maxOut
			}
			total = derived
		case !noRefVideo && hasOutSec && hasInSec:
			total = outSec + inSec
		case !noRefVideo && hasOutSec:
			total = outSec
		case !noRefVideo && videoDuration > 0:
			outSec = math.Round(videoDuration)
			if outSec < 1 {
				outSec = 1
			}
			if outSec > maxOut {
				outSec = maxOut
			}
			hasOutSec = true
			if hasInSec {
				total = outSec + inSec
			} else {
				total = outSec
			}
		}
	}
	if noRefVideo && hasOutSec {
		// Without a reference video, VOD InputSeconds and any input-inclusive
		// TotalSeconds are unused procurement fields; bill output seconds only.
		total = outSec
	}
	if total <= 0 {
		return nil, errors.New("finished VOD task is missing valid TotalSeconds")
	}
	if total > float64(ratio_setting.Wan3MaxBillableSeconds)+0.05 {
		return nil, fmt.Errorf("finished VOD task TotalSeconds %.2f exceeds cap %d", total, ratio_setting.Wan3MaxBillableSeconds)
	}
	if total > float64(ratio_setting.Wan3MaxBillableSeconds) {
		total = float64(ratio_setting.Wan3MaxBillableSeconds)
	}
	maxTotal := maxOut + float64(ratio_setting.Wan3MaxBillableReferenceSeconds)
	if noRefVideo {
		maxTotal = maxOut
	}
	if total > maxTotal && total <= maxTotal+0.05 {
		total = maxTotal
	}
	r := &relaycommon.TaskInfo{
		TaskID:            t.TaskID,
		Status:            model.TaskStatusSuccess,
		Progress:          "100%",
		Url:               videoURL,
		BillableSeconds:   total,
		BillingResolution: t.Input.OutputConfig.Resolution,
	}
	if noRefVideo {
		if hasOutSec {
			zero := 0.0
			r.BillableOutputSeconds = &outSec
			r.BillableInputSeconds = &zero
		}
	} else if hasOutSec || usage.InputSeconds != nil {
		if !hasInSec {
			inSec = total - outSec
			hasInSec = true
		}
		if math.IsNaN(inSec) || math.IsInf(inSec, 0) || inSec < 0 {
			return nil, errors.New("finished VOD task has invalid InputSeconds")
		}
		if inSec > float64(ratio_setting.Wan3MaxBillableReferenceSeconds)+0.05 {
			return nil, fmt.Errorf("finished VOD task InputSeconds %.2f exceeds cap %d", inSec, ratio_setting.Wan3MaxBillableReferenceSeconds)
		}
		if inSec > float64(ratio_setting.Wan3MaxBillableReferenceSeconds) {
			inSec = float64(ratio_setting.Wan3MaxBillableReferenceSeconds)
		}
		if math.Abs((outSec+inSec)-total) <= 0.05 && (usage.InputSeconds != nil || inSec <= 1e-6) {
			// Keep BillableSeconds strictly equal to outSec+inSec after clamping
			// so downstream split-rate billing (<= 1e-4 invariant) never disagrees.
			total = outSec + inSec
			r.BillableSeconds = total
			r.BillableOutputSeconds = &outSec
			r.BillableInputSeconds = &inSec
		}
	}
	if total > maxTotal+0.05 {
		return nil, fmt.Errorf("finished VOD task TotalSeconds %.2f exceeds cap %.0f", total, maxTotal)
	}
	return r, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	a.upstream = task.Properties.UpstreamModelName
	a.action = task.Action
	a.wandBilling = nil
	if task.PrivateData.BillingContext != nil {
		a.wandBilling = task.PrivateData.BillingContext.WandVideoBilling
	}
	video := dto.NewOpenAIVideo()
	video.ID = task.TaskID
	video.TaskID = task.TaskID
	video.Model = task.Properties.OriginModelName
	video.Status = task.Status.ToVideoStatus()
	video.CreatedAt = task.CreatedAt
	video.SetProgressStr(task.Progress)
	if task.Status == model.TaskStatusSuccess {
		result, err := a.ParseTaskResult(task.Data)
		if err != nil {
			return nil, err
		}
		video.SetMetadata("url", result.Url)
		if relaycommon.IsVODVegaUpstream(a.upstream) {
			var response envelope
			if err := common.Unmarshal(task.Data, &response); err != nil {
				return nil, err
			}
			for _, file := range response.Response.Task.Output.Files {
				if file.UsageType == "last_frame_url" && strings.TrimSpace(file.URL) != "" {
					video.SetMetadata("last_frame_url", file.URL)
				}
			}
			if result.TotalTokens > 0 {
				video.SetMetadata("usage", map[string]int{"completion_tokens": result.CompletionTokens, "total_tokens": result.TotalTokens})
			}
			video.SetMetadata("resolution", strings.ToLower(result.BillingResolution))
			if strings.EqualFold(result.BillingResolution, "480P") && strings.HasSuffix(a.upstream, "/1.5-pro") {
				video.SetMetadata("draft", true)
			}
		} else if common.IsVODKling45PreviewUpstream(a.upstream) || (isVODKlingUpstream(a.upstream) && constant.IsKlingV45PreviewModel(task.Properties.OriginModelName)) {
			if strings.TrimSpace(result.BillingResolution) != "" {
				video.SetMetadata("resolution", strings.ToLower(result.BillingResolution))
			}
			if strings.EqualFold(result.BillingResolution, "480P") {
				video.SetMetadata("draft", true)
			}
		} else if common.IsVODPixVerseUpstreamModel(a.upstream) || constant.IsPixVerseV7Model(task.Properties.OriginModelName) {
			if strings.TrimSpace(result.BillingResolution) != "" {
				video.SetMetadata("resolution", strings.ToLower(result.BillingResolution))
			}
		}
	}
	if task.Status == model.TaskStatusFailure {
		fallbackCode := strings.TrimSpace(task.PrivateData.FailureErrorCode)
		if fallbackCode == "" {
			fallbackCode = "video_generation_failed"
		}
		msg, code := relaycommon.NormalizeTaskPublicErrorWithMediaKinds(task.FailReason, fallbackCode, task.PrivateData.ReferenceMediaKinds)
		video.Error = &dto.OpenAIVideoError{Code: code, Message: msg}
	}
	return common.Marshal(video)
}
func (a *TaskAdaptor) GetModelList() []string { return []string{ratio_setting.Wan3VideoModel} }
func (a *TaskAdaptor) GetChannelName() string { return "tencent-vod-wan" }
