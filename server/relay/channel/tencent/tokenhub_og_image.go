package tencent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const ogImageEndpointPrefix = "/v1/wand/og-image/"

func isTokenHubOGModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "custom-model-og-v2", "custom-model-og-v2.5-f", "custom-model-og-v2.5-s", "custom-model-og-v2.6-f", "custom-model-og-v2.6-s":
		return true
	}
	return false
}

func (a *TokenHubAdaptor) buildOGImageRequest(info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	model := strings.ToLower(strings.TrimSpace(tokenHubEffectiveModel(info)))
	if !isTokenHubOGModel(model) {
		return nil, errors.New("unsupported TokenHub OG image model")
	}
	family := map[string]string{"custom-model-og-v2": "image2", "custom-model-og-v2.5-f": "image2.5_flare", "custom-model-og-v2.5-s": "image2.5_sunburst", "custom-model-og-v2.6-f": "image2.6_flare", "custom-model-og-v2.6-s": "image2.6_sunburst"}[model]
	if err := validatePricedImageRequest(info, request, family); err != nil {
		return nil, err
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return nil, errors.New("prompt is required")
	}
	if request.N != nil && (*request.N < 1 || *request.N > 10) {
		return nil, errors.New("n must be between 1 and 10")
	}
	size, err := normalizeTokenHubOGSize(request.Size)
	if err != nil {
		return nil, err
	}
	quality := strings.ToLower(strings.TrimSpace(request.Quality))
	switch quality {
	case "", "auto", "low", "medium", "high":
	case "xhigh", "max":
		if strings.EqualFold(model, "custom-model-og-v2") {
			return nil, errors.New("xhigh and max quality require OG v2.5")
		}
	default:
		return nil, errors.New("unsupported OG image quality")
	}
	if request.ResponseFormat != "" && request.ResponseFormat != "url" && request.ResponseFormat != "b64_json" {
		return nil, errors.New("response_format must be url or b64_json")
	}
	images := make([]tokenHubOGImageRef, 0)
	for _, raw := range []json.RawMessage{request.Image, request.Images, request.ReferenceImages, request.RefAssets} {
		refs, err := tokenHubOGReferences(raw)
		if err != nil {
			return nil, err
		}
		images = append(images, refs...)
	}
	if len(images) > 16 {
		return nil, errors.New("at most 16 reference images are supported")
	}
	a.ogImageEdit = info.RelayMode == relayconstant.RelayModeImagesEdits || len(images) > 0
	if a.ogImageEdit && (len(images) == 0 || strings.TrimSpace(request.Prompt) == "") {
		return nil, errors.New("image edits require images and prompt")
	}
	mask := request.Mask
	if len(mask) == 0 {
		mask = request.MaskImageURL
	}
	masks, err := tokenHubOGReferences(mask)
	if err != nil {
		return nil, err
	}
	if len(masks) > 1 || (len(masks) > 0 && len(images) == 0) {
		return nil, errors.New("mask requires input images and must be one image")
	}
	body := map[string]any{"model": model, "prompt": request.Prompt}
	if request.N != nil {
		body["n"] = request.N
	}
	if size != "" {
		body["size"] = size
	}
	if quality != "" {
		body["quality"] = quality
	}
	if request.ResponseFormat != "" {
		body["response_format"] = request.ResponseFormat
	}
	if len(images) > 0 {
		body["images"] = images
	}
	if len(masks) == 1 {
		body["mask"] = masks[0]
	}
	if request.LogoAdd != nil {
		if *request.LogoAdd != 0 && *request.LogoAdd != 1 {
			return nil, errors.New("logo_add must be 0 or 1")
		}
		body["logo_add"] = request.LogoAdd
	}
	is26 := strings.HasPrefix(family, "image2.6_")
	opts, err := parseTencentImage26Options(request, is26, false)
	if err != nil {
		return nil, err
	}
	if len(request.Background) > 0 {
		var value string
		if common.Unmarshal(request.Background, &value) != nil {
			return nil, errors.New("background must be a string")
		}
		if value != "auto" && value != "opaque" && value != "transparent" {
			return nil, errors.New("unsupported background")
		}
		if value == "transparent" && (opts.OutputFormat == "jpeg" || opts.OutputFormat == "gif" || opts.OutputFormat == "svg") {
			return nil, errors.New("transparent background requires output_format png")
		}
		body["background"] = value
	}
	if opts.OutputFormat != "" {
		body["output_format"] = opts.OutputFormat
		if opts.OutputFormat == "gif" {
			if size != "" && size != "1024x1024" {
				if tier, err := dto.TencentImageResolution(size); err != nil || tier != "1K" {
					return nil, errors.New("gif output_format requires 1K resolution")
				}
			}
			delete(body, "size")
		}
	}
	if opts.FrameCount != nil {
		body["frame_count"] = *opts.FrameCount
	}
	if opts.FrameDurationMs != nil {
		body["frame_duration_ms"] = *opts.FrameDurationMs
	}
	if len(opts.SVG) > 0 {
		body["svg"] = opts.SVG
	}
	if opts.Complexity != "" {
		body["complexity"] = opts.Complexity
	}
	if len(request.OutputCompression) > 0 {
		var compression int
		if common.Unmarshal(request.OutputCompression, &compression) != nil || compression < 0 || compression > 100 {
			return nil, errors.New("output_compression must be an integer between 0 and 100")
		}
		if body["output_format"] != "jpeg" {
			return nil, errors.New("output_compression requires output_format jpeg")
		}
		body["output_compression"] = compression
	}
	for key, raw := range map[string]json.RawMessage{"partial_images": request.PartialImages, "input_fidelity": request.InputFidelity, "moderation": request.Moderation, "style": request.Style, "extra_fields": request.ExtraFields} {
		if len(raw) > 0 && string(raw) != "null" {
			return nil, fmt.Errorf("TokenHub OG does not support %s", key)
		}
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	a.pricedImageContract, err = imageContractHash(encoded, false)
	if err != nil {
		return nil, err
	}
	return body, nil
}

func normalizeTokenHubOGSize(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return "", nil
	}
	parts := strings.Split(value, "x")
	if len(parts) != 2 {
		return "", errors.New("size must be widthxheight")
	}
	w, e1 := strconv.Atoi(parts[0])
	h, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || w <= 0 || h <= 0 || w > 3840 || h > 3840 || w%16 != 0 || h%16 != 0 || w > 3*h || h > 3*w || int64(w)*int64(h) < dto.TencentOGImageMinPixels || int64(w)*int64(h) > dto.TencentOGImageMaxPixels {
		return "", errors.New("size must use multiples of 16, sides <=3840, aspect ratio <=3:1 and 655360..8294400 pixels")
	}
	return fmt.Sprintf("%dx%d", w, h), nil
}

