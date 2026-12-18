package ali

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
)

// ============================
// Request / Response structures
// ============================

// AliVideoRequest 阿里通义万相视频生成请求
type AliVideoRequest struct {
	Model      string              `json:"model"`
	Input      AliVideoInput       `json:"input"`
	Parameters *AliVideoParameters `json:"parameters,omitempty"`
}

// AliVideoInput 视频输入参数
type AliVideoInput struct {
	Media []AliVideoMedia `json:"media,omitempty"`

	Prompt         string `json:"prompt,omitempty"`          // 文本提示词
	ImgURL         string `json:"img_url,omitempty"`         // 首帧图像URL或Base64（图生视频）
	FirstFrameURL  string `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	AudioURL       string `json:"audio_url,omitempty"`       // 音频URL（wan2.5支持）
	NegativePrompt string `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string `json:"template,omitempty"`        // 视频特效模板
}

// AliVideoParameters 视频参数
type AliVideoParameters struct {
	ReferenceTaskType string `json:"reference_task_type,omitempty"`
	Ratio             string `json:"ratio,omitempty"`
	Resolution        string `json:"resolution,omitempty"`        // 分辨率: 480P/720P/1080P/4K
	DynamicRange      string `json:"dynamic_range,omitempty"`     // 动态范围: sdr/hdr（仅 happywan-prime 4K 支持 hdr）
	Size              string `json:"size,omitempty"`              // 尺寸: 如 "832*480"（文生视频）
	Duration          int    `json:"duration,omitempty"`          // 时长: Wan3 2-30秒, HappyWan 2-45秒或-1
	PromptExtend      *bool  `json:"prompt_extend,omitempty"`     // 是否开启prompt智能改写
	Watermark         *bool  `json:"watermark,omitempty"`         // 是否添加水印
	Audio             *bool  `json:"audio,omitempty"`             // 是否添加音频
	ReturnLastFrame   *bool  `json:"return_last_frame,omitempty"` // 是否返回生成视频尾帧（HappyWan）
	OutputFormat      string `json:"output_format,omitempty"`     // 输出视频格式: mp4/mov（HappyWan）
	Seed              *int   `json:"seed,omitempty"`              // 随机数种子
}

// AliVideoResponse 阿里通义万相响应
type AliVideoResponse struct {
	Output    AliVideoOutput `json:"output"`
	RequestID string         `json:"request_id"`
	Code      string         `json:"code,omitempty"`
	Message   string         `json:"message,omitempty"`
	Usage     *AliUsage      `json:"usage,omitempty"`
	Error     *struct {
		Code    string `json:"code,omitempty"`
		Type    string `json:"type,omitempty"`
		Message string `json:"message,omitempty"`
	} `json:"error,omitempty"`
}

// AliVideoOutput 输出信息
type AliVideoOutput struct {
	TaskID        string `json:"task_id"`
	TaskStatus    string `json:"task_status"`
	SubmitTime    string `json:"submit_time,omitempty"`
	ScheduledTime string `json:"scheduled_time,omitempty"`
	EndTime       string `json:"end_time,omitempty"`
	OrigPrompt    string `json:"orig_prompt,omitempty"`
	ActualPrompt  string `json:"actual_prompt,omitempty"`
	VideoURL      string `json:"video_url,omitempty"`
	LastFrameURL  string `json:"last_frame_url,omitempty"`
	OutputFormat  string `json:"output_format,omitempty"`
	Code          string `json:"code,omitempty"`
	Message       string `json:"message,omitempty"`
}

// AliUsage 使用统计
type AliUsage struct {
	Duration            json.Number  `json:"duration,omitempty"`
	OutputVideoDuration json.Number  `json:"output_video_duration,omitempty"`
	InputVideoDuration  json.Number  `json:"input_video_duration,omitempty"`
	VideoCount          dto.IntValue `json:"video_count,omitempty"`
	SR                  dto.IntValue `json:"SR,omitempty"`
	DynamicRange        string       `json:"dynamic_range,omitempty"`
	FPS                 dto.IntValue `json:"fps,omitempty"`
	Ratio               string       `json:"ratio,omitempty"`
	OutputFormat        string       `json:"output_format,omitempty"`
	ServedModel         string       `json:"served_model,omitempty"`
}

