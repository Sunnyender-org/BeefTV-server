package common

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// VideoCompatDecorations are request fields callers send because other video
// APIs document them, but that carry no pricing, media or task-shape meaning for
// the models we relay. They are accepted and ignored.
//
// The alternative — refusing anything not in our own vocabulary — turns a
// conventional request into a 400 the caller cannot fix from their side. A
// production probe of one client's vocabulary found 25 such fields rejected on
// sight (response_format, aspect_ratio, style, negative_prompt, guidance_scale,
// num_frames, webhook_url, ...), which is the same defect class as the `n` and
// `response_format` incidents.
//
// This stays a fixed list rather than "ignore every unknown field": a misspelled
// field that *would* have changed the price or the media must still fail loudly
// instead of silently producing a different video.
var videoCompatDecorations = map[string]bool{
	// Fields our own video request schema documents for image-style callers.
	"response_format": true, "user": true, "width": true, "height": true, "fps": true,
	// Conventional quality, style and sampling knobs with no media or price
	// effect on the relayed models.
	"style": true, "quality": true, "quality_level": true,
	"negative": true, "negative_prompt": true,
	"prompt_enhance": true, "enhance_prompt": true, "prompt_extend": true,
	"guidance_scale": true, "cfg_scale": true, "steps": true,
	"batch_size": true, "num_frames": true, "frame_rate": true,
	"motion_strength": true, "loop": true, "public": true,
	// Notification spellings other than the callback_url we honour.
	"callback": true, "webhook_url": true,
}

// IsVideoCompatDecoration reports whether a request field is a recognised
// decoration that the relay accepts and ignores.
func IsVideoCompatDecoration(key string) bool {
	return videoCompatDecorations[strings.TrimSpace(key)]
}

// VideoFieldAliases maps a conventional field name onto the one we model. The
// alias is honoured, not ignored: a caller asking for 16:9 must get 16:9, and a
// value we cannot honour still fails against the model's own capability list.
var videoFieldAliases = map[string]string{
	"aspect_ratio":     "ratio",
	"duration_seconds": "duration",
	"video_urls":       "reference_videos",
	"audio_urls":       "reference_audios",
}

// NormalizeVideoAlias returns the field name the relay models, given whichever
// spelling the caller used.
func NormalizeVideoAlias(key string) string {
	if canonical, ok := videoFieldAliases[strings.TrimSpace(key)]; ok {
		return canonical
	}
	return strings.TrimSpace(key)
}

// FirstVideoField returns the first present value among the modelled field name
// and its accepted aliases, preferring the canonical spelling.
func FirstVideoField(raw, meta map[string]any, key string) (any, bool) {
	if value, ok := firstPresent(raw, meta, key); ok {
		return value, true
	}
	for alias, canonical := range videoFieldAliases {
		if canonical != key {
			continue
		}
		if value, ok := firstPresent(raw, meta, alias); ok {
			return value, true
		}
	}
	return nil, false
}

var standardVideoAspectRatios = []struct {
	label string
	ratio float64
}{
	{"21:9", 21.0 / 9.0},
	{"16:9", 16.0 / 9.0},
	{"3:2", 3.0 / 2.0},
	{"4:3", 4.0 / 3.0},
	{"1:1", 1.0},
	{"3:4", 3.0 / 4.0},
	{"2:3", 2.0 / 3.0},
	{"9:16", 9.0 / 16.0},
	{"9:21", 9.0 / 21.0},
}

// ParsePixelDimensions parses "WxH" (also accepting 'X', '×', or '*') pixel strings.
func ParsePixelDimensions(size string) (int, int, bool) {
	s := strings.TrimSpace(size)
	if s == "" {
		return 0, 0, false
	}
	s = strings.ReplaceAll(s, "×", "x")
	s = strings.ReplaceAll(s, "*", "x")
	s = strings.ToLower(s)
	parts := strings.Split(s, "x")
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// AspectRatioFromVideoSize derives a canonical aspect ratio string (e.g. "9:16")
// from an OpenAI-style video size field carrying either a ratio literal ("9:16")
// or WxH pixel dimensions ("720x1280", "1080x1920", "480x854", "1024x1792").
// Resolution tiers such as "720p" or "1080p" return "".
func AspectRatioFromVideoSize(size string) string {
	s := strings.TrimSpace(size)
	if s == "" {
		return ""
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		if len(parts) != 2 {
			return ""
		}
		w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
			return ""
		}
		return fmt.Sprintf("%d:%d", w, h)
	}
	w, h, ok := ParsePixelDimensions(s)
	if !ok {
		return ""
	}
	actual := float64(w) / float64(h)
	best := ""
	bestDiff := math.MaxFloat64
	for _, candidate := range standardVideoAspectRatios {
		diff := math.Abs(actual-candidate.ratio) / candidate.ratio
		if diff < bestDiff {
			bestDiff = diff
			best = candidate.label
		}
	}
	if bestDiff <= 0.05 {
		return best
	}
	return ""
}
