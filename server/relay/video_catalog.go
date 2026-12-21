package relay

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	tasktokenhub "github.com/QuantumNous/new-api/relay/channel/task/tokenhub"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func validateCatalogVideoRequest(c *gin.Context, info *relaycommon.RelayInfo) error {
	spec, ok := relaycommon.RequestVideoCapability(c, info)
	if !ok {
		return nil
	}
	var raw map[string]any
	if err := relaycommon.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	if spec.InheritsSource {
		return nil
	} // the edit adapter measures source duration/resolution
	if spec.Payload == "seedance" {
		return validateSeedanceCatalogRequest(spec, raw)
	}
	if spec.Payload == ratio_setting.PayloadFalH3 {
		// fal accepts an end-only keyframe. Its adaptor validates and prices the
		// same plan without passing it through Seedance's first-frame requirement.
		return nil
	}
	if ratio_setting.IsMagi2Payload(spec.Payload) {
		// MAGI-2 (Sand AI / Higgsfield) validates all modes (text/frame/reference/audio),
		// integer 4-30s duration, 1080p, 6 ratios, and media counts in its adaptor.
		return nil
	}
	if ratio_setting.IsKlingV4Payload(spec.Payload) {
		// Kling 4.0 / 4.0 Flash validates resolutions (case-insensitively), durations,
		// HDR/audio flags, role ordering, and media limits inside its task adaptor.
		return nil
	}
	if ratio_setting.IsVODPixVersePayload(spec.Payload) {
		// PixVerse V7 validates resolutions (case-insensitively), durations,
		// watermarks, and multimodal reference rules inside its task adaptor.
		return nil
	}
	if ratio_setting.IsVODVegaLitePayload(spec.Payload) {
		// WAND-Vega Video 1.5 Lite validates resolutions, durations, edit/extend,
		// and multimodal reference rules inside its VOD task adaptor.
		return nil
	}
	if spec.Payload == ratio_setting.PayloadTokenHubPrevis {
		return nil
	}
	if spec.Payload == ratio_setting.PayloadTokenHubKling {
		return validateTokenHubKlingCatalogRequest(c, spec, raw)
	}
	return validateGenericCatalogVideoRequest(c.Request.Context(), spec, raw)
}

func validateGenericCatalogVideoRequest(ctx context.Context, spec ratio_setting.VideoModelSpec, raw map[string]any) error {
	meta, _ := raw["metadata"].(map[string]any)
	resolution := relaycommon.EffectiveVideoResolution(raw)
	if resolution == "" {
		resolution = spec.DefaultResolution()
	}
	if !common.StringsContains(spec.Resolutions, resolution) {
		return fmt.Errorf("video resolution is not supported")
	}
	if len(spec.Pricing.Rates) > 0 {
		if _, ok := spec.Pricing.Rates[resolution]; !ok {
			return fmt.Errorf("video resolution has no price")
		}
	}
	images, videos, audios, _, _, items := countCatalogMedia(raw, meta)
	if err := validateVideoReferenceCounts(spec, images, videos, audios); err != nil {
		return err
	}
	if videos > 0 {
		maxBytes := int64(spec.Videos.MaxBytes)
		if maxBytes <= 0 {
			maxBytes = service.SeedanceReferenceVideoMaxBytes
		}
		for _, item := range items {
			if item["type"] != "video_url" {
				continue
			}
			media, _ := item["video_url"].(map[string]any)
			rawURL, _ := media["url"].(string)
			if err := service.ValidateOwnedReferenceVideoMaxBytes(ctx, rawURL, maxBytes); err != nil {
				return err
			}
		}
	}
	if images > 0 && spec.ResolutionWithReferences != "" && resolution != spec.ResolutionWithReferences {
		return fmt.Errorf("resolution with images is not supported")
	}
	if audio, ok := raw["generate_audio"].(bool); ok && audio && !spec.Audio {
		return fmt.Errorf("audio generation is not supported")
	}
	if spec.Seconds == nil {
		return fmt.Errorf("invalid video duration limits")
	}
	maxSeconds := spec.Seconds.Max
	if images > 0 && spec.Seconds.MaxWithImages > 0 {
		maxSeconds = spec.Seconds.MaxWithImages
	}
	duration, present, err := relaycommon.EffectiveVideoDuration(raw)
	if err != nil {
		return fmt.Errorf("duration must be between %d and %d seconds", spec.Seconds.Min, maxSeconds)
	}
	if present {
		if duration == -1 {
			if !spec.Seconds.Auto {
				return fmt.Errorf("automatic duration is not supported")
			}
		} else if duration < spec.Seconds.Min || duration > maxSeconds {
			return fmt.Errorf("duration must be between %d and %d seconds", spec.Seconds.Min, maxSeconds)
		}
	}
	return nil
}