type AliMetadata struct {
	// Input 相关
	AudioURL       string `json:"audio_url,omitempty"`       // 音频URL
	ImgURL         string `json:"img_url,omitempty"`         // 图片URL（图生视频）
	FirstFrameURL  string `json:"first_frame_url,omitempty"` // 首帧图片URL（首尾帧生视频）
	LastFrameURL   string `json:"last_frame_url,omitempty"`  // 尾帧图片URL（首尾帧生视频）
	NegativePrompt string `json:"negative_prompt,omitempty"` // 反向提示词
	Template       string `json:"template,omitempty"`        // 视频特效模板

	// Parameters 相关
	Resolution   *string `json:"resolution,omitempty"`    // 分辨率: 480P/720P/1080P
	Size         *string `json:"size,omitempty"`          // 尺寸: 如 "832*480"
	Duration     *int    `json:"duration,omitempty"`      // 时长
	PromptExtend *bool   `json:"prompt_extend,omitempty"` // 是否开启prompt智能改写
	Watermark    *bool   `json:"watermark,omitempty"`     // 是否添加水印
	Audio        *bool   `json:"audio,omitempty"`         // 是否添加音频
	Seed         *int    `json:"seed,omitempty"`          // 随机数种子
}

// ============================
// Adaptor implementation
// ============================

type TaskAdaptor struct {
	taskcommon.BaseBilling
	ChannelType int
	apiKey      string
	baseURL     string
}

func (a *TaskAdaptor) Init(info *relaycommon.RelayInfo) {
	a.ChannelType = info.ChannelType
	a.baseURL = info.ChannelBaseUrl
	a.apiKey = info.ApiKey
}

// ReferenceVideoURLsForReserve exposes normalized reference_video URLs for
// Ali Wan 3.0 / HappyWan submissions so the relay layer can probe managed COS
// durations before reservation without importing vendor adaptors.
func (a *TaskAdaptor) ReferenceVideoURLsForReserve(c *gin.Context, info *relaycommon.RelayInfo) []string {
	if c == nil || info == nil {
		return nil
	}
	upstreamModel := ""
	if info.ChannelMeta != nil {
		upstreamModel = info.UpstreamModelName
	}
	if !ratio_setting.IsAliOmniVideoModel(info.OriginModelName) && !ratio_setting.IsAliOmniVideoModel(upstreamModel) {
		return nil
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}
	return ReferenceVideoURLs(info, req)
}

func (a *TaskAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) (taskErr *dto.TaskError) {
	// ValidateMultipartDirect 负责解析并将原始 TaskSubmitReq 存入 context
	if taskErr := relaycommon.ValidateMultipartDirect(c, info); taskErr != nil {
		return taskErr
	}
	req, err := relaycommon.GetTaskRequest(c)
	isAliOmni := err == nil && (ratio_setting.IsAliOmniVideoModel(req.Model) || ratio_setting.IsAliOmniVideoModel(info.OriginModelName) || ratio_setting.IsAliOmniVideoModel(info.UpstreamModelName))
	if err == nil && (isAliOmni || (len(req.Content) > 0 && string(req.Content) != "null")) {
		aliReq, convErr := a.convertToAliRequest(info, req)
		if convErr != nil {
			return service.TaskErrorWrapperLocal(convErr, "invalid_video_parameters", http.StatusBadRequest)
		}
		if ratio_setting.IsHappyWanVideoModel(aliReq.Model) {
			if err := ValidateHappyWanReferenceVideos(c.Request.Context(), aliReq); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_reference_video", http.StatusBadRequest)
			}
			info.Action = Wan3TaskAction(aliReq)
			info.ReferenceMediaKinds = Wan3MediaKinds(aliReq)
		} else if ratio_setting.IsWan3VideoModel(aliReq.Model) {
			if err := ValidateWan3ReferenceVideos(c.Request.Context(), aliReq); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_reference_video", http.StatusBadRequest)
			}
			info.Action = Wan3TaskAction(aliReq)
			info.ReferenceMediaKinds = Wan3MediaKinds(aliReq)
		}
	}
	return nil
}

