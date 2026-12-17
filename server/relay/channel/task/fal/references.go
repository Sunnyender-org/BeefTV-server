package fal

import (
	"encoding/base64"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

func hasH3ReferencesForModel(raw, meta map[string]any, modelName string) bool {
	for _, values := range []map[string]any{raw, meta} {
		for _, key := range []string{"reference_image_urls", "reference_images", "reference_video_urls", "reference_audio_urls", "video_urls", "reference_videos", "reference_conditions", "middle_image_url", "middle_frame_time"} {
			if _, ok := values[key]; ok {
				return true
			}
		}
		if ratio_setting.IsFalH3BaseModel(modelName) {
			for _, key := range []string{"image_urls", "images"} {
				if items, ok := values[key].([]any); ok && len(items) > 2 {
					return true
				}
			}
		}
		if values["operation"] == "reference_to_video" || values["videoEditOperation"] == "reference_to_video" {
			return true
		}
		if content, ok := values["content"].([]any); ok {
			for _, v := range content {
				if item, ok := v.(map[string]any); ok && (item["role"] == "reference_image" || item["role"] == "reference_audio" || item["type"] == "video_url") {
					return true
				}
			}
		}
	}
	return false
}

func buildH3References(c *gin.Context, raw, meta map[string]any, p *submitPlan, spec ratio_setting.VideoModelSpec, orderedImages []relaycommon.VideoContentItem) error {
	if orderedImages == nil {
		orderedImages = relaycommon.OrderedVideoReferenceImages(raw)
	}
	usedSlots := make([]bool, len(orderedImages))
	resolveSlot := func(u, role string, fallback int) int {
		trimmed := strings.TrimSpace(u)
		for i, item := range orderedImages {
			if !usedSlots[i] && item.URL == trimmed && (role == "" || item.Role == role) {
				usedSlots[i] = true
				return i + 1
			}
		}
		for i, item := range orderedImages {
			if !usedSlots[i] && item.URL == trimmed {
				usedSlots[i] = true
				return i + 1
			}
		}
		return fallback
	}
	value := func(key string) any {
		if v, ok := raw[key]; ok {
			return v
		}
		return meta[key]
	}
	maxModel := spec.ID == ratio_setting.FalH3MaxModel
	for _, key := range []string{"image", "image_url", "input_image", "input_reference", "first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl", "end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail", "target_audio_url", "middle_image_url", "middle_frame_time"} {
		if value(key) != nil {
			if !maxModel || key == "target_audio_url" {
				return fmt.Errorf("this reference route cannot be combined with keyframes or target audio")
			}
		}
	}
	frameCount := 0
	if maxModel {
		for _, frame := range []struct {
			dst  *string
			role string
			keys []string
		}{
			{&p.Request.ImageURL, "first_frame", []string{"image", "image_url", "input_image", "input_reference", "first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl"}},
			{&p.Request.EndImageURL, "last_frame", []string{"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail"}},
			{&p.Request.MiddleImageURL, "middle_frame", []string{"middle_image_url"}},
		} {
			for _, key := range frame.keys {
				if v := value(key); v != nil {
					u, err := mediaURL(v)
					if err != nil || u == "" {
						return fmt.Errorf("invalid reference keyframe")
					}
					if *frame.dst != "" && *frame.dst != u {
						return fmt.Errorf("ambiguous reference keyframe")
					}
					if *frame.dst == "" {
						frameCount++
						ordinal := resolveSlot(u, frame.role, frameCount)
						if err := validateImage(u, spec.Images.MaxBytes); err != nil {
							return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: ordinal, Role: frame.role, Err: err}
						}
					}
					*frame.dst = u
				}
			}
		}
		if v := value("middle_frame_time"); v != nil {
			n, err := parseDuration(v)
			if err != nil {
				return err
			}
			p.Request.MiddleFrameTime = &n
		}
		if p.Request.MiddleImageURL != "" || p.Request.MiddleFrameTime != nil {
			if p.Request.MiddleImageURL == "" || p.Request.MiddleFrameTime == nil || p.Request.ImageURL == "" || p.Request.EndImageURL == "" || p.Resolution == "1080p" {
				return fmt.Errorf("middle keyframe requires start, end, time and native 480p/768p")
			}
			frame := math.Round(*p.Request.MiddleFrameTime * 24)
			if frame <= 0 || frame >= math.Round(p.Duration*24)-1 {
				return fmt.Errorf("middle keyframe must fall strictly between first and last frames")
			}
		}
	}
	appendURL := func(dst *[]string, v any) error {
		u, err := mediaURL(v)
		// fal accepts inline MP4/MOV data URIs; the ordinary media URL parser
		// deliberately accepts only images/audio. Validate the video payload separately below.
		if s, ok := v.(string); ok && (strings.HasPrefix(s, "data:video/mp4;base64,") || strings.HasPrefix(s, "data:video/quicktime;base64,")) {
			u, err = s, nil
		}
		if err != nil {
			return err
		}
		if u == "" {
			return fmt.Errorf("reference URL must not be empty")
		}
		*dst = append(*dst, u)
		return nil
	}
	if v := value("reference_conditions"); v != nil {
		for _, key := range []string{"reference_image_urls", "reference_images", "image_urls", "images", "reference_video_urls", "reference_videos", "video_urls", "reference_audio_urls", "audio_urls"} {
			if value(key) != nil {
				return fmt.Errorf("ordered references cannot be combined with arrays")
			}
		}
		if ratio_setting.IsFalH3BaseModel(spec.ID) || len(p.Request.ReferenceImageURLs)+len(p.Request.ReferenceVideoURLs)+len(p.Request.ReferenceAudioURLs) != 0 || value("content") != nil {
			return fmt.Errorf("ordered references cannot be combined with reference arrays or content")
		}
		items, ok := v.([]any)
		if !ok || len(items) == 0 {
			return fmt.Errorf("reference_conditions must be a nonempty array")
		}
		for _, v := range items {
			item, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid ordered reference")
			}
			kind, _ := item["type"].(string)
			var dst *[]string
			switch kind {
			case "image":
				dst = &p.Request.ReferenceImageURLs
			case "video":
				dst = &p.Request.ReferenceVideoURLs
			case "audio":
				dst = &p.Request.ReferenceAudioURLs
			default:
				return fmt.Errorf("invalid ordered reference type")
			}
			if err := appendURL(dst, item["url"]); err != nil {
				return err
			}
			p.Request.ReferenceConditions = append(p.Request.ReferenceConditions, referenceCondition{Type: kind, URL: (*dst)[len(*dst)-1]})
		}
	}
	for _, field := range []struct {
		names []string
		dst   *[]string
	}{
		{[]string{"reference_image_urls", "reference_images", "image_urls", "images"}, &p.Request.ReferenceImageURLs},
		{[]string{"reference_video_urls", "reference_videos", "video_urls"}, &p.Request.ReferenceVideoURLs},
		{[]string{"reference_audio_urls", "audio_urls"}, &p.Request.ReferenceAudioURLs},
	} {
		seen := false
		for _, key := range field.names {
			if v := value(key); v != nil {
				if seen {
					return fmt.Errorf("reference aliases cannot be combined")
				}
				seen = true
				items, ok := v.([]any)
				if !ok {
					return fmt.Errorf("%s must be an array", key)
				}
				for _, item := range items {
					if err := appendURL(field.dst, item); err != nil {
						return err
					}
				}
			}
		}
	}
	if v := value("content"); v != nil {
		if len(p.Request.ReferenceImageURLs)+len(p.Request.ReferenceVideoURLs)+len(p.Request.ReferenceAudioURLs) > 0 {
			return fmt.Errorf("content and reference arrays cannot be combined")
		}
		items, ok := v.([]any)
		if !ok {
			return fmt.Errorf("content must be an array")
		}
		for _, v := range items {
			item, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid reference item")
			}
			kind, _ := item["type"].(string)
			if kind == "text" {
				continue
			}
			if role := item["role"]; role == "first_frame" || role == "last_frame" {
				return fmt.Errorf("base H3 reference mode does not accept keyframes")
			}
			var dst *[]string
			switch kind {
			case "image_url":
				dst = &p.Request.ReferenceImageURLs
			case "video_url":
				dst = &p.Request.ReferenceVideoURLs
			case "audio_url":
				dst = &p.Request.ReferenceAudioURLs
			default:
				return fmt.Errorf("unsupported reference type")
			}
			if err := appendURL(dst, item[kind]); err != nil {
				return err
			}
		}
	}
	n := len(p.Request.ReferenceImageURLs) + len(p.Request.ReferenceVideoURLs) + len(p.Request.ReferenceAudioURLs)
	if n == 0 && !p.imageMode() || n > 12 || len(p.Request.ReferenceImageURLs) > min(9, spec.Images.Max) || len(p.Request.ReferenceVideoURLs) > min(3, spec.Videos.Max) || len(p.Request.ReferenceAudioURLs) > min(3, spec.Audios.Max) {
		return fmt.Errorf("H3 accepts at most 9 images, 3 videos, 3 audios and 12 total references")
	}
	for idx, u := range p.Request.ReferenceImageURLs {
		ordinal := resolveSlot(u, "reference_image", frameCount+idx+1)
		if strings.HasPrefix(u, "data:") && !strings.HasPrefix(u, "data:image/") {
			return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: ordinal, Role: "reference_image", Err: fmt.Errorf("unsupported media format: image reference must be an image")}
		}
		if err := validateImage(u, spec.Images.MaxBytes); err != nil {
			return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: ordinal, Role: "reference_image", Err: err}
		}
	}
	videoCache, _ := c.Get("fal_h3_videos")
	videos, _ := videoCache.(map[string]service.ReferenceVideo)
	if videos == nil {
		videos = map[string]service.ReferenceVideo{}
		c.Set("fal_h3_videos", videos)
	}
	total := 0.0
	for idx, u := range p.Request.ReferenceVideoURLs {
		ordinal := idx + 1
		v, ok := videos[u]
		if !ok {
			var err error
			if encoded, inline := cutInlineVideoBase64(u); inline {
				if len(encoded) > base64.StdEncoding.EncodedLen(spec.Videos.MaxBytes) {
					return fmt.Errorf("reference video #%d exceeds the size limit (max %.0f MB)", ordinal, float64(spec.Videos.MaxBytes)/(1024*1024))
				}
				data, e := base64.StdEncoding.DecodeString(encoded)
				if e != nil {
					err = fmt.Errorf("invalid MP4 base64")
				} else {
					v, err = service.MeasureReferenceVideo(c.Request.Context(), data)
				}
			} else {
				var meta service.ReferenceVideoMetadata
				if c.GetString(service.MediaTaskTypeContextKey) == "video" {
					meta, err = service.LoadManagedReferenceVideo(c.Request.Context(), u)
				} else {
					meta, err = service.LoadSeedanceVideoMetadata(c.Request.Context(), u)
				}
				if err == nil {
					v = referenceVideoFromMetadata(u, meta)
				}
			}
			if err != nil {
				if isVideoSizeLimitError(err) {
					return fmt.Errorf("reference video #%d exceeds the size limit (max %.0f MB)", ordinal, float64(spec.Videos.MaxBytes)/(1024*1024))
				}
				return fmt.Errorf("reference video #%d cannot be read: %w", ordinal, err)
			}
			videos[u] = v
		}
		if v.DurationSeconds < 2 || v.DurationSeconds > 15 {
			return fmt.Errorf("reference video #%d duration is %.2fs; must be between 2 and 15 seconds", ordinal, v.DurationSeconds)
		}
		if service.ReferenceVideoSize(v) > int64(spec.Videos.MaxBytes) {
			return fmt.Errorf("reference video #%d exceeds the size limit (max %.0f MB)", ordinal, float64(spec.Videos.MaxBytes)/(1024*1024))
		}
		total += v.DurationSeconds
	}
	if total > float64(spec.Videos.MaxTotalSeconds) {
		return fmt.Errorf("reference videos must total at most 15 seconds")
	}
	audioCache, _ := c.Get("fal_h3_audio")
	audios, _ := audioCache.(map[string]service.ReferenceAudio)
	if audios == nil {
		audios = map[string]service.ReferenceAudio{}
		c.Set("fal_h3_audio", audios)
	}
	total = 0
	for idx, u := range p.Request.ReferenceAudioURLs {
		ordinal := idx + 1
		a, ok := audios[u]
		if !ok {
			var err error
			if c.GetString(service.MediaTaskTypeContextKey) == "video" {
				a, err = service.LoadManagedReferenceAudio(c.Request.Context(), u)
			} else {
				a, err = service.LoadReferenceAudio(c.Request.Context(), u)
			}
			if err != nil {
				return fmt.Errorf("reference audio #%d cannot be read: %w", ordinal, err)
			}
			audios[u] = a
		}
		if a.DurationSeconds < 2 || a.DurationSeconds > 15 {
			return fmt.Errorf("reference audio #%d duration is %.2fs; must be between 2 and 15 seconds", ordinal, a.DurationSeconds)
		}
		if a.SizeBytes > int64(spec.Audios.MaxBytes) {
			return fmt.Errorf("reference audio #%d exceeds the size limit (max %.0f MB)", ordinal, float64(spec.Audios.MaxBytes)/(1024*1024))
		}
		total += a.DurationSeconds
	}
	if total > float64(spec.Audios.MaxTotalSeconds) {
		return fmt.Errorf("reference audio must total at most 15 seconds")
	}
	p.Request.AspectRatio = "adaptive"
	if v := value("aspect_ratio"); v != nil {
		ratio, ok := v.(string)
		if !ok {
			return fmt.Errorf("invalid aspect ratio")
		}
		p.Request.AspectRatio = ratio
	} else if v := value("ratio"); v != nil {
		ratio, ok := v.(string)
		if !ok {
			return fmt.Errorf("invalid aspect ratio")
		}
		p.Request.AspectRatio = ratio
	} else if sizeVal, ok := value("size").(string); ok {
		if derived := relaycommon.AspectRatioFromVideoSize(sizeVal); derived != "" {
			p.Request.AspectRatio = derived
		}
	}
	if !common.StringsContains(spec.Ratios, p.Request.AspectRatio) {
		return fmt.Errorf("unsupported reference aspect ratio")
	}
	p.ReferenceMode = true
	if len(p.Request.ReferenceConditions) > 0 {
		p.Request.ReferenceImageURLs = nil
		p.Request.ReferenceVideoURLs = nil
		p.Request.ReferenceAudioURLs = nil
	}
	return nil
}

func cutInlineVideoBase64(u string) (string, bool) {
	if encoded, ok := strings.CutPrefix(u, "data:video/mp4;base64,"); ok {
		return encoded, true
	}
	if encoded, ok := strings.CutPrefix(u, "data:video/quicktime;base64,"); ok {
		return encoded, true
	}
	return "", false
}

func referenceVideoFromMetadata(sourceURL string, meta service.ReferenceVideoMetadata) service.ReferenceVideo {
	shortEdge := meta.Width
	if meta.Height < shortEdge {
		shortEdge = meta.Height
	}
	resolution := "720p"
	if shortEdge > 0 && shortEdge <= 480 {
		resolution = "480p"
	}
	return service.ReferenceVideo{
		SourceURL:       sourceURL,
		SizeBytes:       meta.SizeBytes,
		Seconds:         int(math.Ceil(meta.DurationSeconds)),
		DurationSeconds: meta.DurationSeconds,
		Resolution:      resolution,
	}
}

func isVideoSizeLimitError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	return strings.Contains(msg, "不能超过") || strings.Contains(msg, "无法完整读取或超过") || strings.Contains(low, "exceeds") || strings.Contains(low, "at most ")
}
