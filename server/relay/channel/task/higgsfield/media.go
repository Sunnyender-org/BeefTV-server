package higgsfield

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	higgsfieldVideosContextKey = "higgsfield_magi2_videos"
	higgsfieldAudiosContextKey = "higgsfield_magi2_audios"
)

var (
	firstFrameFields = []string{
		"image", "image_url", "input_image", "input_reference",
		"first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl",
	}
	endFrameFields = []string{
		"end_image_url", "last_frame", "last_frame_url", "last_frame_image", "lastFrameUrl", "image_tail",
	}
	referenceImageArrayFields = []string{"image_urls", "reference_image_urls", "reference_images", "images"}
	referenceVideoArrayFields = []string{"video_urls", "reference_video_urls", "reference_videos"}
	referenceAudioArrayFields = []string{"audio_urls", "reference_audio_urls"}

	higgsfieldLoadManagedVideoMetadata = service.LoadManagedReferenceVideo
	higgsfieldLoadVideoMetadata        = service.LoadSeedanceVideoMetadata
)

func populateMediaInputs(
	raw, meta map[string]any,
	value func(string) any,
	operation string,
	p *submitPlan,
) error {
	items, contentPresent, err := relaycommon.ParseVideoContent(raw)
	if err != nil {
		return err
	}
	hasDirectMedia := hasAnyDirectMediaField(raw, meta)
	// Reject any mixture of content array (even text-only or empty) with direct
	// media fields so direct references are never silently dropped.
	if contentPresent && hasDirectMedia {
		return fmt.Errorf("supply video references only once")
	}

	if contentPresent {
		return populateFromContent(items, operation, p)
	}
	return populateFromDirectFields(value, operation, p)
}

func hasAnyDirectMediaField(raw, meta map[string]any) bool {
	allKeys := make([]string, 0, len(firstFrameFields)+len(endFrameFields)+len(referenceImageArrayFields)+len(referenceVideoArrayFields)+len(referenceAudioArrayFields)+2)
	allKeys = append(allKeys, firstFrameFields...)
	allKeys = append(allKeys, endFrameFields...)
	allKeys = append(allKeys, referenceImageArrayFields...)
	allKeys = append(allKeys, referenceVideoArrayFields...)
	allKeys = append(allKeys, referenceAudioArrayFields...)
	allKeys = append(allKeys, "video_url", "target_audio_url")
	for _, values := range []map[string]any{raw, meta} {
		for _, key := range allKeys {
			if v, ok := values[key]; ok && v != nil {
				return true
			}
		}
	}
	return false
}