func (a *TaskAdaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	return fmt.Sprintf("%s/api/v1/services/aigc/video-generation/video-synthesis", strings.TrimRight(a.baseURL, "/")), nil
}

// BuildRequestHeader sets required headers for Ali API
func (a *TaskAdaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-DashScope-Async", "enable") // 阿里异步任务必须设置
	return nil
}

func (a *TaskAdaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil, errors.Wrap(err, "get_task_request_failed")
	}

	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return nil, errors.Wrap(err, "convert_to_ali_request_failed")
	}
	logger.LogJson(c, "ali video request body", aliReq)

	bodyBytes, err := common.Marshal(aliReq)
	if err != nil {
		return nil, errors.Wrap(err, "marshal_ali_request_failed")
	}
	return bytes.NewReader(bodyBytes), nil
}

var (
	size480p = []string{
		"832*480",
		"480*832",
		"624*624",
	}
	size720p = []string{
		"1280*720",
		"720*1280",
		"960*960",
		"1088*832",
		"832*1088",
	}
	size1080p = []string{
		"1920*1080",
		"1080*1920",
		"1440*1440",
		"1632*1248",
		"1248*1632",
	}
)

func sizeToResolution(size string) (string, error) {
	if lo.Contains(size480p, size) {
		return "480P", nil
	} else if lo.Contains(size720p, size) {
		return "720P", nil
	} else if lo.Contains(size1080p, size) {
		return "1080P", nil
	}
	return "", fmt.Errorf("invalid size: %s", size)
}

func normalizeAliResolutionParam(raw string) string {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return ""
	}
	if trimmed == "4K" || trimmed == "2160P" || trimmed == "2160" {
		return "4K"
	}
	if !strings.HasSuffix(trimmed, "P") {
		return trimmed + "P"
	}
	return trimmed
}

func ProcessAliOtherRatios(aliReq *AliVideoRequest) (map[string]float64, error) {
	otherRatios := make(map[string]float64)
	aliRatios := map[string]map[string]float64{

		"wan2.6-i2v": {
			"720P":  1,
			"1080P": 1 / 0.6,
		},
		"wan2.5-t2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-t2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.5-i2v-preview": {
			"480P":  1,
			"720P":  2,
			"1080P": 1 / 0.3,
		},
		"wan2.2-i2v-plus": {
			"480P":  1,
			"1080P": 0.7 / 0.14,
		},
		"wan2.2-kf2v-flash": {
			"480P":  1,
			"720P":  2,
			"1080P": 4.8,
		},
		"wan2.2-i2v-flash": {
			"480P": 1,
			"720P": 2,
		},
		"wan2.2-s2v": {
			"480P": 1,
			"720P": 0.9 / 0.5,
		},
	}
	var resolution string

	// size match
	if aliReq.Parameters.Size != "" {
		toResolution, err := sizeToResolution(aliReq.Parameters.Size)
		if err != nil {
			return nil, err
		}
		resolution = toResolution
	} else {
		resolution = normalizeAliResolutionParam(aliReq.Parameters.Resolution)
	}
	if ratio_setting.IsAliOmniVideoModel(aliReq.Model) {
		outRatio, _, hdrRatio, ok := ratio_setting.AliOmniPricingRatios(aliReq.Model, resolution, aliReq.Parameters.DynamicRange)
		if !ok {
			return nil, fmt.Errorf("unpriced %s resolution", aliReq.Model)
		}
		key := "resolution-" + resolution
		if hdrRatio > 0 {
			key += "-HDR"
		}
		otherRatios[key] = outRatio
		return otherRatios, nil
	}
	if otherRatio, ok := aliRatios[aliReq.Model]; ok {
		if ratio, ok := otherRatio[resolution]; ok {
			otherRatios[fmt.Sprintf("resolution-%s", resolution)] = ratio
		}
	}
	return otherRatios, nil
}

