package gemini

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/kitbridge"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
	"github.com/tidwall/gjson"
)

type Adaptor struct {
}

func isGeminiNativeImageGenerationModel(modelName string) bool {
	return model_setting.IsGeminiModelSupportImagine(modelName)
}

func isGoogleNativeGeminiBaseURL(baseURL string) bool {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return true
	}
	if !strings.Contains(baseURL, "://") {
		baseURL = "https://" + baseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "generativelanguage.googleapis.com" || strings.HasSuffix(host, ".googleapis.com")
}

func shouldUseGeminiAsyncImageTaskAPI(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if info.RelayFormat != types.RelayFormatOpenAIImage {
		return false
	}
	if info.ChannelType != appconstant.ChannelTypeGemini {
		return false
	}
	if !isGeminiNativeImageGenerationModel(info.UpstreamModelName) {
		return false
	}
	return !isGoogleNativeGeminiBaseURL(info.ChannelBaseUrl)
}

var geminiImageAspectRatios = []struct {
	label string
	ratio float64
}{
	{"1:1", 1.0},
	{"3:2", 3.0 / 2.0},
	{"2:3", 2.0 / 3.0},
	{"4:3", 4.0 / 3.0},
	{"3:4", 3.0 / 4.0},
	{"4:5", 4.0 / 5.0},
	{"5:4", 5.0 / 4.0},
	{"16:9", 16.0 / 9.0},
	{"9:16", 9.0 / 16.0},
	{"21:9", 21.0 / 9.0},
	{"4:1", 4.0},
	{"1:4", 1.0 / 4.0},
	{"8:1", 8.0},
	{"1:8", 1.0 / 8.0},
}