func populateFromContent(items []relaycommon.VideoContentItem, operation string, p *submitPlan) error {
	if operation == "text_to_video" && len(items) > 0 {
		return fmt.Errorf("text_to_video does not accept references")
	}
	if len(items) == 0 {
		switch operation {
		case "image_to_video":
			return fmt.Errorf("image_to_video requires a first frame image")
		case "reference_to_video":
			return fmt.Errorf("reference_to_video requires at least one image, video, or audio reference")
		case "audio_to_video":
			return fmt.Errorf("audio_to_video requires at least one audio reference")
		default:
			p.Mode = modeTextToVideo
			return nil
		}
	}

	var (
		hasFirstFrame    bool
		hasLastFrame     bool
		hasExplicitRef   bool
		imageCount       int
		videoCount       int
		audioCount       int
		hasExplicitFrame bool
	)
	for _, item := range items {
		if item.Role == "middle_frame" {
			return fmt.Errorf("MAGI-2 does not support middle_frame")
		}
		switch item.Kind {
		case "image_url":
			imageCount++
		case "video_url":
			videoCount++
			hasExplicitRef = true
		case "audio_url":
			audioCount++
			hasExplicitRef = true
		}
		switch item.Role {
		case "first_frame":
			hasFirstFrame = true
			hasExplicitFrame = true
		case "last_frame":
			hasLastFrame = true
			hasExplicitFrame = true
		case "reference_image", "reference_video", "reference_audio":
			hasExplicitRef = true
		}
	}

	if operation == "image_to_video" {
		if videoCount > 0 || audioCount > 0 {
			return fmt.Errorf("image_to_video only accepts image frames")
		}
		if imageCount > 2 {
			return fmt.Errorf("image_to_video accepts at most two keyframes")
		}
		if !hasExplicitFrame {
			for i := range items {
				if i == 0 {
					items[i].Role = "first_frame"
					hasFirstFrame = true
				} else {
					items[i].Role = "last_frame"
					hasLastFrame = true
				}
			}
			hasExplicitFrame = true
			hasExplicitRef = false
		}
	}

	if hasExplicitFrame && hasExplicitRef {
		return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
	}

	if operation == "image_to_video" || hasExplicitFrame {
		if operation == "reference_to_video" || operation == "audio_to_video" {
			return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
		}
		for _, item := range items {
			if item.Kind != "image_url" {
				return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
			}
			switch item.Role {
			case "first_frame":
				p.FirstFrame = strings.TrimSpace(item.URL)
			case "last_frame":
				p.EndFrame = strings.TrimSpace(item.URL)
			case "":
				if p.FirstFrame == "" {
					p.FirstFrame = strings.TrimSpace(item.URL)
				} else if p.EndFrame == "" {
					p.EndFrame = strings.TrimSpace(item.URL)
				} else {
					return fmt.Errorf("image_to_video accepts at most two keyframes")
				}
			default:
				return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
			}
		}
		if p.FirstFrame == "" && hasLastFrame {
			return fmt.Errorf("MAGI-2 image-to-video requires a first frame image")
		}
		if p.FirstFrame == "" && !hasFirstFrame {
			return fmt.Errorf("MAGI-2 image-to-video requires a first frame image")
		}
		p.Mode = modeImageToVideo
		return nil
	}

	useReferenceMode := operation == "reference_to_video" || operation == "audio_to_video" || hasExplicitRef || imageCount > 2
	if !useReferenceMode {
		for i, item := range items {
			if i == 0 {
				p.FirstFrame = strings.TrimSpace(item.URL)
			} else {
				p.EndFrame = strings.TrimSpace(item.URL)
			}
		}
		p.Mode = modeImageToVideo
		return nil
	}

	if operation == "audio_to_video" && audioCount == 0 {
		return fmt.Errorf("audio_to_video requires at least one audio reference")
	}
	for _, item := range items {
		u := strings.TrimSpace(item.URL)
		switch item.Kind {
		case "image_url":
			p.ImageURLs = append(p.ImageURLs, u)
		case "video_url":
			p.VideoURLs = append(p.VideoURLs, u)
		case "audio_url":
			p.AudioURLs = append(p.AudioURLs, u)
		}
	}
	p.Mode = modeReferenceToVideo
	return nil
}