func (a *TaskAdaptor) convertToAliRequest(info *relaycommon.RelayInfo, req relaycommon.TaskSubmitReq) (*AliVideoRequest, error) {
	upstreamModel := req.Model
	if info.IsModelMapped {
		upstreamModel = info.UpstreamModelName
	}
	if !ratio_setting.IsAliOmniVideoModel(upstreamModel) && len(req.Content) > 0 && string(req.Content) != "null" {
		var content []any
		if err := common.Unmarshal(req.Content, &content); err != nil {
			return nil, fmt.Errorf("invalid Ali video content")
		}
		items, _, err := relaycommon.ParseVideoContent(map[string]any{"content": content})
		if err != nil {
			return nil, err
		}
		if len(items) > 0 {
			return nil, fmt.Errorf("selected Ali video route does not support canonical content references")
		}
	}
	aliReq := &AliVideoRequest{
		Model: upstreamModel,
		Input: AliVideoInput{
			Prompt: req.Prompt,
			ImgURL: req.InputReference,
		},
		Parameters: &AliVideoParameters{
			PromptExtend: lo.ToPtr(true), // 默认开启智能改写
			Watermark:    lo.ToPtr(false),
		},
	}

	// 处理分辨率映射
	if req.Size != "" {
		req.Size = strings.ReplaceAll(strings.ToLower(req.Size), "x", "*")
		// text to video size must be contained *
		if strings.Contains(req.Model, "t2v") && !strings.Contains(req.Size, "*") {
			return nil, fmt.Errorf("invalid size: %s, example: %s", req.Size, "1920*1080")
		}
		if strings.Contains(req.Size, "*") {
			aliReq.Parameters.Size = req.Size
		} else {
			aliReq.Parameters.Resolution = normalizeAliResolutionParam(req.Size)
		}
	} else {
		// 根据模型设置默认分辨率
		if strings.Contains(req.Model, "t2v") { // image to video
			if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Size = "1920*1080"
			} else if strings.HasPrefix(req.Model, "wan2.2") {
				aliReq.Parameters.Size = "1920*1080"
			} else {
				aliReq.Parameters.Size = "1280*720"
			}
		} else {
			if strings.HasPrefix(req.Model, "wan2.6") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.5") {
				aliReq.Parameters.Resolution = "1080P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-flash") {
				aliReq.Parameters.Resolution = "720P"
			} else if strings.HasPrefix(req.Model, "wan2.2-i2v-plus") {
				aliReq.Parameters.Resolution = "1080P"
			} else {
				aliReq.Parameters.Resolution = "720P"
			}
		}
	}

	// 处理时长
	isHappyWanModel := ratio_setting.IsHappyWanVideoModel(req.Model) || ratio_setting.IsHappyWanVideoModel(info.OriginModelName) || ratio_setting.IsHappyWanVideoModel(upstreamModel)
	if req.Duration > 0 || (isHappyWanModel && req.Duration == -1) {
		aliReq.Parameters.Duration = req.Duration
	} else if req.Seconds != "" {
		seconds, err := strconv.Atoi(req.Seconds)
		if err != nil {
			return nil, errors.Wrap(err, "convert seconds to int failed")
		} else {
			aliReq.Parameters.Duration = seconds
		}
	} else {
		aliReq.Parameters.Duration = 5 // 默认5秒
	}

	// 从 metadata 中提取额外参数
	if req.Metadata != nil {
		if metadataBytes, err := common.Marshal(req.Metadata); err == nil {
			err = common.Unmarshal(metadataBytes, aliReq)
			if err != nil {
				return nil, errors.Wrap(err, "unmarshal metadata failed")
			}
		} else {
			return nil, errors.Wrap(err, "marshal metadata failed")
		}
	}

	if aliReq.Parameters == nil {
		return nil, errors.New("video parameters are required")
	}
	if req.GenerateAudio != nil {
		aliReq.Parameters.Audio = lo.ToPtr(bool(*req.GenerateAudio))
	}
	// Shared client controls are flat metadata; native Ali metadata may still
	// provide its existing nested input/parameters object.
	if req.GenerateAudio == nil && req.Metadata != nil {
		if value, exists := req.Metadata["generate_audio"]; exists {
			encoded, _ := common.Marshal(value)
			var audio bool
			if common.Unmarshal(encoded, &audio) != nil {
				return nil, fmt.Errorf("generate_audio must be boolean")
			}
			aliReq.Parameters.Audio = &audio
		}
	}
	if req.Watermark != nil {
		aliReq.Parameters.Watermark = req.Watermark
	} else if req.Metadata != nil {
		if value, exists := req.Metadata["watermark"]; exists {
			encoded, _ := common.Marshal(value)
			var watermark bool
			if common.Unmarshal(encoded, &watermark) != nil {
				return nil, fmt.Errorf("watermark must be boolean")
			}
			aliReq.Parameters.Watermark = &watermark
		}
	}
	if req.Ratio == nil && req.AspectRatio == nil && req.Metadata != nil {
		for _, key := range []string{"ratio", "aspect_ratio"} {
			if value, exists := req.Metadata[key]; exists {
				ratio, ok := value.(string)
				if !ok {
					return nil, fmt.Errorf("ratio must be a string")
				}
				req.Ratio = &ratio
				break
			}
		}
	}

	if req.Resolution != nil && req.Size == "" {
		resolution := strings.ToUpper(*req.Resolution)
		if strings.Contains(req.Model, "t2v") {
			ratio := "16:9"
			if req.AspectRatio != nil {
				ratio = *req.AspectRatio
			}
			if req.Ratio != nil {
				ratio = *req.Ratio
			}
			sizes := map[string]map[string]string{
				"480P":  {"16:9": "832*480", "9:16": "480*832", "1:1": "624*624"},
				"720P":  {"16:9": "1280*720", "9:16": "720*1280", "1:1": "960*960"},
				"1080P": {"16:9": "1920*1080", "9:16": "1080*1920", "1:1": "1440*1440"},
			}
			size := sizes[resolution][ratio]
			if size == "" {
				return nil, fmt.Errorf("unsupported Wan resolution/aspect ratio; provide size explicitly")
			}
			aliReq.Parameters.Size = size
			aliReq.Parameters.Resolution = ""
		} else {
			aliReq.Parameters.Resolution = resolution
		}
	}

	if aliReq.Model != upstreamModel {
		return nil, errors.New("can't change model with metadata")
	}

	canonicalOrigin := strings.TrimSpace(info.OriginModelName)
	if canonicalOrigin == "" {
		canonicalOrigin = strings.TrimSpace(req.Model)
	}
	if ratio_setting.IsAliOmniVideoModel(canonicalOrigin) || ratio_setting.IsAliOmniVideoModel(upstreamModel) {
		expectedUpstream := canonicalOrigin
		if !ratio_setting.IsAliOmniVideoModel(expectedUpstream) {
			expectedUpstream = upstreamModel
		}
		if upstreamModel != expectedUpstream {
			return nil, fmt.Errorf("%s must use its canonical upstream model", expectedUpstream)
		}
		if ratio_setting.IsHappyWanVideoModel(expectedUpstream) {
			if err := normalizeHappyWanRequest(aliReq, req); err != nil {
				return nil, err
			}
		} else {
			if err := normalizeWan3Request(aliReq, req); err != nil {
				return nil, err
			}
		}
	}
	return aliReq, nil
}

