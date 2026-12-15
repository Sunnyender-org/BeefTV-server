package tencent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// TokenHub serves media capabilities from its own /v1/wand extension surface.
// Hy-Image-3.0 is a synchronous text-to-image / reference-image endpoint whose
// request and response shapes are not OpenAI-compatible:
//
//	POST /v1/wand/hunyuan-image/v3-generation
//	-> {id, created, data:[{url, revised_prompt}], request_id, tokenhub_usage:{total_tokens}}
//
// Temporary image URLs use the common owned-result delivery when configured.
const (
	wandImageV3Model = "hy-image-v3"
	wandImageV3Path  = "/v1/wand/hunyuan-image/v3-generation"

	// Documented limits for the `size` parameter.
	tokenHubImageMinSide = 512
	tokenHubImageMaxSide = 2048
	tokenHubImageMaxArea = int(dto.HunyuanImageV3MaxPixels)
)

func isTokenHubImageModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), wandImageV3Model)
}

// tokenHubEffectiveModel prefers the upstream (channel-mapped) model name and
// falls back to the client-facing one, so protocol selection works whether or
// not the channel defines a model mapping.
func tokenHubEffectiveModel(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	if strings.TrimSpace(info.UpstreamModelName) != "" {
		return strings.TrimSpace(info.UpstreamModelName)
	}
	return strings.TrimSpace(info.OriginModelName)
}

type tokenHubImageV3Request struct {
	Model    string   `json:"model"`
	Prompt   string   `json:"prompt"`
	Images   []string `json:"images,omitempty"`
	Size     string   `json:"size,omitempty"`
	Seed     *int64   `json:"seed,omitempty"`
	Footnote string   `json:"footnote,omitempty"`
	Revise   *bool    `json:"revise,omitempty"`
}

