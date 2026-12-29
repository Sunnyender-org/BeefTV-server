package vod

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	PixVerseV7UpstreamModel = common.VODPixVerseV7UpstreamModel

	vodPixVerseMinDurationSeconds = 3
	vodPixVerseMaxDurationSeconds = 60
	vodPixVerseMaxImages          = 30
	vodPixVerseMaxVideos          = 5
	vodPixVerseMaxAudios          = 5
	vodPixVerseMaxRefTotalSeconds = 30
	vodPixVersePromptMaxChars     = 20000
)

var (
	vodPixVerseAllowedResolutions = []string{"480p", "720p", "1080p", "2k"}
	vodPixVerseAllowedRatios      = []string{"16:9", "4:3", "1:1", "3:4", "9:16", "2:3", "3:2", "21:9"}
	vodPixVerseLabelPattern       = regexp.MustCompile(`^[A-Za-z0-9_\p{Han}]{1,32}$`)
)

type vodPixVerseFile struct {
	Category string
	Usage    string
	URL      string
	Text     string
}

type vodPixVersePlan struct {
	Upstream          string
	Prompt            string
	Duration          int
	Resolution        string
	WireResolution    string
	AspectRatio       string
	GenerateAudio     bool
	Files             []vodPixVerseFile
	MediaKinds        []string
	ReferenceVideoURL []string
	IsReference       bool
	IsImageToVideo    bool
	OutputRate        float64
	InputRate         float64
	InputVideoSeconds float64
	Cost              float64
}

func isVODPixVerseUpstream(upstream string) bool {
	return common.IsVODPixVerseUpstreamModel(upstream)
}

func isVODPixVerseTaskModel(modelName, modelVersion string) bool {
	return strings.EqualFold(strings.TrimSpace(modelName), "PixVerse") &&
		strings.EqualFold(strings.TrimSpace(modelVersion), "v7")
}

func isVODPixVerseRequest(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return isVODPixVerseUpstream(resolveVODUpstream(c, info))
}

func resolveVODPixVerseTarget(c *gin.Context, info *relaycommon.RelayInfo) (modelName, modelVersion, canonicalUpstream string, err error) {
	upstream := resolveVODUpstream(c, info)
	modelName, modelVersion, ok := common.ParseVODPixVerseUpstream(upstream)
	if !ok {
		return "", "", "", errors.New("VOD PixVerse requires an explicit vod/PixVerse/v7 model mapping")
	}
	if info != nil && strings.TrimSpace(info.OriginModelName) != "" && constant.IsPixVerseV7Model(info.OriginModelName) && modelVersion != "v7" {
		return "", "", "", fmt.Errorf("VOD PixVerse model mapping %q does not match public model %q", upstream, info.OriginModelName)
	}
	return modelName, modelVersion, PixVerseV7UpstreamModel, nil
}

func resolveVODPixVerseVideoSpec(info *relaycommon.RelayInfo) (ratio_setting.VideoModelSpec, bool) {
	if info == nil {
		return ratio_setting.VideoModelSpec{}, false
	}
	if info.WalletMarket == "enterprise" && ratio_setting.EnterpriseCNYPricebookEnabled() {
		if spec, ok := ratio_setting.ResolveEnterpriseVideoModel(info.OriginModelName); ok {
			return spec, true
		}
	} else if info.WalletMarket == "global" {
		return ratio_setting.ResolveGlobalUSDVideoModel(info.OriginModelName)
	}
	group := info.UsingGroup
	if group == "" {
		group = info.UserGroup
	}
	if spec, ok := ratio_setting.ResolveVideoCapability(info.OriginModelName, group); ok {
		return spec, true
	}
	if spec, ok := ratio_setting.ConfiguredVideoModel(info.OriginModelName); ok {
		return spec, true
	}
	if upstream := strings.TrimSpace(info.UpstreamModelName); upstream != "" {
		if spec, ok := ratio_setting.ConfiguredVideoModel(upstream); ok {
			return spec, true
		}
	}
	return ratio_setting.VideoModelSpec{}, false
}