// EstimateBilling 根据用户请求参数计算 OtherRatios（时长、分辨率等）。
// 在 ValidateRequestAndSetAction 之后、价格计算之前调用。
func (a *TaskAdaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	taskReq, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return nil
	}

	aliReq, err := a.convertToAliRequest(info, taskReq)
	if err != nil {
		return nil
	}

	otherRatios := map[string]float64{
		"seconds": float64(aliReq.Parameters.Duration),
	}
	ratios, err := ProcessAliOtherRatios(aliReq)
	if err != nil {
		return otherRatios
	}
	for k, v := range ratios {
		otherRatios[k] = v
	}
	if ratio_setting.IsHappyWanVideoModel(aliReq.Model) {
		hasReferenceVideo := false
		for _, m := range aliReq.Input.Media {
			if m.Type == "reference_video" {
				hasReferenceVideo = true
				break
			}
		}
		measuredRefSeconds := MeasuredReferenceVideoSeconds(c, aliReq.Input.Media)
		isEdit := aliReq.Parameters != nil && strings.EqualFold(strings.TrimSpace(aliReq.Parameters.ReferenceTaskType), "edit")
		otherRatios["seconds"] = ratio_setting.HappyWanEstimatedReserveSecondsForPricing(
			aliReq.Parameters.Duration,
			hasReferenceVideo,
			isEdit,
			aliReq.Model,
			aliReq.Parameters.Resolution,
			aliReq.Parameters.DynamicRange,
			measuredRefSeconds,
		)
	} else if ratio_setting.IsWan3VideoModel(aliReq.Model) {
		hasReferenceVideo := false
		for _, m := range aliReq.Input.Media {
			if m.Type == "reference_video" {
				hasReferenceVideo = true
				break
			}
		}
		measuredRefSeconds := MeasuredReferenceVideoSeconds(c, aliReq.Input.Media)
		otherRatios["seconds"] = float64(ratio_setting.Wan3EstimatedReserveSecondsWithMeasured(aliReq.Parameters.Duration, hasReferenceVideo, measuredRefSeconds))
	}
	return otherRatios
}

