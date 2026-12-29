package fal

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

type videoDepthRequest struct {
	Model           string   `json:"model,omitempty"`
	VideoURL        string   `json:"video_url"`
	DurationSeconds *float64 `json:"duration_seconds,omitempty"`
}

// videoDepthProbeFunc inspects the input video before charging or submitting.
// Tests replace it with an in-memory stub.
var videoDepthProbeFunc = func(ctx context.Context, source string) (service.ReferenceVideoMetadata, error) {
	return service.LoadManagedToolVideo(ctx, source)
}

func extractVideoDepthURL(raw map[string]any) (string, error) {
	candidates := make([]string, 0, 2)
	for _, key := range []string{"video_url", "input_video_url"} {
		if v, exists := raw[key]; exists && v != nil {
			s, ok := v.(string)
			if !ok {
				return "", fmt.Errorf("%s must be a string", key)
			}
			s = strings.TrimSpace(s)
			if s != "" {
				candidates = append(candidates, s)
			}
		}
	}
	if rawContent, exists := raw["content"]; exists && rawContent != nil {
		items, ok := rawContent.([]any)
		if !ok {
			return "", fmt.Errorf("content must be an array")
		}
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				return "", fmt.Errorf("invalid content item")
			}
			itemType, _ := m["type"].(string)
			if itemType != "video_url" {
				return "", fmt.Errorf("depth_capture only accepts video references")
			}
			media, _ := m["video_url"].(map[string]any)
			u, _ := media["url"].(string)
			u = strings.TrimSpace(u)
			if u == "" {
				return "", fmt.Errorf("video_url is required")
			}
			candidates = append(candidates, u)
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("video_url is required for depth_capture")
	}
	first := candidates[0]
	for _, other := range candidates[1:] {
		if other != first {
			return "", fmt.Errorf("depth_capture accepts exactly one source video")
		}
	}
	if !service.IsDirectImageHTTPS(first) {
		return "", fmt.Errorf("video_url must be a public HTTPS URL")
	}
	return first, nil
}

func buildVideoDepthPlan(c *gin.Context, info *relaycommon.RelayInfo, modelName string) (*submitPlan, error) {
	spec, ok := ratio_setting.VideoDepthForModel(modelName)
	if !ok || !spec.SelfHosted {
		return nil, fmt.Errorf("unsupported video depth model")
	}
	if info.ChannelType != constant.ChannelTypeFal {
		return nil, fmt.Errorf("video depth capture requires a self-hosted fal channel")
	}
	if info.UpstreamModelName != "" && info.OriginModelName != "" && info.UpstreamModelName != info.OriginModelName {
		return nil, fmt.Errorf("video depth model mapping must preserve model identity")
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return nil, err
	}
	allowed := map[string]bool{
		"model":             true,
		"operation":         true,
		"video_url":         true,
		"input_video_url":   true,
		"content":           true,
		"prompt":            true,
		"clientOperationId": true,
		"metadata":          true,
		"priority":          true,
	}
	for key := range raw {
		if !allowed[key] {
			return nil, fmt.Errorf("unsupported video depth parameter: %s", key)
		}
	}
	if rawPrio, ok := raw["priority"].(string); ok {
		if trimmed := strings.ToLower(strings.TrimSpace(rawPrio)); trimmed == "low" || trimmed == "batch" {
			common.SetContextKey(c, constant.ContextKeySubmitPriority, "low")
		}
	}
	if rawPrompt, exists := raw["prompt"]; exists && rawPrompt != nil {
		promptText, ok := rawPrompt.(string)
		if !ok || strings.TrimSpace(promptText) != "" {
			return nil, fmt.Errorf("depth_capture does not accept a text prompt")
		}
	}
	if rawOp, exists := raw["operation"]; exists && rawOp != nil {
		op, ok := rawOp.(string)
		if !ok || strings.TrimSpace(op) != "depth_capture" {
			return nil, fmt.Errorf("unsupported operation for %s", spec.ID)
		}
	}
	videoURL, err := extractVideoDepthURL(raw)
	if err != nil {
		return nil, err
	}
	meta, err := videoDepthProbeFunc(c.Request.Context(), videoURL)
	if err != nil {
		return nil, err
	}
	if meta.Width <= 0 || meta.Height <= 0 || meta.DurationSeconds <= 0 {
		return nil, fmt.Errorf("could not read source video dimensions or duration")
	}
	cost, rate, err := ratio_setting.VideoDepthCostForMarket(spec.ID, info.WalletMarket, meta.DurationSeconds)
	if err != nil {
		return nil, err
	}
	dur := meta.DurationSeconds
	return &submitPlan{
		ModelName:    spec.ID,
		Endpoint:     spec.Endpoint,
		Resolution:   "source",
		Duration:     dur,
		Cost:         cost,
		PerSecondCNY: rate,
		VideoDepth: &videoDepthRequest{
			Model:           spec.ProviderModel,
			VideoURL:        videoURL,
			DurationSeconds: &dur,
		},
	}, nil
}