func pixVerseWireResolution(resolution string) string {
	switch strings.ToLower(strings.TrimSpace(resolution)) {
	case "480p":
		return "480P"
	case "720p":
		return "720P"
	case "1080p":
		return "1080P"
	case "2k":
		return "2K"
	default:
		return strings.ToUpper(strings.TrimSpace(resolution))
	}
}

func pixVerseItemURL(item map[string]any) string {
	kind, _ := item["type"].(string)
	if raw, ok := item[kind].(map[string]any); ok {
		if u, ok := raw["url"].(string); ok && strings.TrimSpace(u) != "" {
			return strings.TrimSpace(u)
		}
	}
	if u, ok := item[kind].(string); ok && strings.TrimSpace(u) != "" {
		return strings.TrimSpace(u)
	}
	if u, ok := item["url"].(string); ok {
		return strings.TrimSpace(u)
	}
	return ""
}

func pixVerseItemRole(item map[string]any) string {
	if role, ok := item["role"].(string); ok {
		return strings.ToLower(strings.TrimSpace(role))
	}
	return ""
}

func pixVerseItemLabel(item map[string]any) string {
	for _, key := range []string{"text", "name", "label"} {
		if label, ok := item[key].(string); ok && strings.TrimSpace(label) != "" {
			return strings.TrimSpace(label)
		}
	}
	return ""
}

func validatePixVerseMediaURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("参考素材地址不能为空")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return nil
	}
	return errors.New("参考素材需为公开的 HTTP/HTTPS 链接或内联数据地址")
}

func rewritePixVerseReferenceMentions(prompt string, imageLabels, videoLabels, audioLabels []string) string {
	if prompt == "" || !strings.Contains(prompt, "@") {
		return prompt
	}
	rules := []struct {
		prefix string
		labels []string
	}{
		{"图片", imageLabels}, {"图", imageLabels},
		{"image", imageLabels}, {"Image", imageLabels}, {"IMAGE", imageLabels},
		{"视频", videoLabels}, {"video", videoLabels}, {"Video", videoLabels}, {"VIDEO", videoLabels},
		{"音频", audioLabels}, {"audio", audioLabels}, {"Audio", audioLabels}, {"AUDIO", audioLabels},
	}
	var out strings.Builder
	out.Grow(len(prompt))
	last := 0
	for i := 0; i < len(prompt); {
		if prompt[i] != '@' {
			i++
			continue
		}
		rest := prompt[i+1:]
		matched := false
		for _, rule := range rules {
			if len(rule.labels) == 0 || !strings.HasPrefix(rest, rule.prefix) {
				continue
			}
			after := rest[len(rule.prefix):]
			digits := 0
			for digits < len(after) && after[digits] >= '0' && after[digits] <= '9' {
				digits++
			}
			if digits == 0 || after[0] == '0' {
				continue
			}
			n, parseErr := strconv.Atoi(after[:digits])
			if parseErr != nil || n < 1 || n > len(rule.labels) {
				continue
			}
			label := strings.TrimSpace(rule.labels[n-1])
			if label == "" {
				continue
			}
			out.WriteString(prompt[last:i])
			out.WriteByte('@')
			out.WriteString(label)
			end := i + 1 + len(rule.prefix) + digits
			if end < len(prompt) {
				next, _ := utf8.DecodeRuneInString(prompt[end:])
				if !unicode.IsSpace(next) && !strings.ContainsRune("，。！？；：、,.!?;:()（）[]【】《》<>\"'", next) {
					out.WriteByte(' ')
				}
			}
			i = end
			last = i
			matched = true
			break
		}
		if !matched {
			i++
		}
	}
	if last == 0 {
		return prompt
	}
	out.WriteString(prompt[last:])
	return out.String()
}