// DoRequest delegates to common helper
func (a *TaskAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

// DoResponse handles upstream response
func (a *TaskAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (taskID string, taskData []byte, taskErr *dto.TaskError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		taskErr = service.TaskErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		return
	}
	_ = resp.Body.Close()

	// 解析阿里响应
	var aliResp AliVideoResponse
	if err := common.Unmarshal(responseBody, &aliResp); err != nil {
		taskErr = service.TaskErrorWrapper(errors.Wrapf(err, "body: %s", responseBody), "unmarshal_response_body_failed", http.StatusInternalServerError)
		return
	}

	// 检查错误
	if aliResp.Code != "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("%s: %s", aliResp.Code, aliResp.Message), "ali_api_error", resp.StatusCode)
		return
	}

	if aliResp.Output.TaskID == "" {
		taskErr = service.TaskErrorWrapper(fmt.Errorf("task_id is empty"), "invalid_response", http.StatusInternalServerError)
		return
	}

	// 转换为 OpenAI 格式响应
	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = info.PublicTaskID
	openAIResp.TaskID = info.PublicTaskID
	openAIResp.Model = c.GetString("model")
	if openAIResp.Model == "" && info != nil {
		openAIResp.Model = info.OriginModelName
	}
	openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	openAIResp.CreatedAt = common.GetTimestamp()

	// 返回 OpenAI 格式
	c.JSON(http.StatusOK, openAIResp)

	return aliResp.Output.TaskID, responseBody, nil
}

// FetchTask 查询任务状态
func (a *TaskAdaptor) FetchTask(baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), baseUrl, key, body, proxy)
}

func (a *TaskAdaptor) FetchTaskWithContext(ctx context.Context, baseUrl, key string, body map[string]any, proxy string) (*http.Response, error) {
	taskID, ok := body["task_id"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid task_id")
	}

	uri := fmt.Sprintf("%s/api/v1/tasks/%s", strings.TrimRight(baseUrl, "/"), taskID)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+key)

	client, err := service.GetHttpClientWithProxy(proxy)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}
	return client.Do(req)
}

func (a *TaskAdaptor) GetModelList() []string {
	return ModelList
}

func (a *TaskAdaptor) GetChannelName() string {
	return ChannelName
}