// validateTokenHubKlingCatalogRequest adds the two checks the generic pass cannot
// make for this protocol. countCatalogMedia only knows the openai/seedance media
// shapes, so a first frame in the content array would slip past the limit, and the
// text-to-video aspect ratio is a catalog field this protocol does honour. The
// frame count comes from the same helper the adaptor builds its request with, so
// the limit and the provider call cannot disagree.
func validateTokenHubKlingCatalogRequest(c *gin.Context, spec ratio_setting.VideoModelSpec, raw map[string]any) error {
	if err := validateGenericCatalogVideoRequest(c.Request.Context(), spec, raw); err != nil {
		return err
	}
	var req relaycommon.TaskSubmitReq
	if err := relaycommon.UnmarshalVideoRequest(c, &req); err != nil {
		return err
	}
	frames := tasktokenhub.TaskFrameCount(req)
	if items, present, err := relaycommon.ParseVideoContent(raw); err != nil {
		return err
	} else if present {
		frames = 0
		for _, item := range items {
			if item.Kind == "image_url" {
				frames++
			}
		}
	}
	if err := validateMaxReferenceCount("images", frames, spec.Images); err != nil {
		return err
	}
	if frames > 0 {
		// Image-to-video draws its frame from the input image and carries no
		// aspect_ratio, so a ratio on such a request is not a parameter at all.
		return nil
	}
	ratio := ""
	if req.AspectRatio != nil {
		ratio = strings.TrimSpace(*req.AspectRatio)
	}
	if ratio == "" && req.Ratio != nil {
		ratio = strings.TrimSpace(*req.Ratio)
	}
	if ratio == "" {
		meta, _ := raw["metadata"].(map[string]any)
		for _, key := range []string{"aspect_ratio", "ratio"} {
			if meta == nil {
				break
			}
			v, exists := meta[key]
			if !exists || v == nil {
				continue
			}
			s, ok := v.(string)
			if !ok {
				return fmt.Errorf("%s must be a string", key)
			}
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				ratio = trimmed
				break
			}
		}
	}
	if ratio == "" && req.Size != "" {
		ratio = relaycommon.AspectRatioFromVideoSize(req.Size)
	}
	if ratio != "" && len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, ratio) {
		return fmt.Errorf("video ratio is not supported")
	}
	return nil
}