func (a *TaskAdaptor) buildVODPixVersePlan(c *gin.Context, info *relaycommon.RelayInfo) (*vodPixVersePlan, error) {
	_, _, canonicalUpstream, err := resolveVODPixVerseTarget(c, info)
	if err != nil {
		return nil, err
	}
	spec, ok := resolveVODPixVerseVideoSpec(info)
	if !ok || !ratio_setting.IsVODPixVersePayload(spec.Payload) || spec.Seconds == nil {
		return nil, fmt.Errorf("PixVerse V7 model %s is not configured in the video pricebook", info.OriginModelName)
	}

	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil || raw == nil {
		return nil, fmt.Errorf("request body must be a JSON object")
	}
	var req relaycommon.TaskSubmitReq
	if err := relaycommon.UnmarshalVideoRequest(c, &req); err != nil {
		return nil, err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		return nil, err
	}

	operation, err := relaycommon.VideoOperation(raw)
	if err != nil {
		return nil, err
	}
	operation = strings.ToLower(strings.TrimSpace(operation))
	switch operation {
	case "", "text_to_video", "image_to_video", "reference_to_video":
	default:
		return nil, fmt.Errorf("PixVerse V7 仅支持 text_to_video、image_to_video（仅首帧）和 reference_to_video，不支持 %q", operation)
	}
	if eff.HasDraftTask() {
		return nil, errors.New("PixVerse V7 不支持样片/续写任务")
	}
	if v, ok := raw["draft"]; ok && v != nil {
		if b, ok := v.(bool); !ok || b {
			return nil, errors.New("PixVerse V7 不支持样片/续写任务")
		}
	}

	prompt := strings.TrimSpace(req.Prompt)
	if utf8.RuneCountInString(prompt) > vodPixVersePromptMaxChars {
		return nil, fmt.Errorf("PixVerse V7 提示词不能超过 %d 字符", vodPixVersePromptMaxChars)
	}

	duration := 5
	if eff.Duration != nil {
		duration = *eff.Duration
	} else if req.HasDuration() {
		duration = req.Duration
	}
	if duration < vodPixVerseMinDurationSeconds || duration > vodPixVerseMaxDurationSeconds {
		return nil, fmt.Errorf("PixVerse V7 时长需为 %d–%d 秒的整数秒", vodPixVerseMinDurationSeconds, vodPixVerseMaxDurationSeconds)
	}

	resolution := ""
	if eff.Resolution != nil {
		resolution = strings.ToLower(strings.TrimSpace(*eff.Resolution))
	}
	if resolution == "" {
		resolution = strings.ToLower(strings.TrimSpace(spec.DefaultResolution()))
	}
	if !common.StringsContains(vodPixVerseAllowedResolutions, resolution) || !common.StringsContains(spec.Resolutions, resolution) {
		return nil, fmt.Errorf("PixVerse V7 不支持分辨率 %q（支持 480p / 720p / 1080p / 2K）", resolution)
	}
	rate, priced := spec.Pricing.Rates[resolution]
	if !priced || rate.Output <= 0 {
		return nil, fmt.Errorf("PixVerse V7 分辨率 %s 未配置视频秒价", resolution)
	}

	ratio := ""
	if eff.Ratio != nil {
		ratio = strings.ToLower(strings.TrimSpace(*eff.Ratio))
	}

	// Parse normalized media items from content[] / legacy direct fields.
	type parsedMedia struct {
		Kind  string
		Role  string
		URL   string
		Label string
	}
	media := make([]parsedMedia, 0, len(eff.Items))
	imageCount, videoCount, audioCount := 0, 0, 0
	hasFirstFrame, hasExplicitRef := false, false
	for _, item := range eff.Items {
		kind, _ := item["type"].(string)
		if kind == "text" || kind == "prompt" {
			continue
		}
		if kind == "draft_task" {
			return nil, errors.New("PixVerse V7 不支持样片/续写任务")
		}
		role := pixVerseItemRole(item)
		mediaURL := pixVerseItemURL(item)
		if mediaURL == "" {
			return nil, errors.New("参考素材缺少有效地址")
		}
		if err := validatePixVerseMediaURL(mediaURL); err != nil {
			return nil, err
		}
		label := pixVerseItemLabel(item)
		switch kind {
		case "image_url":
			imageCount++
			switch role {
			case "":
			case "first_frame", "reference", "reference_image":
			default:
				return nil, fmt.Errorf("第 %d 张参考图（@图片%d）使用不支持的用途 %q；PixVerse V7 图生仅支持首帧，不支持尾帧/中间帧", imageCount, imageCount, role)
			}
			if role == "first_frame" {
				hasFirstFrame = true
			}
			if role == "reference" || role == "reference_image" {
				hasExplicitRef = true
			}
		case "video_url":
			videoCount++
			if role != "" && role != "reference" && role != "reference_video" {
				return nil, fmt.Errorf("第 %d 个参考视频（@视频%d）用途不合法：%q", videoCount, videoCount, role)
			}
			if role == "reference" || role == "reference_video" {
				hasExplicitRef = true
			}
		case "audio_url":
			audioCount++
			if role != "" && role != "reference" && role != "reference_audio" {
				return nil, fmt.Errorf("第 %d 段参考音频（@音频%d）用途不合法：%q", audioCount, audioCount, role)
			}
			if role == "reference" || role == "reference_audio" {
				hasExplicitRef = true
			}
		default:
			return nil, fmt.Errorf("PixVerse V7 不支持素材类型 %q", kind)
		}
		media = append(media, parsedMedia{Kind: kind, Role: role, URL: mediaURL, Label: label})
	}
	if hasFirstFrame && len(media) > 1 {
		return nil, errors.New("PixVerse V7 首帧图与参考素材不能混用")
	}

	inferReference := hasExplicitRef || videoCount > 0 || audioCount > 0 || imageCount > 1
	if operation == "" {
		switch {
		case hasFirstFrame && len(media) == 1:
			operation = "image_to_video"
		case hasFirstFrame || imageCount > 0 && !inferReference:
			operation = "image_to_video"
		case inferReference:
			operation = "reference_to_video"
		case len(media) == 0:
			operation = "text_to_video"
		}
	}

	plan := &vodPixVersePlan{
		Upstream:       canonicalUpstream,
		Prompt:         prompt,
		Duration:       duration,
		Resolution:     resolution,
		WireResolution: pixVerseWireResolution(resolution),
		GenerateAudio:  true,
		OutputRate:     rate.Output,
		InputRate:      rate.Input,
	}
	if eff.GenerateAudio != nil {
		plan.GenerateAudio = *eff.GenerateAudio
	} else if req.Audio != nil {
		plan.GenerateAudio = *req.Audio
	} else {
		plan.GenerateAudio = spec.Audio
	}
	if (eff.Watermark != nil && *eff.Watermark) || (req.Watermark != nil && *req.Watermark) {
		return nil, errors.New("PixVerse V7 不支持 watermark 水印开关")
	}

	switch operation {
	case "text_to_video":
		if len(media) > 0 {
			return nil, errors.New("text_to_video 不能携带参考素材")
		}
		if prompt == "" {
			return nil, errors.New("PixVerse V7 文生视频需要填写提示词")
		}
		if ratio == "" {
			ratio = "16:9"
		}
		if !common.StringsContains(vodPixVerseAllowedRatios, ratio) {
			return nil, fmt.Errorf("PixVerse V7 文生视频不支持宽高比 %q", ratio)
		}
		plan.AspectRatio = ratio
	case "image_to_video":
		if len(media) != 1 || imageCount != 1 || videoCount > 0 || audioCount > 0 {
			if imageCount > 1 {
				return nil, errors.New("PixVerse V7 图生视频仅支持 1 张首帧图片，不支持首尾帧或尾帧")
			}
			return nil, errors.New("PixVerse V7 图生视频需要且仅需要 1 张首帧图片")
		}
		item := media[0]
		if item.Role != "" && item.Role != "first_frame" && item.Role != "reference" && item.Role != "reference_image" {
			return nil, fmt.Errorf("PixVerse V7 图生视频仅支持首帧图片，不支持 %q", item.Role)
		}
		plan.IsImageToVideo = true
		plan.Files = []vodPixVerseFile{{Category: "Image", Usage: "FirstFrame", URL: item.URL}}
		plan.MediaKinds = []string{"image"}
		// Image-to-video follows the first frame aspect ratio; do not send AspectRatio.
	case "reference_to_video":
		if hasFirstFrame {
			return nil, errors.New("PixVerse V7 首帧图与参考素材不能混用；参考生请全部使用参考素材")
		}
		if imageCount == 0 && videoCount == 0 && audioCount == 0 {
			return nil, errors.New("PixVerse V7 参考生视频至少需要 1 张参考图、1 段参考视频或 1 段参考音频")
		}
		if imageCount > vodPixVerseMaxImages {
			return nil, fmt.Errorf("第 %d 张参考图（@图片%d）超出上限：PixVerse V7 最多支持 %d 张参考图", imageCount, imageCount, vodPixVerseMaxImages)
		}
		if videoCount > vodPixVerseMaxVideos {
			return nil, fmt.Errorf("第 %d 个参考视频（@视频%d）超出上限：PixVerse V7 最多支持 %d 段参考视频", videoCount, videoCount, vodPixVerseMaxVideos)
		}
		if audioCount > vodPixVerseMaxAudios {
			return nil, fmt.Errorf("第 %d 段参考音频（@音频%d）超出上限：PixVerse V7 最多支持 %d 段参考音频", audioCount, audioCount, vodPixVerseMaxAudios)
		}
		if audioCount > 0 && imageCount == 0 && videoCount == 0 {
			return nil, errors.New("PixVerse V7 音频参考不能单独使用，须同时搭配至少 1 张参考图或 1 段参考视频")
		}
		if ratio == "" {
			ratio = "16:9"
		}
		if ratio != "auto" && !common.StringsContains(vodPixVerseAllowedRatios, ratio) {
			return nil, fmt.Errorf("PixVerse V7 参考生视频不支持宽高比 %q", ratio)
		}
		plan.IsReference = true
		plan.AspectRatio = ratio

		imageLabels := make([]string, 0, imageCount)
		videoLabels := make([]string, 0, videoCount)
		audioLabels := make([]string, 0, audioCount)
		seenLabels := map[string]bool{}
		for _, item := range media {
			var category, prefix string
			var labels *[]string
			switch item.Kind {
			case "image_url":
				category, prefix, labels = "Image", "pic", &imageLabels
			case "video_url":
				category, prefix, labels = "Video", "video", &videoLabels
			case "audio_url":
				category, prefix, labels = "Audio", "audio", &audioLabels
			default:
				return nil, fmt.Errorf("unsupported PixVerse V7 reference kind: %s", item.Kind)
			}
			label := item.Label
			if label == "" {
				label = fmt.Sprintf("%s%d", prefix, len(*labels)+1)
			}
			if !vodPixVerseLabelPattern.MatchString(label) {
				return nil, fmt.Errorf("参考素材名称 %q 无效：仅支持中英文、数字与下划线，长度 1–32", label)
			}
			if seenLabels[label] {
				return nil, fmt.Errorf("参考素材名称 %q 重复，请为每个参考素材使用唯一名称", label)
			}
			seenLabels[label] = true
			*labels = append(*labels, label)
			plan.Files = append(plan.Files, vodPixVerseFile{Category: category, Usage: "Reference", URL: item.URL, Text: label})
			switch category {
			case "Image":
				plan.MediaKinds = append(plan.MediaKinds, "image")
			case "Video":
				plan.MediaKinds = append(plan.MediaKinds, "video")
				plan.ReferenceVideoURL = append(plan.ReferenceVideoURL, item.URL)
			case "Audio":
				plan.MediaKinds = append(plan.MediaKinds, "audio")
			}
		}
		plan.Prompt = rewritePixVerseReferenceMentions(plan.Prompt, imageLabels, videoLabels, audioLabels)
	}
	if len(plan.ReferenceVideoURL) > 0 && rate.Input <= 0 {
		return nil, fmt.Errorf("PixVerse V7 分辨率 %s 未配置参考视频秒价", resolution)
	}
	return plan, nil
}