// ParseTaskResult 解析任务结果
func (a *TaskAdaptor) ParseTaskResult(respBody []byte) (*relaycommon.TaskInfo, error) {
	var aliResp AliVideoResponse
	if err := common.Unmarshal(respBody, &aliResp); err != nil {
		if relaycommon.IsWhatsTokenBaseURL(a.baseURL) {
			if code, reason, ok := relaycommon.ParseWhatsTokenPollRejection("", "", string(respBody)); ok {
				aliResp.Output.TaskStatus = "FAILED"
				aliResp.Code = code
				aliResp.Message = reason
			} else {
				return nil, errors.Wrap(err, "unmarshal task result failed")
			}
		} else {
			return nil, errors.Wrap(err, "unmarshal task result failed")
		}
	}

	if aliResp.Output.TaskStatus == "" && relaycommon.IsWhatsTokenBaseURL(a.baseURL) {
		errCode := taskcommon.DefaultString(aliResp.Code, aliResp.Output.Code)
		errMsg := taskcommon.DefaultString(aliResp.Message, aliResp.Output.Message)
		errType := ""
		if aliResp.Error != nil {
			errType = aliResp.Error.Type
			if errCode == "" {
				errCode = aliResp.Error.Code
			}
			if errMsg == "" {
				errMsg = aliResp.Error.Message
			}
		}
		if code, reason, ok := relaycommon.ParseWhatsTokenPollRejection(errCode, errType, errMsg); ok {
			aliResp.Output.TaskStatus = "FAILED"
			aliResp.Code = code
			aliResp.Message = reason
		} else if errCode != "" || errType != "" || errMsg != "" {
			return nil, relaycommon.NewWhatsTokenPollQueryError(errCode, errType, errMsg)
		}
	}

	taskResult := relaycommon.TaskInfo{
		Code:   0,
		TaskID: aliResp.Output.TaskID,
	}

	if aliResp.Usage != nil {
		taskResult.BillableSeconds, _ = aliResp.Usage.Duration.Float64()
		if sr := int(aliResp.Usage.SR); sr > 0 {
			taskResult.BillingResolution = ratio_setting.AliOmniSRToResolution(sr)
		}
		if dr := strings.ToLower(strings.TrimSpace(aliResp.Usage.DynamicRange)); dr != "" {
			taskResult.BillingDynamicRange = dr
		}
		if rawOut := strings.TrimSpace(aliResp.Usage.OutputVideoDuration.String()); rawOut != "" {
			if outSec, err := aliResp.Usage.OutputVideoDuration.Float64(); err == nil && !math.IsNaN(outSec) && !math.IsInf(outSec, 0) && outSec >= 0 {
				taskResult.BillableOutputSeconds = &outSec
			}
		}
		if rawIn := strings.TrimSpace(aliResp.Usage.InputVideoDuration.String()); rawIn != "" {
			if inSec, err := aliResp.Usage.InputVideoDuration.Float64(); err == nil && !math.IsNaN(inSec) && !math.IsInf(inSec, 0) && inSec >= 0 {
				taskResult.BillableInputSeconds = &inSec
			}
		}
		taskResult.ServedModel = strings.TrimSpace(aliResp.Usage.ServedModel)
	}
	// 状态映射
	switch aliResp.Output.TaskStatus {
	case "PENDING":
		taskResult.Status = model.TaskStatusQueued
		taskResult.Progress = "10%"
	case "RUNNING":
		taskResult.Status = model.TaskStatusInProgress
		taskResult.Progress = "50%"
	case "SUCCEEDED":
		if strings.TrimSpace(aliResp.Output.VideoURL) == "" {
			return nil, relaycommon.NewTerminalSuccessMissingOutputError("successful video task is missing video_url")
		}
		taskResult.Status = model.TaskStatusSuccess
		taskResult.Progress = "100%"
		// 阿里直接返回视频URL，不需要额外的代理端点
		taskResult.Url = aliResp.Output.VideoURL
		taskResult.LastFrameURL = strings.TrimSpace(aliResp.Output.LastFrameURL)
	case "FAILED", "CANCELED", "UNKNOWN":
		taskResult.Status = model.TaskStatusFailure
		taskResult.Progress = "100%"
		taskResult.ErrorCode = taskcommon.DefaultString(aliResp.Code, aliResp.Output.Code)
		if aliResp.Error != nil && taskResult.ErrorCode == "" {
			taskResult.ErrorCode = aliResp.Error.Code
		}
		if aliResp.Message != "" {
			taskResult.Reason = relaycommon.SanitizePollFailureReason(aliResp.Message)
		} else if aliResp.Output.Message != "" {
			taskResult.Reason = fmt.Sprintf("task failed, code: %s , message: %s", aliResp.Output.Code, relaycommon.SanitizePollFailureReason(aliResp.Output.Message))
		} else if aliResp.Error != nil && aliResp.Error.Message != "" {
			taskResult.Reason = relaycommon.SanitizePollFailureReason(aliResp.Error.Message)
		} else {
			taskResult.Reason = "task failed"
		}
	default:
		return nil, errors.New("upstream video status is unknown; retain pending task")
	}

	return &taskResult, nil
}