type tokenHubImageV3Item struct {
	URL           string `json:"url"`
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

type tokenHubImageV3Response struct {
	ID        string                `json:"id"`
	Created   int64                 `json:"created"`
	Data      []tokenHubImageV3Item `json:"data"`
	RequestID string                `json:"request_id"`
	Usage     struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"tokenhub_usage"`
	// HTTP 200 with a gateway error body happens on this route, so the envelope
	// is decoded and reported instead of being mistaken for an empty result.
	Error *tokenHubUpstreamError `json:"error"`
}

// buildTokenHubImageV3Request converts an OpenAI-shaped image request into the
// Hy-Image-3.0 body. Fields the upstream does not accept (n, quality,
// response_format) are rejected or dropped rather than forwarded, so a client
// never silently receives fewer images than it is billed for.
func buildTokenHubImageV3Request(info *relaycommon.RelayInfo, request dto.ImageRequest) (*tokenHubImageV3Request, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = tokenHubEffectiveModel(info)
	}
	if !isTokenHubImageModel(model) {
		return nil, fmt.Errorf("model %q is not a TokenHub Hy-Image-3.0 model", model)
	}
	prompt := strings.TrimSpace(request.Prompt)
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	if request.N != nil && *request.N > 1 {
		return nil, fmt.Errorf("TokenHub %s generates one image per request; n must be 1", wandImageV3Model)
	}
	size, err := normalizeTokenHubImageSize(request.Size)
	if err != nil {
		return nil, err
	}
	images, err := tokenHubReferenceImages(request)
	if err != nil {
		return nil, err
	}
	out := &tokenHubImageV3Request{
		Model:  model,
		Prompt: prompt,
		Images: images,
		Size:   size,
	}
	if len(request.Extra) > 0 {
		if raw, ok := request.Extra["seed"]; ok {
			var seed int64
			if err := common.Unmarshal(raw, &seed); err != nil {
				return nil, fmt.Errorf("seed must be an integer: %w", err)
			}
			if seed < 0 {
				return nil, errors.New("seed must be a non-negative integer")
			}
			// The provider explicitly defines zero as a random seed. Preserve it
			// rather than silently changing an explicit value into omission.
			out.Seed = &seed
		}
		if raw, ok := request.Extra["revise"]; ok {
			var revise bool
			if err := common.Unmarshal(raw, &revise); err != nil {
				return nil, fmt.Errorf("revise must be a boolean: %w", err)
			}
			out.Revise = &revise
		}
		if raw, ok := request.Extra["footnote"]; ok {
			var footnote string
			if err := common.Unmarshal(raw, &footnote); err != nil {
				return nil, fmt.Errorf("footnote must be a string: %w", err)
			}
			if len([]rune(footnote)) > 16 {
				return nil, errors.New("footnote must be at most 16 characters")
			}
			out.Footnote = footnote
		}
	}
	return out, nil
}

// normalizeTokenHubImageSize validates the documented `${width}x${height}`
// contract. Empty or "auto" lets the upstream adapt aspect ratio and size.
func normalizeTokenHubImageSize(size string) (string, error) {
	size = strings.ToLower(strings.TrimSpace(size))
	if size == "" || size == "auto" {
		return "", nil
	}
	parts := strings.Split(size, "x")
	if len(parts) != 2 {
		return "", fmt.Errorf("size must use the form ${width}x${height}, got %q", size)
	}
	width, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	height, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil {
		return "", fmt.Errorf("size must use the form ${width}x${height}, got %q", size)
	}
	if width < tokenHubImageMinSide || width > tokenHubImageMaxSide ||
		height < tokenHubImageMinSide || height > tokenHubImageMaxSide {
		return "", fmt.Errorf("size sides must be within [%d, %d]", tokenHubImageMinSide, tokenHubImageMaxSide)
	}
	if width*height > tokenHubImageMaxArea {
		return "", fmt.Errorf("size area must not exceed %d pixels", tokenHubImageMaxArea)
	}
	return fmt.Sprintf("%dx%d", width, height), nil
}

// tokenHubReferenceImages reads the first client-supplied reference image
// field that carries data. The upstream accepts 0-3 URLs or Base64 payloads.
func tokenHubReferenceImages(request dto.ImageRequest) ([]string, error) {
	for _, raw := range []json.RawMessage{
		request.Images, request.Image, request.ReferenceImages,
	} {
		if len(raw) == 0 {
			continue
		}
		images, err := decodeTokenHubImageList(raw)
		if err != nil {
			return nil, err
		}
		if len(images) > 3 {
			return nil, errors.New("at most 3 reference images are supported")
		}
		if len(images) > 0 {
			return images, nil
		}
	}
	return nil, nil
}

// decodeTokenHubImageList accepts either a bare string or an array of strings.
func decodeTokenHubImageList(raw json.RawMessage) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := common.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("reference images must be strings: %w", err)
		}
		out := make([]string, 0, len(list))
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
		return out, nil
	}
	var single string
	if err := common.Unmarshal(raw, &single); err != nil {
		return nil, fmt.Errorf("reference images must be strings: %w", err)
	}
	if strings.TrimSpace(single) == "" {
		return nil, nil
	}
	return []string{single}, nil
}

// handleTokenHubImageV3Response rewrites the TokenHub image envelope into the
// OpenAI image shape the relay already validates and delivers, and reports the
// image count actually returned so quota follows delivery.
func handleTokenHubImageV3Response(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	service.LimitDirectImageResponse(c, resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	var upstream tokenHubImageV3Response
	if err := common.Unmarshal(body, &upstream); err != nil {
		return nil, types.NewOpenAIError(
			fmt.Errorf("failed to decode TokenHub image response: %w", err),
			types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if upstream.Error.isSet() {
		if upstream.Error.isBusinessPolicyViolation() {
			return nil, types.WithOpenAIError(types.OpenAIError{
				Code:    "InputTextSensitiveContentDetected",
				Type:    "invalid_request_error",
				Message: upstream.Error.text(),
			}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		return nil, types.NewOpenAIError(errors.New(upstream.Error.text()),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	items := make([]tokenHubImageV3Item, 0, len(upstream.Data))
	for _, item := range upstream.Data {
		if strings.TrimSpace(item.URL) == "" {
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		// No image bytes: fail before billing so the user is not charged and
		// channel selection may retry elsewhere.
		return nil, types.NewOpenAIError(
			errors.New("TokenHub image response contains no image data"),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	payload := struct {
		Created int64                 `json:"created"`
		Data    []tokenHubImageV3Item `json:"data"`
		Usage   *dto.Usage            `json:"usage,omitempty"`
	}{
		Created: upstream.Created,
		Data:    items,
	}
	if upstream.Usage.TotalTokens > 0 {
		payload.Usage = &dto.Usage{
			PromptTokens: upstream.Usage.TotalTokens,
			TotalTokens:  upstream.Usage.TotalTokens,
		}
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	directDelivery := service.ShouldUseDirectImageDelivery(c, info) && service.IsDirectImageDeliveryBody(encoded)
	if directDelivery {
		if service.DirectImageMedia(c) {
			if err = service.ValidateDirectImageResponse(encoded); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
		}
		info.DirectImageDelivery = true
		if !service.DirectImageMedia(c) {
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceDirect)
		}
	} else {
		if pref, prefErr := service.ImageDeliveryPreference(c); prefErr == nil && pref != "" && !service.DirectImageMedia(c) {
			c.Header(service.DirectImageDeliveryHeader, service.ImageDeliveryPreferenceManaged)
		}
		if service.DirectImageMedia(c) {
			encoded, err = service.NormalizeDirectImageResponse(c.Request.Context(), info.RequestId, encoded)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
		} else if service.COSImageTransferEnabled() {
			// Hy previously bypassed public image stabilization. Its envelope and usage
			// accounting stay unchanged; only URL delivery joins the shared COS path.
			if normalized, normalizeErr := service.NormalizeDirectImageResponse(c.Request.Context(), info.RequestId, encoded); normalizeErr == nil {
				encoded = normalized
			}
		}
	}
	service.CaptureDirectImageAudit(c, encoded)
	c.Data(http.StatusOK, "application/json", encoded)

	info.PriceData.AddOtherRatio("n", float64(len(items)))
	usage := &dto.Usage{TotalTokens: upstream.Usage.TotalTokens, PromptTokens: upstream.Usage.TotalTokens}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = len(items)
	}
	if usage.PromptTokens == 0 {
		usage.PromptTokens = len(items)
	}
	return usage, nil
}