func (a *TaskAdaptor) validateVODPixVerse(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	plan, err := a.buildVODPixVersePlan(c, info)
	if err != nil {
		var refPrep *relaycommon.ReferenceAssetPrepError
		if errors.As(err, &refPrep) {
			msg := relaycommon.FormatReferenceAssetPrepError(c, info, refPrep)
			return service.TaskErrorWrapperLocal(errors.New(msg), "invalid_reference_media", http.StatusBadRequest)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_video_parameters", http.StatusBadRequest)
	}
	a.pixverse = plan
	a.upstream = plan.Upstream
	action := constant.TaskActionText2Video
	switch {
	case plan.IsImageToVideo:
		action = constant.TaskActionImage2Video
	case plan.IsReference:
		action = constant.TaskActionReferenceGenerate
	}
	if info != nil && info.TaskRelayInfo != nil {
		info.Action = action
		if len(plan.MediaKinds) > 0 {
			info.ReferenceMediaKinds = append([]string(nil), plan.MediaKinds...)
		}
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{
		Model:    info.OriginModelName,
		Prompt:   plan.Prompt,
		Duration: plan.Duration,
	})
	return nil
}

func pixVerseV7ReserveInputSeconds(hasReferenceVideo bool, measuredRefSeconds *float64) float64 {
	if !hasReferenceVideo {
		return 0
	}
	inSec := float64(vodPixVerseMaxRefTotalSeconds)
	if measuredRefSeconds != nil && !math.IsNaN(*measuredRefSeconds) && !math.IsInf(*measuredRefSeconds, 0) && *measuredRefSeconds > 0 {
		measured := math.Ceil(*measuredRefSeconds)
		if measured < inSec {
			inSec = measured
		}
	}
	return inSec
}

func (a *TaskAdaptor) estimateVODPixVerse(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	if a.pixverse == nil {
		return nil
	}
	p := a.pixverse
	var measured *float64
	if c != nil && len(p.ReferenceVideoURL) > 0 {
		measured = aliMeasuredReferenceVideoSecondsForPixVerse(c, p.ReferenceVideoURL)
	}
	inSec := pixVerseV7ReserveInputSeconds(len(p.ReferenceVideoURL) > 0, measured)
	p.InputVideoSeconds = inSec
	p.Cost = float64(p.Duration)*p.OutputRate + inSec*p.InputRate
	currency := "CNY"
	if info != nil && info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	billing := map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          p.Resolution,
		"output_seconds":      float64(p.Duration),
		"input_video_seconds": inSec,
		"total_seconds":       float64(p.Duration) + inSec,
		"currency":            currency,
	}
	if currency == "USD" {
		billing["output_price_usd"] = p.OutputRate
		billing["video_input_price_usd"] = p.InputRate
		billing["per_second_usd"] = p.OutputRate
	} else {
		billing["output_price_cny"] = p.OutputRate
		billing["video_input_price_cny"] = p.InputRate
		billing["per_second_cny"] = p.OutputRate
	}
	if c != nil {
		c.Set("video_second_billing", billing)
	}
	return map[string]float64{"billable_units": p.Cost}
}