func (a *TaskAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	var aliResp AliVideoResponse
	if len(bytes.TrimSpace(task.Data)) == 0 && task.Status == model.TaskStatusSuccess {
		return nil, errors.New("successful ali task is missing result data")
	}
	if len(bytes.TrimSpace(task.Data)) > 0 {
		if err := common.Unmarshal(task.Data, &aliResp); err != nil && task.Status != model.TaskStatusFailure {
			return nil, errors.Wrap(err, "unmarshal ali response failed")
		}
	}

	openAIResp := dto.NewOpenAIVideo()
	openAIResp.ID = task.TaskID
	openAIResp.TaskID = task.TaskID
	if task.Status != "" {
		openAIResp.Status = task.Status.ToVideoStatus()
	} else {
		openAIResp.Status = convertAliStatus(aliResp.Output.TaskStatus)
	}
	openAIResp.Model = task.Properties.OriginModelName
	openAIResp.SetProgressStr(task.Progress)
	openAIResp.CreatedAt = task.CreatedAt
	openAIResp.CompletedAt = task.UpdatedAt

	// 设置视频URL（核心字段）
	openAIResp.SetMetadata("url", aliResp.Output.VideoURL)
	if lastFrameURL := strings.TrimSpace(aliResp.Output.LastFrameURL); lastFrameURL != "" {
		openAIResp.SetMetadata("last_frame_url", lastFrameURL)
	}

	// 错误处理
	rawCode := taskcommon.DefaultString(aliResp.Code, aliResp.Output.Code)
	rawMsg := taskcommon.DefaultString(aliResp.Message, aliResp.Output.Message)
	if aliResp.Error != nil {
		rawCode = taskcommon.DefaultString(rawCode, aliResp.Error.Code)
		rawMsg = taskcommon.DefaultString(rawMsg, aliResp.Error.Message)
	}
	if rawCode != "" || rawMsg != "" || task.Status == model.TaskStatusFailure {
		msg, code := relaycommon.NormalizeTaskPublicErrorWithMediaKinds(
			taskcommon.DefaultString(rawMsg, task.FailReason),
			taskcommon.DefaultString(rawCode, "failed"),
			task.PrivateData.ReferenceMediaKinds,
		)
		openAIResp.Error = &dto.OpenAIVideoError{
			Code:    code,
			Message: msg,
		}
	}

	return common.Marshal(openAIResp)
}

func convertAliStatus(aliStatus string) string {
	switch aliStatus {
	case "PENDING":
		return dto.VideoStatusQueued
	case "RUNNING":
		return dto.VideoStatusInProgress
	case "SUCCEEDED":
		return dto.VideoStatusCompleted
	case "FAILED", "CANCELED", "UNKNOWN":
		return dto.VideoStatusFailed
	default:
		return dto.VideoStatusUnknown
	}
}