func populateFromDirectFields(value func(string) any, operation string, p *submitPlan) error {
	var firstFrame, endFrame string
	for _, key := range firstFrameFields {
		if err := setFrameURL(&firstFrame, value(key)); err != nil {
			return err
		}
	}
	for _, key := range endFrameFields {
		if err := setFrameURL(&endFrame, value(key)); err != nil {
			return err
		}
	}

	images, hasImagesArr, err := readDirectMediaArray(value, referenceImageArrayFields)
	if err != nil {
		return err
	}
	videos, hasVideosArr, err := readDirectMediaArray(value, referenceVideoArrayFields)
	if err != nil {
		return err
	}
	audios, hasAudiosArr, err := readDirectMediaArray(value, referenceAudioArrayFields)
	if err != nil {
		return err
	}
	if v := value("video_url"); v != nil {
		if hasVideosArr {
			return fmt.Errorf("reference aliases cannot be combined")
		}
		u, err := extractMediaString(v)
		if err != nil {
			return err
		}
		if u != "" {
			videos = append(videos, u)
			hasVideosArr = true
		}
	}
	if v := value("target_audio_url"); v != nil {
		if hasAudiosArr {
			return fmt.Errorf("reference aliases cannot be combined")
		}
		u, err := extractMediaString(v)
		if err != nil {
			return err
		}
		if u != "" {
			audios = append(audios, u)
			hasAudiosArr = true
		}
	}

	hasFrames := firstFrame != "" || endFrame != ""
	hasRefs := len(images) > 0 || len(videos) > 0 || len(audios) > 0

	if operation == "text_to_video" && (hasFrames || hasRefs) {
		return fmt.Errorf("text_to_video does not accept references")
	}

	if operation == "image_to_video" {
		if len(videos) > 0 || len(audios) > 0 {
			return fmt.Errorf("image_to_video only accepts image frames")
		}
		if hasFrames && len(images) > 0 {
			return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
		}
		if len(images) > 0 {
			if len(images) > 2 {
				return fmt.Errorf("image_to_video accepts at most two keyframes")
			}
			firstFrame = images[0]
			if len(images) == 2 {
				endFrame = images[1]
			}
			images = nil
			hasFrames = true
			hasRefs = false
		}
		if firstFrame == "" {
			return fmt.Errorf("MAGI-2 image-to-video requires a first frame image")
		}
		p.Mode = modeImageToVideo
		p.FirstFrame = firstFrame
		p.EndFrame = endFrame
		return nil
	}

	if hasFrames && hasRefs {
		return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
	}
	if hasFrames {
		if operation == "reference_to_video" || operation == "audio_to_video" {
			return fmt.Errorf("first/last frame content cannot be mixed with reference media content")
		}
		if firstFrame == "" {
			return fmt.Errorf("MAGI-2 image-to-video requires a first frame image")
		}
		p.Mode = modeImageToVideo
		p.FirstFrame = firstFrame
		p.EndFrame = endFrame
		return nil
	}

	if hasRefs || operation == "reference_to_video" || operation == "audio_to_video" {
		if operation == "audio_to_video" && len(audios) == 0 {
			return fmt.Errorf("audio_to_video requires at least one audio reference")
		}
		if len(images) == 0 && len(videos) == 0 && len(audios) == 0 {
			return fmt.Errorf("reference_to_video requires at least one image, video, or audio reference")
		}
		p.Mode = modeReferenceToVideo
		p.ImageURLs = images
		p.VideoURLs = videos
		p.AudioURLs = audios
		return nil
	}

	if hasImagesArr || hasVideosArr || hasAudiosArr {
		return fmt.Errorf("reference_to_video requires at least one image, video, or audio reference")
	}

	p.Mode = modeTextToVideo
	return nil
}