type tokenHubOGImageRef struct {
	ImageURL string `json:"image_url"`
}

// Accept the gateway's URL/data-URL fields as well as Tencent's ImageRef objects.
func tokenHubOGReferences(raw json.RawMessage) ([]tokenHubOGImageRef, error) {
	urls, err := dto.ImageReferenceURLs(raw)
	if err != nil {
		return nil, err
	}
	refs := make([]tokenHubOGImageRef, len(urls))
	for index, source := range urls {
		refs[index] = tokenHubOGImageRef{ImageURL: source}
	}
	return refs, nil
}

func handleTokenHubOGResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	response, err := normalizeTokenHubOGResponse(c, resp, info)
	if err != nil {
		return nil, err
	}
	return openai.OpenaiHandlerWithUsage(c, info, response)
}

func normalizeTokenHubOGResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*http.Response, *types.NewAPIError) {
	service.LimitDirectImageResponse(c, resp)
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
	}
	var envelope struct {
		Data  []dto.ImageData `json:"data"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"tokenhub_usage"`
		Error     *tokenHubUpstreamError `json:"error"`
		RequestID string                 `json:"request_id"`
	}
	if err = common.Unmarshal(body, &envelope); err != nil {
		return nil, types.NewOpenAIError(errors.New("invalid TokenHub OG image response"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	if err := service.SetSyncImageUpstreamIdentity(c, "", envelope.RequestID); err != nil {
		return nil, types.NewOpenAIError(errors.New("cannot preserve Tencent image request identity"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if envelope.Error.isSet() {
		if envelope.Error.isBusinessPolicyViolation() {
			return nil, types.WithOpenAIError(types.OpenAIError{
				Code:    "InputTextSensitiveContentDetected",
				Type:    "invalid_request_error",
				Message: envelope.Error.text() + " (request_id: " + envelope.RequestID + ")",
			}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		status := http.StatusBadGateway
		if envelope.Error.Type == "image_generation_user_error" {
			status = http.StatusBadRequest
		}
		return nil, types.WithOpenAIError(types.OpenAIError{Code: envelope.Error.Code, Type: envelope.Error.Type, Message: envelope.Error.text() + " (request_id: " + envelope.RequestID + ")"}, status)
	}
	count := 0
	for _, item := range envelope.Data {
		if strings.TrimSpace(item.Url) == "" && strings.TrimSpace(item.B64Json) == "" {
			return nil, types.NewOpenAIError(errors.New("TokenHub OG returned an empty image"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		count++
	}
	if count == 0 || envelope.Usage.TotalTokens <= 0 {
		return nil, types.NewOpenAIError(errors.New("TokenHub OG response is missing images or token usage"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	usage := &dto.Usage{PromptTokens: envelope.Usage.TotalTokens, TotalTokens: envelope.Usage.TotalTokens}
	var payload map[string]json.RawMessage
	if err = common.Unmarshal(body, &payload); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	payload["usage"], err = common.Marshal(usage)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	// TokenHub's total_tokens already covers all images in this request.
	multiplier := 1.0
	if info.PriceData.UsePrice {
		multiplier = float64(count)
	}
	info.PriceData.AddOtherRatio("n", multiplier)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(encoded))}, nil
}