func imageRequestExtraAspectRatio(extra map[string]json.RawMessage) string {
	if extra == nil {
		return ""
	}
	raw, ok := extra["aspect_ratio"]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var val string
	if err := common.Unmarshal(raw, &val); err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func imageRequestAspectRatio(request dto.ImageRequest) string {
	if ratio := imageRequestExtraAspectRatio(request.Extra); ratio != "" {
		return ratio
	}
	return imageRequestSizeToGeminiAspectRatio(request.Size)
}

func imageRequestSizeToGeminiAspectRatio(size string) string {
	aspectRatio := "1:1"
	size = strings.TrimSpace(size)
	if size == "" {
		return aspectRatio
	}
	if strings.Contains(size, ":") {
		return size
	}
	if w, h, ok := relaycommon.ParsePixelDimensions(size); ok {
		actual := float64(w) / float64(h)
		best := ""
		bestDiff := math.MaxFloat64
		for _, candidate := range geminiImageAspectRatios {
			diff := math.Abs(actual-candidate.ratio) / candidate.ratio
			if diff < bestDiff {
				bestDiff = diff
				best = candidate.label
			}
		}
		if best != "" && bestDiff <= 0.05 {
			return best
		}
	}
	return aspectRatio
}

func imageRequestQualityToGeminiImageSize(quality string) string {
	switch quality {
	case "hd", "high", "2K":
		return "2K"
	case "standard", "medium", "low", "auto", "1K", "":
		return "1K"
	default:
		return "1K"
	}
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	if len(request.Contents) > 0 {
		for i, content := range request.Contents {
			if i == 0 {
				if request.Contents[0].Role == "" {
					request.Contents[0].Role = "user"
				}
			}
			for _, part := range content.Parts {
				if part.FileData != nil {
					if part.FileData.MimeType == "" && strings.Contains(part.FileData.FileUri, "www.youtube.com") {
						part.FileData.MimeType = "video/webm"
					}
				}
			}
		}
	}
	return request, nil
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, req *dto.ClaudeRequest) (any, error) {
	return kitbridge.ConvertRequest(c, info, types.RelayFormatGemini, req)
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	if isGeminiNativeImageGenerationModel(info.UpstreamModelName) {
		if shouldUseGeminiAsyncImageTaskAPI(info) {
			request.Model = info.UpstreamModelName
			if strings.TrimSpace(request.Size) == "" {
				if ratio := imageRequestExtraAspectRatio(request.Extra); ratio != "" {
					request.Size = ratio
				}
			}
			return request, nil
		}

		var candidateCount *int
		if request.N != nil {
			n := int(*request.N)
			candidateCount = &n
		}

		oaiReq := &dto.GeneralOpenAIRequest{
			Model: request.Model,
			Messages: []dto.Message{
				{
					Role:    "user",
					Content: request.Prompt,
				},
			},
			N:    candidateCount,
			Size: request.Size,
		}

		geminiImageConfig := map[string]interface{}{
			"aspect_ratio": imageRequestAspectRatio(request),
		}
		if request.Quality != "" {
			geminiImageConfig["image_size"] = imageRequestQualityToGeminiImageSize(request.Quality)
		}

		if request.Extra != nil && len(request.Extra["image_config"]) > 0 {
			var extraImageConfig map[string]interface{}
			if err := common.Unmarshal(request.Extra["image_config"], &extraImageConfig); err == nil {
				for key, value := range extraImageConfig {
					geminiImageConfig[key] = value
				}
			}
		}

		extraBody, err := common.Marshal(map[string]interface{}{
			"google": map[string]interface{}{
				"image_config": geminiImageConfig,
			},
		})
		if err != nil {
			return nil, fmt.Errorf("failed to marshal gemini image config: %w", err)
		}
		oaiReq.ExtraBody = extraBody

		return a.ConvertOpenAIRequest(c, info, oaiReq)
	}

	if !strings.HasPrefix(info.UpstreamModelName, "imagen") {
		return nil, errors.New("not supported model for image generation, only imagen models are supported")
	}

	// build gemini imagen request
	geminiRequest := dto.GeminiImageRequest{
		Instances: []dto.GeminiImageInstance{
			{
				Prompt: request.Prompt,
			},
		},
		Parameters: dto.GeminiImageParameters{
			SampleCount:      int(lo.FromPtrOr(request.N, uint(1))),
			AspectRatio:      imageRequestAspectRatio(request),
			PersonGeneration: "allow_adult", // default allow adult
		},
	}

	// Set imageSize when quality parameter is specified
	// Map quality parameter to imageSize (only supported by Standard and Ultra models)
	// quality values: auto, high, medium, low (for gpt-image-1), hd, standard (for dall-e-3)
	// imageSize values: 1K (default), 2K
	// https://ai.google.dev/gemini-api/docs/imagen
	// https://platform.openai.com/docs/api-reference/images/create
	if request.Quality != "" {
		geminiRequest.Parameters.ImageSize = imageRequestQualityToGeminiImageSize(request.Quality)
	}

	return geminiRequest, nil
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {

}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if shouldUseGeminiAsyncImageTaskAPI(info) {
		return fmt.Sprintf("%s/v1/images/generations", strings.TrimRight(info.ChannelBaseUrl, "/")), nil
	}

	if model_setting.GetGeminiSettings().ThinkingAdapterEnabled &&
		!model_setting.ShouldPreserveThinkingSuffix(info.OriginModelName) {
		// 新增逻辑：处理 -thinking-<budget> 格式
		if strings.Contains(info.UpstreamModelName, "-thinking-") {
			parts := strings.Split(info.UpstreamModelName, "-thinking-")
			info.UpstreamModelName = parts[0]
		} else if strings.HasSuffix(info.UpstreamModelName, "-thinking") { // 旧的适配
			info.UpstreamModelName = strings.TrimSuffix(info.UpstreamModelName, "-thinking")
		} else if strings.HasSuffix(info.UpstreamModelName, "-nothinking") {
			info.UpstreamModelName = strings.TrimSuffix(info.UpstreamModelName, "-nothinking")
		} else if baseModel, level, ok := reasoning.TrimEffortSuffix(info.UpstreamModelName); ok && level != "" {
			info.UpstreamModelName = baseModel
		}
	}

	version := model_setting.GetGeminiVersionSetting(info.UpstreamModelName)

	if strings.HasPrefix(info.UpstreamModelName, "imagen") {
		return fmt.Sprintf("%s/%s/models/%s:predict", info.ChannelBaseUrl, version, info.UpstreamModelName), nil
	}

	if strings.HasPrefix(info.UpstreamModelName, "text-embedding") ||
		strings.HasPrefix(info.UpstreamModelName, "embedding") ||
		strings.HasPrefix(info.UpstreamModelName, "gemini-embedding") {
		action := "embedContent"
		if info.IsGeminiBatchEmbedding {
			action = "batchEmbedContents"
		}
		return fmt.Sprintf("%s/%s/models/%s:%s", info.ChannelBaseUrl, version, info.UpstreamModelName, action), nil
	}

	action := "generateContent"
	if info.IsStream {
		action = "streamGenerateContent?alt=sse"
		if info.RelayMode == constant.RelayModeGemini {
			info.DisablePing = true
		}
	}
	return fmt.Sprintf("%s/%s/models/%s:%s", info.ChannelBaseUrl, version, info.UpstreamModelName, action), nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	if shouldUseGeminiAsyncImageTaskAPI(info) {
		req.Set("Authorization", "Bearer "+info.ApiKey)
		return nil
	}
	req.Set("x-goog-api-key", info.ApiKey)
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}

	geminiRequest, err := kitbridge.ConvertRequest(c, info, types.RelayFormatGemini, request)
	if err != nil {
		return nil, err
	}

	return geminiRequest, nil
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	if request.Input == nil {
		return nil, errors.New("input is required")
	}

	inputs := request.ParseInput()
	if len(inputs) == 0 {
		return nil, errors.New("input is empty")
	}
	// We always build a batch-style payload with `requests`, so ensure we call the
	// batch endpoint upstream to avoid payload/endpoint mismatches.
	info.IsGeminiBatchEmbedding = true
	// process all inputs
	geminiRequests := make([]map[string]interface{}, 0, len(inputs))
	for _, input := range inputs {
		geminiRequest := map[string]interface{}{
			"model": fmt.Sprintf("models/%s", info.UpstreamModelName),
			"content": dto.GeminiChatContent{
				Parts: []dto.GeminiPart{
					{
						Text: input,
					},
				},
			},
		}

		// set specific parameters for different models
		// https://ai.google.dev/api/embeddings?hl=zh-cn#method:-models.embedcontent
		switch info.UpstreamModelName {
		case "text-embedding-004", "gemini-embedding-exp-03-07", "gemini-embedding-001":
			// Only newer models introduced after 2024 support OutputDimensionality
			dimensions := lo.FromPtrOr(request.Dimensions, 0)
			if dimensions > 0 {
				geminiRequest["outputDimensionality"] = dimensions
			}
		}
		geminiRequests = append(geminiRequests, geminiRequest)
	}

	return map[string]interface{}{
		"requests": geminiRequests,
	}, nil
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return kitbridge.ConvertRequest(c, info, types.RelayFormatGemini, &request)
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if info.RelayMode == constant.RelayModeGemini {
		if strings.Contains(info.RequestURLPath, ":embedContent") ||
			strings.Contains(info.RequestURLPath, ":batchEmbedContents") {
			return NativeGeminiEmbeddingHandler(c, resp, info)
		}
		if info.IsStream {
			return GeminiTextGenerationStreamHandler(c, info, resp)
		} else {
			return GeminiTextGenerationHandler(c, info, resp)
		}
	}

	if strings.HasPrefix(info.UpstreamModelName, "imagen") {
		return GeminiImageHandler(c, info, resp)
	}

	if info.RelayFormat == types.RelayFormatOpenAIImage && isGeminiNativeImageGenerationModel(info.UpstreamModelName) {
		return GeminiImagePreviewHandler(c, info, resp)
	}

	// check if the model is an embedding model
	if strings.HasPrefix(info.UpstreamModelName, "text-embedding") ||
		strings.HasPrefix(info.UpstreamModelName, "embedding") ||
		strings.HasPrefix(info.UpstreamModelName, "gemini-embedding") {
		return GeminiEmbeddingHandler(c, info, resp)
	}

	if !info.IsStream && resp != nil && resp.Body != nil {
		raw, readErr := io.ReadAll(resp.Body)
		service.CloseResponseBodyGracefully(resp)
		if readErr != nil {
			return nil, types.NewOpenAIError(readErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		resp.Body = io.NopCloser(bytes.NewReader(raw))
		upstreamError := gjson.GetBytes(raw, "error")
		if gjson.ValidBytes(raw) && gjson.ParseBytes(raw).IsObject() &&
			(!upstreamError.Exists() || upstreamError.Type == gjson.Null) &&
			len(gjson.GetBytes(raw, "candidates").Array()) == 0 {
			// Keep Gemini's established error response and observed-usage
			// settlement. Returning an API error here would trigger a refund.
			return GeminiChatHandler(c, info, resp)
		}
	}
	return channel.RelayKitResponse(c, resp, info, types.RelayFormatGemini, nil)

}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