func validateSeedanceCatalogRequest(spec ratio_setting.VideoModelSpec, raw map[string]any) error {
	if err := relaycommon.NormalizeSeedanceOperation(spec, raw); err != nil {
		return err
	}
	if err := validateSeedanceTokenRequestShape(spec, raw); err != nil {
		return err
	}
	eff, err := relaycommon.ParseSeedanceEffective(raw)
	if err != nil {
		if strings.Contains(err.Error(), "duration") || strings.Contains(err.Error(), "integer") {
			min, max := spec.Seconds.Min, spec.Seconds.Max
			return fmt.Errorf("duration must be between %d and %d seconds", min, max)
		}
		return err
	}
	if eff.MetadataModel {
		return fmt.Errorf("metadata.model is not supported")
	}
	resolution := ""
	if eff.Resolution != nil {
		resolution = *eff.Resolution
	}
	if resolution == "" {
		resolution = spec.EffectiveDefaultResolution(eff.Draft)
	}
	if !common.StringsContains(spec.Resolutions, resolution) {
		return fmt.Errorf("video resolution is not supported")
	}
	if len(spec.Pricing.Rates) > 0 {
		if _, ok := spec.Pricing.Rates[resolution]; !ok {
			return fmt.Errorf("video resolution has no price")
		}
	}
	images, videos, audios, firstFrame, lastFrame := eff.MediaCounts()
	if err := validateVideoReferenceCounts(spec, images, videos, audios); err != nil {
		return err
	}
	if err := relaycommon.ValidateSeedanceFrameReferenceMix(eff); err != nil {
		return err
	}
	if audios > 0 && !spec.AudioOnly && images == 0 && videos == 0 {
		return fmt.Errorf("reference audio requires an image or video")
	}
	if images > 0 && spec.ResolutionWithReferences != "" && resolution != spec.ResolutionWithReferences {
		return fmt.Errorf("resolution with images is not supported")
	}
	if eff.GenerateAudio != nil && *eff.GenerateAudio && !spec.Audio {
		return fmt.Errorf("audio generation is not supported")
	}
	if spec.Seconds == nil {
		return fmt.Errorf("invalid video duration limits")
	}
	maxSeconds := spec.Seconds.Max
	if images > 0 && spec.Seconds.MaxWithImages > 0 {
		maxSeconds = spec.Seconds.MaxWithImages
	}
	if eff.Duration != nil {
		duration := *eff.Duration
		if duration == -1 {
			if !spec.Seconds.Auto {
				return fmt.Errorf("automatic duration is not supported")
			}
		} else if duration < spec.Seconds.Min || duration > maxSeconds {
			return fmt.Errorf("duration must be between %d and %d seconds", spec.Seconds.Min, maxSeconds)
		}
	}
	ratio := ""
	if eff.Ratio != nil {
		ratio = *eff.Ratio
	}
	if ratio != "" && len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, ratio) {
		return fmt.Errorf("video ratio is not supported")
	}
	taskType := ""
	if eff.OmniReferenceTaskType != nil {
		taskType = *eff.OmniReferenceTaskType
	}
	if err := validateCatalogTaskType(spec, taskType, ratio, durationValue(eff), eff.Duration != nil, videos, eff.Items); err != nil {
		return err
	}
	if spec.FrameRatioAdaptive && (firstFrame || lastFrame) && ratio != "" && ratio != "adaptive" {
		return fmt.Errorf("this frame task requires ratio adaptive")
	}
	if eff.OutputFormat != nil && *eff.OutputFormat != "" {
		if len(spec.OutputFormats) == 0 || !common.StringsContains(spec.OutputFormats, *eff.OutputFormat) {
			return fmt.Errorf("video output format is not supported")
		}
	}
	if err := validateSeedanceEffectiveOptions(spec, eff); err != nil {
		return err
	}
	return nil
}

func durationValue(eff relaycommon.SeedanceEffective) int {
	if eff.Duration == nil {
		return 0
	}
	return *eff.Duration
}

func validateVideoReferenceCounts(spec ratio_setting.VideoModelSpec, images, videos, audios int) error {
	if err := validateMaxReferenceCount("images", images, spec.Images); err != nil {
		return err
	}
	if err := validateSingleReferenceCount("videos", videos, spec.Videos); err != nil {
		return err
	}
	if err := validateSingleReferenceCount("audios", audios, spec.Audios); err != nil {
		return err
	}
	return nil
}

func validateMaxReferenceCount(plural string, count int, limits ratio_setting.VideoReferenceLimits) error {
	if count > limits.Max {
		if limits.Max <= 0 {
			return fmt.Errorf("reference %s are not supported by this model", plural)
		}
		return fmt.Errorf("too many reference %s: got %d, maximum is %d", plural, count, limits.Max)
	}
	return nil
}

func validateSingleReferenceCount(plural string, count int, limits ratio_setting.VideoReferenceLimits) error {
	if err := validateMaxReferenceCount(plural, count, limits); err != nil {
		return err
	}
	if count < limits.Min {
		return fmt.Errorf("not enough reference %s: got %d, minimum is %d", plural, count, limits.Min)
	}
	return nil
}