func validateMediaLimitsAndDurations(c *gin.Context, p *submitPlan, spec ratio_setting.VideoModelSpec) error {
	maxImages := min(MaxImages, spec.Images.Max)
	maxVideos := min(MaxVideos, spec.Videos.Max)
	maxAudios := min(MaxAudios, spec.Audios.Max)
	maxImageBytes := minPositive(MaxImageBytes, spec.Images.MaxBytes)
	maxVideoBytes := minPositive(MaxVideoBytes, spec.Videos.MaxBytes)
	maxAudioBytes := minPositive(MaxAudioBytes, spec.Audios.MaxBytes)
	maxVideoTotal := minPositiveFloat(MaxMediaTotalDurationSeconds, spec.Videos.MaxTotalSeconds)
	maxAudioTotal := minPositiveFloat(MaxMediaTotalDurationSeconds, spec.Audios.MaxTotalSeconds)

	if p.Mode == modeImageToVideo {
		if maxImages < 1 {
			return fmt.Errorf("reference images are not supported by this model")
		}
		if err := validateMediaInputURL(p.FirstFrame, "image", maxImageBytes); err != nil {
			return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: 1, Role: "first_frame", Err: err}
		}
		if p.EndFrame != "" {
			if maxImages < 2 {
				return fmt.Errorf("too many keyframes for this model")
			}
			if err := validateMediaInputURL(p.EndFrame, "image", maxImageBytes); err != nil {
				return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: 2, Role: "last_frame", Err: err}
			}
		}
		return nil
	}

	if p.Mode != modeReferenceToVideo {
		return nil
	}

	if len(p.ImageURLs) > maxImages {
		if maxImages <= 0 {
			return fmt.Errorf("reference images are not supported by this model")
		}
		return fmt.Errorf("too many reference images: got %d, maximum is %d", len(p.ImageURLs), maxImages)
	}
	if len(p.VideoURLs) > maxVideos {
		if maxVideos <= 0 {
			return fmt.Errorf("reference videos are not supported by this model")
		}
		return fmt.Errorf("too many reference videos: got %d, maximum is %d", len(p.VideoURLs), maxVideos)
	}
	if len(p.AudioURLs) > maxAudios {
		if maxAudios <= 0 {
			return fmt.Errorf("reference audios are not supported by this model")
		}
		return fmt.Errorf("too many reference audios: got %d, maximum is %d", len(p.AudioURLs), maxAudios)
	}
	if len(p.AudioURLs) > 0 && len(p.ImageURLs) == 0 && len(p.VideoURLs) == 0 && !spec.AudioOnly {
		return fmt.Errorf("reference audio requires an image or video")
	}

	for idx, u := range p.ImageURLs {
		if err := validateMediaInputURL(u, "image", maxImageBytes); err != nil {
			return &relaycommon.ReferenceAssetPrepError{Kind: "image", Ordinal: idx + 1, Role: "reference_image", Err: err}
		}
	}

	if len(p.VideoURLs) > 0 {
		videoCache, _ := c.Get(higgsfieldVideosContextKey)
		videos, _ := videoCache.(map[string]service.ReferenceVideoMetadata)
		if videos == nil {
			videos = map[string]service.ReferenceVideoMetadata{}
			c.Set(higgsfieldVideosContextKey, videos)
		}
		reqCtx := context.Background()
		if c != nil && c.Request != nil {
			reqCtx = c.Request.Context()
		}
		totalVideoSec := 0.0
		for idx, u := range p.VideoURLs {
			if err := validateMediaInputURL(u, "video", maxVideoBytes); err != nil {
				return &relaycommon.ReferenceAssetPrepError{Kind: "video", Ordinal: idx + 1, Role: "reference_video", Err: err}
			}
			v, ok := videos[u]
			if !ok {
				var err error
				if c != nil && c.GetString(service.MediaTaskTypeContextKey) == "video" && !strings.HasPrefix(u, "data:") {
					v, err = higgsfieldLoadManagedVideoMetadata(reqCtx, u)
				} else {
					v, err = higgsfieldLoadVideoMetadata(reqCtx, u)
				}
				if err != nil {
					return &relaycommon.ReferenceAssetPrepError{Kind: "video", Ordinal: idx + 1, Role: "reference_video", Err: err}
				}
				videos[u] = v
			}
			if v.DurationSeconds < MinMediaDurationSeconds || v.DurationSeconds > MaxMediaDurationSeconds {
				return &relaycommon.ReferenceAssetPrepError{
					Kind: "video", Ordinal: idx + 1, Role: "reference_video",
					Err: fmt.Errorf("duration must be between %.0fs and %.0fs", MinMediaDurationSeconds, MaxMediaDurationSeconds),
				}
			}
			if v.SizeBytes > int64(maxVideoBytes) {
				return &relaycommon.ReferenceAssetPrepError{
					Kind: "video", Ordinal: idx + 1, Role: "reference_video",
					Err: fmt.Errorf("reference video exceeds %d MB size limit", maxVideoBytes/(1024*1024)),
				}
			}
			totalVideoSec += v.DurationSeconds
		}
		if totalVideoSec > maxVideoTotal {
			return fmt.Errorf("reference videos total duration must be at most %.0f seconds", maxVideoTotal)
		}
	}

	if len(p.AudioURLs) > 0 {
		audioCache, _ := c.Get(higgsfieldAudiosContextKey)
		audios, _ := audioCache.(map[string]service.ReferenceAudio)
		if audios == nil {
			audios = map[string]service.ReferenceAudio{}
			c.Set(higgsfieldAudiosContextKey, audios)
		}
		reqCtx := context.Background()
		if c != nil && c.Request != nil {
			reqCtx = c.Request.Context()
		}
		totalAudioSec := 0.0
		for idx, u := range p.AudioURLs {
			if err := validateMediaInputURL(u, "audio", maxAudioBytes); err != nil {
				return &relaycommon.ReferenceAssetPrepError{Kind: "audio", Ordinal: idx + 1, Role: "reference_audio", Err: err}
			}
			a, ok := audios[u]
			if !ok {
				var err error
				if c != nil && c.GetString(service.MediaTaskTypeContextKey) == "video" && !strings.HasPrefix(u, "data:") {
					a, err = service.LoadManagedReferenceAudio(reqCtx, u)
				} else {
					a, err = service.LoadReferenceAudio(reqCtx, u)
				}
				if err != nil {
					return &relaycommon.ReferenceAssetPrepError{Kind: "audio", Ordinal: idx + 1, Role: "reference_audio", Err: err}
				}
				audios[u] = a
			}
			if a.DurationSeconds < MinMediaDurationSeconds || a.DurationSeconds > MaxMediaDurationSeconds {
				return &relaycommon.ReferenceAssetPrepError{
					Kind: "audio", Ordinal: idx + 1, Role: "reference_audio",
					Err: fmt.Errorf("duration must be between %.0fs and %.0fs", MinMediaDurationSeconds, MaxMediaDurationSeconds),
				}
			}
			if a.SizeBytes > int64(maxAudioBytes) {
				return &relaycommon.ReferenceAssetPrepError{
					Kind: "audio", Ordinal: idx + 1, Role: "reference_audio",
					Err: fmt.Errorf("reference audio exceeds %d MB size limit", maxAudioBytes/(1024*1024)),
				}
			}
			totalAudioSec += a.DurationSeconds
		}
		if totalAudioSec > maxAudioTotal {
			return fmt.Errorf("reference audio total duration must be at most %.0f seconds", maxAudioTotal)
		}
	}

	return nil
}