func aliMeasuredReferenceVideoSecondsForPixVerse(c *gin.Context, urls []string) *float64 {
	if c == nil || len(urls) == 0 {
		return nil
	}
	raw, _ := c.Get("measured_reference_video_metadata")
	return service.SumMeasuredReferenceVideoSeconds(raw, urls)
}

func (a *TaskAdaptor) buildVODPixVerseBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	p := a.pixverse
	if p == nil {
		var err error
		p, err = a.buildVODPixVersePlan(c, info)
		if err != nil {
			return nil, err
		}
		a.pixverse = p
	}
	app, _, _, err := tencent.ParseVODCredential(a.key)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"StorageMode":     "Temporary",
		"Duration":        p.Duration,
		"Resolution":      p.WireResolution,
		"AudioGeneration": enabled(p.GenerateAudio),
	}
	if !p.IsImageToVideo && p.AspectRatio != "" {
		out["AspectRatio"] = p.AspectRatio
	}
	body := map[string]any{
		"SubAppId":     app,
		"ModelName":    "PixVerse",
		"ModelVersion": "v7",
		"OutputConfig": out,
	}
	if p.Prompt != "" {
		body["Prompt"] = p.Prompt
	}
	if len(p.Files) > 0 {
		files := make([]map[string]string, 0, len(p.Files))
		for _, f := range p.Files {
			file := map[string]string{
				"Type":     "Url",
				"Category": f.Category,
				"Url":      strings.TrimSpace(f.URL),
				"Usage":    f.Usage,
			}
			if f.Usage == "Reference" && strings.TrimSpace(f.Text) != "" {
				file["Text"] = strings.TrimSpace(f.Text)
			}
			files = append(files, file)
		}
		body["FileInfos"] = files
	}
	if info != nil && info.TaskRelayInfo != nil && info.PublicTaskID != "" {
		body["SessionId"] = info.PublicTaskID
		if ctxToken := service.SignedTaskCallbackContext(info.PublicTaskID, 0); ctxToken != "" {
			body["SessionContext"] = ctxToken
		}
	}
	data, err := common.Marshal(body)
	return bytes.NewReader(data), err
}