func countCatalogMedia(raw, meta map[string]any) (images, videos, audios int, firstFrame, lastFrame bool, items []map[string]any) {
	for _, key := range []string{"reference_images", "reference_image_urls"} {
		if values, ok := raw[key].([]any); ok {
			images += len(values)
		}
	}
	if raw["image"] != nil {
		images++
	}
	content := raw["content"]
	if content == nil {
		content = meta["content"]
	}
	values, _ := content.([]any)
	for _, v := range values {
		item, _ := v.(map[string]any)
		if item == nil {
			continue
		}
		items = append(items, item)
		switch item["type"] {
		case "image_url":
			images++
			if item["role"] == "first_frame" {
				firstFrame = true
			}
			if item["role"] == "last_frame" {
				lastFrame = true
			}
		case "video_url":
			videos++
		case "audio_url":
			audios++
		}
	}
	return images, videos, audios, firstFrame, lastFrame, items
}

func validateCatalogTaskType(spec ratio_setting.VideoModelSpec, taskType, ratio string, duration int, durationPresent bool, videos int, items []map[string]any) error {
	if taskType == "" {
		return nil
	}
	if len(spec.TaskTypes) == 0 || !common.StringsContains(spec.TaskTypes, taskType) {
		return fmt.Errorf("video task type is not supported")
	}
	hasReferenceVideo := videos > 0
	if !hasReferenceVideo {
		for _, item := range items {
			if item["type"] == "video_url" || item["role"] == "reference_video" {
				hasReferenceVideo = true
			}
		}
	}
	switch taskType {
	case "edit":
		if !hasReferenceVideo || ratio != "adaptive" || !durationPresent || duration != -1 {
			return fmt.Errorf("edit requires a reference video, ratio adaptive, and duration -1")
		}
	case "extend":
		if !hasReferenceVideo || ratio != "adaptive" {
			return fmt.Errorf("extend requires a reference video and ratio adaptive")
		}
	}
	return nil
}

func validateSeedanceEffectiveOptions(spec ratio_setting.VideoModelSpec, eff relaycommon.SeedanceEffective) error {
	present := map[string]bool{
		"seed":         eff.Seed != nil,
		"camera_fixed": eff.CameraFixed != nil,
		"frames":       eff.Frames != nil,
		"draft":        eff.Draft != nil,
		"service_tier": eff.ServiceTier != nil,
		"tools":        len(eff.Tools) > 0,
	}
	for _, field := range spec.Unsupported {
		if present[field] {
			return fmt.Errorf("%s is not supported", field)
		}
	}
	if eff.Draft != nil && *eff.Draft {
		if !spec.SupportsDraft480p() {
			return fmt.Errorf("draft, non-default service tiers and tools do not yet have configured video token prices")
		}
		if eff.Resolution != nil && *eff.Resolution != "" && !strings.EqualFold(*eff.Resolution, "480p") {
			return fmt.Errorf("draft mode requires 480p resolution")
		}
		if eff.HasDraftTask() {
			return fmt.Errorf("draft cannot be combined with draft_task_id")
		}
		if _, videos, _, _, _ := eff.MediaCounts(); videos > 0 {
			return fmt.Errorf("draft mode does not support reference videos")
		}
	}
	if eff.HasDraftTask() {
		if !spec.SupportsDraft480p() {
			return fmt.Errorf("draft_task_id is not supported")
		}
		if eff.HasMedia() {
			return fmt.Errorf("draft_task_id does not accept media references")
		}
		if eff.Resolution != nil && *eff.Resolution != "" && !strings.EqualFold(*eff.Resolution, "720p") && !strings.EqualFold(*eff.Resolution, "1080p") {
			return fmt.Errorf("draft_task_id requires 720p or 1080p resolution")
		}
	}
	if eff.ServiceTier != nil && *eff.ServiceTier != "" && *eff.ServiceTier != "default" {
		return fmt.Errorf("draft, non-default service tiers and tools do not yet have configured video token prices")
	}
	if len(eff.Tools) > 0 {
		if !spec.WebSearch || len(eff.Tools) != 1 || eff.Tools[0] != "web_search" {
			return fmt.Errorf("draft, non-default service tiers and tools do not yet have configured video token prices")
		}
		if eff.HasMedia() {
			return fmt.Errorf("web_search requires a text-only request")
		}
	}
	if eff.Priority != nil && (*eff.Priority < 0 || *eff.Priority > 9) {
		return fmt.Errorf("priority must be between 0 and 9")
	}
	if eff.SafetyIdentifier != nil {
		id := *eff.SafetyIdentifier
		if id == "" || len(id) > 64 || !safetyIdentifierOK(id) {
			return fmt.Errorf("safety_identifier must be at most 64 ASCII letters or digits")
		}
	}
	if eff.ExecutionExpiresAfter != nil && (*eff.ExecutionExpiresAfter < 3600 || *eff.ExecutionExpiresAfter > 259200) {
		return fmt.Errorf("execution_expires_after must be between 3600 and 259200")
	}
	if eff.CallbackURL != nil {
		url := *eff.CallbackURL
		if !strings.HasPrefix(strings.ToLower(url), "https://") && !strings.HasPrefix(strings.ToLower(url), "http://") {
			return fmt.Errorf("callback_url must be an http url")
		}
	}
	return nil
}