func setFrameURL(dst *string, v any) error {
	s, err := extractMediaString(v)
	if err != nil || s == "" {
		return err
	}
	if *dst != "" && *dst != s {
		return fmt.Errorf("multiple images assigned to one keyframe")
	}
	*dst = s
	return nil
}

func readDirectMediaArray(value func(string) any, keys []string) ([]string, bool, error) {
	seen := false
	var out []string
	for _, key := range keys {
		v := value(key)
		if v == nil {
			continue
		}
		if seen {
			return nil, false, fmt.Errorf("reference aliases cannot be combined")
		}
		seen = true
		items, ok := v.([]any)
		if !ok {
			return nil, false, fmt.Errorf("%s must be an array", key)
		}
		for _, item := range items {
			u, err := extractMediaString(item)
			if err != nil {
				return nil, false, err
			}
			if u == "" {
				return nil, false, fmt.Errorf("reference URL must not be empty")
			}
			out = append(out, u)
		}
	}
	return out, seen, nil
}

func extractMediaString(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	if item, ok := v.(map[string]any); ok {
		return extractMediaString(item["url"])
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("media reference must be a string URL")
	}
	return strings.TrimSpace(s), nil
}

func cutBase64DataURI(raw, kind string) (string, bool) {
	header, encoded, ok := strings.Cut(raw, ",")
	if !ok || !strings.HasPrefix(header, "data:"+kind+"/") || !strings.HasSuffix(header, ";base64") {
		return "", false
	}
	return encoded, true
}

func validateMediaInputURL(raw, kind string, maxBytes int) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fmt.Errorf("media URL must not be empty")
	}
	if strings.HasPrefix(s, "data:") {
		encoded, ok := cutBase64DataURI(s, kind)
		if !ok {
			return fmt.Errorf("unsupported media format: reference %s must be a %s data URI or public HTTPS URL", kind, kind)
		}
		if !service.VideoReferenceStorageReady() {
			return fmt.Errorf("Higgsfield MAGI-2 requires public HTTPS media URLs")
		}
		if maxBytes <= 0 || len(encoded) == 0 || len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) {
			return fmt.Errorf("reference %s exceeds size limit", kind)
		}
		if kind == "video" {
			return nil
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(decoded) == 0 || len(decoded) > maxBytes {
			return fmt.Errorf("invalid reference %s base64 or size", kind)
		}
		return nil
	}
	if len(s) > MaxURLChars {
		return fmt.Errorf("media URL exceeds maximum length of %d characters", MaxURLChars)
	}
	if strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return fmt.Errorf("media URL must not contain whitespace")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("media requires a public HTTPS URL")
	}
	if err := common.ValidateURLWithFetchSetting(s, true, false, false, false, nil, nil, []string{"443"}, true); err != nil {
		return fmt.Errorf("media URL is not public HTTPS: %w", err)
	}
	return nil
}