func normalizePixVerseResultResolution(raw string) string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "2k" || norm == "4k" || norm == "480p" || norm == "720p" || norm == "1080p" {
		return norm
	}
	return norm
}

func parseVODPixVerseResult(t *videoTask, expectedUpstream string) (*relaycommon.TaskInfo, error) {
	if !isVODPixVerseTaskModel(t.Input.ModelName, t.Input.ModelVersion) {
		return nil, errors.New("VOD task model does not match PixVerse V7")
	}
	if strings.TrimSpace(expectedUpstream) != "" {
		if _, wantVersion, ok := common.ParseVODPixVerseUpstream(expectedUpstream); ok && !strings.EqualFold(strings.TrimSpace(t.Input.ModelVersion), wantVersion) {
			return nil, fmt.Errorf("VOD task model version %q does not match expected %q", t.Input.ModelVersion, wantVersion)
		}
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
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD PixVerse V7 task is missing its video")
	}
	parsed, err := url.Parse(videoURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("finished VOD PixVerse V7 task has no valid HTTPS video URL")
	}

	res := normalizePixVerseResultResolution(t.Input.OutputConfig.Resolution)
	if res != "" && !common.StringsContains(vodPixVerseAllowedResolutions, res) {
		return nil, errors.New("finished VOD PixVerse V7 task has an unpriced resolution")
	}
	maxOut := float64(vodPixVerseMaxDurationSeconds)
	if d := t.Input.OutputConfig.Duration; !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 && d < maxOut {
		maxOut = d
	}
	totalSec := t.Output.Usage.TotalSeconds
	if math.IsNaN(totalSec) || math.IsInf(totalSec, 0) || totalSec < 0 {
		return nil, errors.New("finished VOD PixVerse V7 task has invalid TotalSeconds")
	}
	maxTotal := maxOut + float64(vodPixVerseMaxRefTotalSeconds)
	if totalSec > maxTotal+0.05 {
		return nil, fmt.Errorf("finished VOD PixVerse V7 task TotalSeconds %.2f exceeds cap %.0f", totalSec, maxTotal)
	}
	if totalSec > maxTotal {
		totalSec = maxTotal
	}

	var outSecPtr, inSecPtr *float64
	outSec := 0.0
	if t.Output.Usage.OutputSeconds != nil {
		v := *t.Output.Usage.OutputSeconds
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, errors.New("finished VOD PixVerse V7 task has invalid OutputSeconds")
		}
		if v > maxOut+0.05 {
			return nil, fmt.Errorf("finished VOD PixVerse V7 task OutputSeconds %.2f exceeds cap %.0f", v, maxOut)
		}
		if v > maxOut {
			v = maxOut
		}
		if v > 0 {
			outSec = v
			outSecPtr = &v
		}
	}
	inSec := 0.0
	hasInSec := false
	if t.Output.Usage.InputSeconds != nil {
		v := *t.Output.Usage.InputSeconds
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, errors.New("finished VOD PixVerse V7 task has invalid InputSeconds")
		}
		if v > float64(vodPixVerseMaxRefTotalSeconds)+1.0 {
			return nil, fmt.Errorf("finished VOD PixVerse V7 task InputSeconds %.2f exceeds cap %d", v, vodPixVerseMaxRefTotalSeconds)
		}
		v = math.Ceil(v - 1e-6)
		if v > float64(vodPixVerseMaxRefTotalSeconds) {
			v = float64(vodPixVerseMaxRefTotalSeconds)
		}
		inSec = v
		hasInSec = true
	}
	if outSec == 0 && totalSec > 0 {
		if hasInSec {
			if totalSec > inSec {
				outSec = totalSec - inSec
				if outSec > maxOut {
					outSec = maxOut
				}
			}
		} else {
			outSec = totalSec
			if outSec > maxOut {
				outSec = maxOut
			}
		}
	}
	if outSec == 0 && t.Input.OutputConfig.Duration > 0 {
		outSec = math.Min(t.Input.OutputConfig.Duration, maxOut)
	}
	if outSec == 0 && videoDuration > 0 {
		outSec = math.Min(math.Ceil(videoDuration), maxOut)
	}
	if outSec > 0 && outSecPtr == nil {
		v := outSec
		outSecPtr = &v
	}
	if !hasInSec && totalSec > 0 && outSecPtr != nil && totalSec+0.05 >= outSec {
		derived := math.Ceil(totalSec - outSec - 1e-6)
		if derived < 0 {
			derived = 0
		}
		if derived > float64(vodPixVerseMaxRefTotalSeconds) {
			return nil, fmt.Errorf("finished VOD PixVerse V7 task InputSeconds %.2f exceeds cap %d", derived, vodPixVerseMaxRefTotalSeconds)
		}
		if derived > 0 {
			v := derived
			inSecPtr = &v
			hasInSec = true
		} else if t.Output.Usage.InputSeconds != nil {
			v := 0.0
			inSecPtr = &v
			hasInSec = true
		}
	}
	if hasInSec && inSecPtr == nil {
		v := inSec
		inSecPtr = &v
	}

	r := &relaycommon.TaskInfo{
		TaskID:                t.TaskID,
		Status:                model.TaskStatusSuccess,
		Progress:              "100%",
		Url:                   videoURL,
		BillingResolution:     res,
		BillableOutputSeconds: outSecPtr,
		BillableInputSeconds:  inSecPtr,
	}
	if outSec > 0 {
		r.BillableSeconds = outSec
	} else if totalSec > 0 {
		r.BillableSeconds = totalSec
	}
	if inSecPtr != nil && outSecPtr != nil {
		r.BillableSeconds = *outSecPtr + *inSecPtr
	}
	return r, nil
}