func validateSeedanceTokenRequestShape(spec ratio_setting.VideoModelSpec, raw map[string]any) error {
	if spec.Payload != "seedance" || spec.Pricing.Mode == "combined_seconds" {
		return nil
	}
	allowed := map[string]bool{
		"model": true, "prompt": true, "seconds": true, "duration": true, "resolution": true,
		"ratio": true, "size": true, "image": true, "images": true, "image_url": true, "input_image": true,
		"content": true, "metadata": true, "mode": true, "input_reference": true, "input_references": true,
		"first_frame": true, "first_frame_url": true, "first_frame_image": true,
		"firstFrame": true, "firstFrameUrl": true, "firstFrameImage": true, "firstImageUrl": true,
		"last_frame": true, "last_frame_url": true, "last_frame_image": true, "image_tail": true,
		"lastFrame": true, "lastFrameUrl": true, "lastFrameImage": true, "lastImageUrl": true,
		"end_image": true, "end_image_url": true, "endImageUrl": true,
		"imageUrl": true, "image_urls": true, "images_list": true,
		"frame_images": true, "image_list": true, "image_with_roles": true, "prompt_image": true,
		"reference_images": true, "reference_image_urls": true, "reference_videos": true, "reference_audios": true,
		"generate_audio": true, "watermark": true,
		"return_last_frame": true, "callback_url": true, "execution_expires_after": true,
		"priority": true, "safety_identifier": true, "omni_reference_task_type": true,
		"output_format": true, "seed": true, "camera_fixed": true, "frames": true, "draft": true,
		"draft_task_id": true, "operation": true,
		"tools": true, "service_tier": true,
		// Requested output count; the value itself is validated (and, for more
		// than one video, gated) by validateRequestedVideoCount before pricing.
		"n": true,
	}
	for key := range raw {
		if allowed[key] || relaycommon.IsVideoCompatDecoration(key) {
			continue
		}
		// A conventional alias of a field we model (aspect_ratio -> ratio) is
		// allowed here and honoured by the effective-value parser.
		if canonical := relaycommon.NormalizeVideoAlias(key); canonical != key && allowed[canonical] {
			continue
		}
		return fmt.Errorf("unsupported video parameter %s", key)
	}
	meta := map[string]any{}
	if raw != nil {
		if nested, ok := raw["metadata"].(map[string]any); ok {
			meta = nested
		}
	}
	if _, ok := meta["model"]; ok {
		return fmt.Errorf("metadata.model is not supported")
	}
	if _, ok := meta["n"]; ok {
		// n is a top-level contract; the shared allowlist would otherwise let
		// a nested copy through on routes that do not run the count contract.
		return fmt.Errorf("n must be declared at the top level")
	}
	for key := range meta {
		if key == "model" {
			return fmt.Errorf("metadata.model is not supported")
		}
		if allowed[key] || relaycommon.IsVideoCompatDecoration(key) {
			continue
		}
		if canonical := relaycommon.NormalizeVideoAlias(key); canonical != key && allowed[canonical] {
			continue
		}
		return fmt.Errorf("unsupported video parameter %s", key)
	}
	return nil
}

func safetyIdentifierOK(id string) bool {
	for _, r := range id {
		if r > 127 || !(r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')) {
			return false
		}
	}
	return true
}
