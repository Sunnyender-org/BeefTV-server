package common

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var (
	taskFailedCodePrefixPattern      = regexp.MustCompile(`(?i)^task\s+failed\s*,\s*code\s*:\s*([a-z0-9_.-]*)\s*,\s*message\s*:\s*`)
	wan3MediaIndexPattern            = regexp.MustCompile(`(?i)\(\s*media\[(\d+)\][^)]*\)`)
	happyWanLeadingMediaIndexPattern = regexp.MustCompile(`(?i)^media\[(\d+)\]\s*:\s*`)
	happyWanInspectMediaIndexPattern = regexp.MustCompile(`(?i)\bunable\s+to\s+inspect\s+media\[(\d+)\]`)
	happyWanMediaDimensionsPattern   = regexp.MustCompile(`(?i)\bmedia\s+dimensions\s+are\s+outside\s+the\s+supported\s+range\b`)
	happyWanAspectRatioPattern       = regexp.MustCompile(`(?i)\bmedia\s+aspect\s+ratio\s+exceeds\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?)`)
	happyWanDurationRangePattern        = regexp.MustCompile(`(?i)\b(audio|video)\s+duration\s+must\s+be\s+([0-9]+(?:\.[0-9]+)?)\s+to\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\b`)
	happyWanVideoFPSRangePattern        = regexp.MustCompile(`(?i)\b(?:input\s+)?video\s+(?:average\s+)?fps\s+must\s+be\s+([0-9]+(?:\.[0-9]+)?)\s+to\s+([0-9]+(?:\.[0-9]+)?)\b`)
	wan3TotalAudioDurationAtMostPattern = regexp.MustCompile(`(?i)\btotal\s+audio\s+duration\s+must\s+not\s+exceed\s+([0-9]+(?:\.[0-9]+)?)\s*seconds?\b`)
	happyWanFileTypePattern             = regexp.MustCompile(`(?i)\bcannot\s+determine\s+media\s+file\s+type(?:\s+from\s+file\s+header)?\b`)
	wan3DurationAtMostPattern        = regexp.MustCompile(`(?i)\bduration\s+should\s+be\s+at\s+most\s+([0-9]+(?:\.[0-9]+)?)\s*s\s*,\s*got\s+([0-9]+(?:\.[0-9]+)?)\s*s\b`)
	wan3DurationAtLeastPattern       = regexp.MustCompile(`(?i)\bduration\s+should\s+be\s+at\s+least\s+([0-9]+(?:\.[0-9]+)?)\s*s\s*,\s*got\s+([0-9]+(?:\.[0-9]+)?)\s*s\b`)
	wan3DurationBetweenPattern       = regexp.MustCompile(`(?i)\bduration\s+should\s+be\s+between\s+([0-9]+(?:\.[0-9]+)?)\s*s\s+and\s+([0-9]+(?:\.[0-9]+)?)\s*s\s*,\s*got\s+([0-9]+(?:\.[0-9]+)?)\s*s\b`)
	wan3ImageResAtLeastPattern       = regexp.MustCompile(`(?i)\bimage\s+resolution\s+must\s+be\s+at\s+least\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*,\s*got\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\b`)
	wan3ImageResAtMostPattern        = regexp.MustCompile(`(?i)\bimage\s+resolution\s+must\s+be\s+at\s+most\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*,\s*got\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\b`)
	wan3MediaFormatPattern           = regexp.MustCompile(`(?i)\b(image|video|audio)\s+format\s+([a-z0-9_+-]+)\s+is\s+not\s+supported\b`)

	seedreamPixelAtMostPattern        = regexp.MustCompile(`(?i)expected\s+the\s+pixel\s+to\s+be\s+at\s+most\s+(\d{1,12})\s*px\s*,\s*but\s+received\s+a\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*px\s+image`)
	seedreamPixelAtLeastPattern       = regexp.MustCompile(`(?i)expected\s+the\s+pixel\s+to\s+be\s+at\s+least\s+(\d{1,12})\s*px\s*,\s*but\s+received\s+a\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*px\s+image`)
	arkImageDimAtMostPattern          = regexp.MustCompile(`(?i)expected\s+the\s+(width|height)\s+to\s+be\s+at\s+most\s+(\d{1,6})\s*px\s*,\s*but\s+received\s+a\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*px\s+image`)
	arkImageDimAtLeastPattern         = regexp.MustCompile(`(?i)expected\s+the\s+(width|height)\s+to\s+be\s+at\s+least\s+(\d{1,6})\s*px\s*,\s*but\s+received\s+a\s+(\d{1,6})\s*[x×]\s*(\d{1,6})\s*px\s+image`)
	arkImageAspectRatioBetweenPattern = regexp.MustCompile(`(?i)expected\s+the\s+aspect\s+ratio\s+to\s+be\s+between\s+([0-9]+(?:\.[0-9]+)?)\s+and\s+([0-9]+(?:\.[0-9]+)?)\s*,\s*but\s+received\s+image\s+with\s+aspect\s+ratio\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	seedreamImageSizeLimitPattern     = regexp.MustCompile(`(?i)size\s+of\s+the\s+input\s+image\s*\(([0-9]{1,6}(?:\.[0-9]{1,3})?\s*(?:[KMGT]i?B|B|bytes?))\)\s+exceeds\s+the\s+limit\s*\(([0-9]{1,6}(?:\.[0-9]{1,3})?\s*(?:[KMGT]i?B|B|bytes?))\)`)
	downloadHTTP5xxPattern            = regexp.MustCompile(`(?i)error\s+while\s+downloading\b[^\n]*?\bstatus\s+code\s*:\s*(5\d{2})\b`)
	zhImageSlotAnchorPattern          = regexp.MustCompile(`^第\s*(\d+)\s*张参考图（@图片\d+）`)
	enImageSlotAnchorPattern          = regexp.MustCompile(`(?i)^Reference\s+image\s+#(\d+)\s*\(@image\d+\)`)
	maskSlotAnchorPattern             = regexp.MustCompile(`(?i)^(?:遮罩图（mask）|Mask\s+image\b)`)

	localWan3DurationPattern       = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?wan3\.0-video\s+duration\s+must\s+be\s+between\s+(\d+)\s+and\s+(\d+)\s+seconds\b`)
	localWan3TooManyPattern        = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?too\s+many\s+wan\s*3\s+([a-z_]+)\s+items\b`)
	localHappyWanDurationPattern   = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?happywan\s+duration\s+must\s+be\s+-1\s+or\s+between\s+(\d+)\s+and\s+(\d+)\s+seconds\b`)
	localHappyWanTooManyPattern    = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?too\s+many\s+happywan\s+([a-z_]+)\s+items\b`)
	localOwnedRefVideoLimitPattern = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+video\s+exceeds\s+(\d+)\s+mib\s+limit\b`)
	localCatalogDurationPattern    = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?duration\s+must\s+be\s+between\s+(\d+)\s+and\s+(\d+)\s+seconds\b`)
	localRefAudioDurationPattern   = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+audio\s+(\d+)\s+is\s+([0-9]+(?:\.[0-9]+)?)\s+seconds;\s+use\s+audio\s+between\s+([0-9]+(?:\.[0-9]+)?)\s+and\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\b`)
	localRefAudioBytesPattern         = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+audio\s+(\d+)\s+exceeds\s+the\s+model's\s+(\d+)\s+byte\s+limit\b`)
	localUnsupportedVideoParamPattern = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?unsupported\s+video\s+parameter\s+([a-z][a-z0-9_.-]{1,63})\b`)
	knownCrossModelVideoParamLabelsZh = map[string]string{
		"prompt_expansion_mode": "提示词增强",
		"damage_level":          "画面风格强度",
		"enable_safety_checker": "安全审核开关",
		"middle_frame_time":     "中间帧时间",
		"scene_preset":          "场景预设",
		"dynamic_range":         "HDR 动态范围",
	}
	localRefAudioTotalPattern      = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+audio\s+is\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\s+in\s+total;\s+this\s+model\s+accepts\s+at\s+most\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\s+of\s+reference\s+audio\b`)
	localFalDurationRangePattern   = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?duration\s+is\s+outside\s+the\s+model's\s+configured(?:\s+whole-second)?\s+range(?:\s*\(([0-9]+(?:\.[0-9]+)?)[–-]([0-9]+(?:\.[0-9]+)?)s(?:,\s*whole\s+seconds)?\))?`)
	localFalRefDurPattern          = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+(video|audio)\s+#?(\d+)\s+duration\s+is\s+([0-9]+(?:\.[0-9]+)?)s;\s+must\s+be\s+between\s+([0-9]+(?:\.[0-9]+)?)\s+and\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\b`)
	localFalRefSizePattern         = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+(video|audio)\s+#?(\d+)\s+exceeds\s+the\s+size\s+limit(?:\s*\(max\s+([0-9]+(?:\.[0-9]+)?)\s*MB\))?`)
	localFalRefUnreadablePattern   = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+(video|audio)\s+#?(\d+)\s+cannot\s+be\s+read\b`)
	localFalRefTotalPattern        = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?reference\s+(videos|audio|audios)\s+must\s+total\s+at\s+most\s+([0-9]+(?:\.[0-9]+)?)\s+seconds\b`)
	localFalUnsupportedKeyPattern  = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?([a-z0-9_]+)\s+is\s+not\s+supported\s+by\s+(?:fal\s+H3|H3\s+Styles)\b`)
	localMusicLyricsLimitPattern   = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?music\s+input\s+must\s+not\s+exceed\s+(\d+)\s+characters;\s+lyrics\s+must\s+not\s+exceed\s+(\d+)\s+characters\b`)
	localSeedanceUnsupportedField  = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?(seed|camera_fixed|frames|draft|service_tier)\s+is\s+not\s+supported\b`)
	localSeedanceToolsUnsupported  = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?tools\s+is\s+not\s+supported\.?$`)
	localPriorityRangePattern      = regexp.MustCompile(`(?i)^(?:status_code=\d+,\s*)?priority\s+must\s+be\s+between\s+(\d+)\s+and\s+(\d+)\b`)

	h3GatewayUpstreamHTTPPattern = regexp.MustCompile(`(?is)^upstream\s+http\s+error\s*\(\s*http\s+(\d{3})\s*\)\s*:\s*(.+)$`)
	h3RefImageRatioRangePattern  = regexp.MustCompile(`(?i)\breference\s+image\s+ratio\s+must\s+be\s+within\s+the\s+inclusive\s+range\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?)\s+to\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?)(?:,\s*got\s+(\d{1,6})\s*[x×]\s*(\d{1,6}))?`)
	h3AdaptShapeRatioPattern     = regexp.MustCompile(`(?i)\badapt_shape_v1\s+ratio\s+must\s+be\s+within\s+the\s+inclusive\s+range\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?)\s+to\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?)(?:,\s*got\s+([0-9]+(?:\.[0-9]+)?(?::[0-9]+(?:\.[0-9]+)?)?))?`)
	h3AudioDurationRangePattern  = regexp.MustCompile(`(?i)\baudio\s+reference\s+duration\s+must\s+be\s+in\s*\[\s*([0-9]+(?:\.[0-9]+)?)\s*,\s*([0-9]+(?:\.[0-9]+)?)\s*\]\s*seconds(?:,\s*got\s+([0-9]+(?:\.[0-9]+)?))?`)
	h3StartTimeExceedsPattern    = regexp.MustCompile(`(?i)\bstart_time_seconds\s+must\s+be\s+less\s+than\s+the\s+(video|soundtrack)\s+duration\s+([0-9]+(?:\.[0-9]+)?)(?:,\s*got\s+([0-9]+(?:\.[0-9]+)?))?`)
	h3GatewayRefDL4xxPattern     = regexp.MustCompile(`(?i)^failed\s+to\s+download\s+reference\s+(image|video|audio)\s*\(\s*http\s+(4\d{2})\s*\)`)
	h3GatewayRefDL5xxPattern     = regexp.MustCompile(`(?i)^failed\s+to\s+download\s+reference\s+(image|video|audio)\s*\(\s*http\s+(5\d{2})\s*\)`)
	h3GatewayRefSizeLimitPattern = regexp.MustCompile(`(?i)^(?:inline|reference)\s+(image|video|audio)\s+exceeds\s+max_input_bytes\s*\(\s*(\d+)\s*\)`)
	h3GatewayRefEmptyPattern     = regexp.MustCompile(`(?i)^empty\s+(?:inline|reference)\s+(image|video|audio)\b`)
)

// formatCompactSeconds renders a floating-point duration string cleanly for
// user copy without ever rounding a non-integer boundary value onto an integer
// limit (e.g. "16.747" -> "16.7", "0.966667" -> "0.97", "0.998" -> "0.998",
// "15.04" -> "15.04", "19.0" -> "19").
func formatCompactSeconds(raw string) string {
	trimmed := strings.TrimSpace(raw)
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 86400 {
		return trimmed
	}
	roundedInt := math.Round(v)
	if math.Abs(v-roundedInt) < 1e-6 {
		return strconv.FormatInt(int64(roundedInt), 10)
	}
	if v < 1 {
		s := fmt.Sprintf("%.2f", v)
		if parsed, parseErr := strconv.ParseFloat(s, 64); parseErr == nil && math.Abs(parsed-roundedInt) < 1e-6 {
			s = fmt.Sprintf("%.3f", v)
		}
		s = strings.TrimRight(s, "0")
		return strings.TrimRight(s, ".")
	}
	s := fmt.Sprintf("%.1f", v)
	if parsed, parseErr := strconv.ParseFloat(s, 64); parseErr == nil && math.Abs(parsed-roundedInt) < 1e-6 {
		s = fmt.Sprintf("%.2f", v)
		if parsed2, parseErr2 := strconv.ParseFloat(s, 64); parseErr2 == nil && math.Abs(parsed2-roundedInt) < 1e-6 {
			s = fmt.Sprintf("%.3f", v)
		}
	}
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func resolveAnchoredSlotLabel(trimmed string, zh bool) string {
	if maskSlotAnchorPattern.MatchString(trimmed) {
		if zh {
			return "遮罩图（mask）"
		}
		return "Mask image"
	}
	if m := zhImageSlotAnchorPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		if ord := atoiPositive(m[1]); ord > 0 {
			return ReferenceAssetSlotLabel("image", ord, zh)
		}
	}
	if m := enImageSlotAnchorPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		if ord := atoiPositive(m[1]); ord > 0 {
			return ReferenceAssetSlotLabel("image", ord, zh)
		}
	}
	return ""
}

func formatPixelBoundLabel(rawPixels string, zh bool) string {
	n, err := strconv.ParseInt(strings.TrimSpace(rawPixels), 10, 64)
	if err != nil || n <= 0 {
		return rawPixels + " px"
	}
	side := int64(math.Round(math.Sqrt(float64(n))))
	isSquare := side*side == n
	if zh {
		if n >= 10000 && n%10000 == 0 {
			if isSquare {
				return fmt.Sprintf("%d 万像素（约 %d×%d）", n/10000, side, side)
			}
			return fmt.Sprintf("%d 万像素", n/10000)
		}
		if isSquare {
			return fmt.Sprintf("%d 像素（约 %d×%d）", n, side, side)
		}
		return fmt.Sprintf("%d 像素", n)
	}
	if isSquare {
		return fmt.Sprintf("%d px (~%dx%d)", n, side, side)
	}
	return fmt.Sprintf("%d px", n)
}

func extractWan3MediaIndex(msg string) int {
	m := wan3MediaIndexPattern.FindStringSubmatch(msg)
	if len(m) != 2 {
		return 0
	}
	idx, err := strconv.Atoi(m[1])
	if err != nil || idx <= 0 {
		return 0
	}
	return idx
}

// extractHappyWanMediaOneBased extracts a 0-based HappyWan media index from
// messages like "media[4]: Media dimensions are outside the supported range" or
// "Unable to inspect media[0]" and converts it to a 1-based slot position for
// ResolveMediaSlotLabel.
func extractHappyWanMediaOneBased(msg string) (oneBased int, body string, matched bool) {
	if loc := happyWanLeadingMediaIndexPattern.FindStringSubmatchIndex(msg); len(loc) == 4 {
		idx, err := strconv.Atoi(msg[loc[2]:loc[3]])
		if err == nil && idx >= 0 && idx < 1000 {
			return idx + 1, strings.TrimSpace(msg[loc[1]:]), true
		}
	}
	if m := happyWanInspectMediaIndexPattern.FindStringSubmatch(msg); len(m) == 2 {
		idx, err := strconv.Atoi(m[1])
		if err == nil && idx >= 0 && idx < 1000 {
			return idx + 1, msg, true
		}
	}
	return 0, msg, false
}

func resolvedMediaSlotKind(mediaKinds []string, mixedOneBased int) string {
	if mixedOneBased <= 0 || mixedOneBased > len(mediaKinds) {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(mediaKinds[mixedOneBased-1])) {
	case "image", "reference_image", "first_frame", "last_frame":
		return "image"
	case "video", "reference_video":
		return "video"
	case "audio", "reference_audio":
		return "audio"
	default:
		return ""
	}
}

// ResolveMediaSlotLabel maps a 1-based mixed input.media index (such as
// Wan 3.0's media[2]) to the exact per-kind reference slot label using
// mediaKinds recorded at submission time. When mediaKinds is absent (historical
// tasks), it never guesses a wrong @图片N/@视频N/@音频N mention.
func ResolveMediaSlotLabel(mediaKinds []string, mixedOneBased int, hintKind string, zh bool) string {
	if mixedOneBased > 0 && mixedOneBased <= len(mediaKinds) {
		rawKind := strings.ToLower(strings.TrimSpace(mediaKinds[mixedOneBased-1]))
		switch rawKind {
		case "first_frame":
			if zh {
				return "首帧参考图"
			}
			return "First frame image"
		case "last_frame":
			if zh {
				return "尾帧参考图"
			}
			return "Last frame image"
		case "image", "reference_image":
			ordinal := 0
			for i := 0; i < mixedOneBased; i++ {
				k := strings.ToLower(strings.TrimSpace(mediaKinds[i]))
				if k == "image" || k == "reference_image" {
					ordinal++
				}
			}
			return ReferenceAssetSlotLabel("image", ordinal, zh)
		case "video", "reference_video":
			ordinal := 0
			for i := 0; i < mixedOneBased; i++ {
				k := strings.ToLower(strings.TrimSpace(mediaKinds[i]))
				if k == "video" || k == "reference_video" {
					ordinal++
				}
			}
			return ReferenceAssetSlotLabel("video", ordinal, zh)
		case "audio", "reference_audio":
			ordinal := 0
			for i := 0; i < mixedOneBased; i++ {
				k := strings.ToLower(strings.TrimSpace(mediaKinds[i]))
				if k == "audio" || k == "reference_audio" {
					ordinal++
				}
			}
			return ReferenceAssetSlotLabel("audio", ordinal, zh)
		}
	}

	switch strings.ToLower(strings.TrimSpace(hintKind)) {
	case "image":
		if mixedOneBased == 1 {
			return ReferenceAssetSlotLabel("image", 1, zh)
		}
		if mixedOneBased > 1 {
			if zh {
				return fmt.Sprintf("参考图（第 %d 个参考素材）", mixedOneBased)
			}
			return fmt.Sprintf("Reference image (media #%d)", mixedOneBased)
		}
		if zh {
			return "参考图"
		}
		return "Reference image"
	case "video":
		if mixedOneBased > 0 {
			if zh {
				return fmt.Sprintf("参考视频（第 %d 个参考素材）", mixedOneBased)
			}
			return fmt.Sprintf("Reference video (media #%d)", mixedOneBased)
		}
		if zh {
			return "参考视频"
		}
		return "Reference video"
	case "audio":
		if mixedOneBased > 0 {
			if zh {
				return fmt.Sprintf("参考音频（第 %d 个参考素材）", mixedOneBased)
			}
			return fmt.Sprintf("Reference audio (media #%d)", mixedOneBased)
		}
		if zh {
			return "参考音频"
		}
		return "Reference audio"
	case "media":
		if mixedOneBased > 0 {
			if zh {
				return fmt.Sprintf("第 %d 个参考素材", mixedOneBased)
			}
			return fmt.Sprintf("Reference media #%d", mixedOneBased)
		}
		if zh {
			return "参考素材"
		}
		return "Reference media"
	default:
		if mixedOneBased > 0 {
			if zh {
				return fmt.Sprintf("第 %d 个参考素材（视频或音频）", mixedOneBased)
			}
			return fmt.Sprintf("Reference media #%d (video or audio)", mixedOneBased)
		}
		if zh {
			return "参考素材"
		}
		return "Reference media"
	}
}

func stripTaskFailureWrappers(raw string) (msg, capturedCode string, hadWrapper bool) {
	msg = strings.TrimSpace(raw)
	if m := taskFailedCodePrefixPattern.FindStringSubmatchIndex(msg); m != nil {
		capturedCode = strings.TrimSpace(msg[m[2]:m[3]])
		msg = strings.TrimSpace(msg[m[1]:])
		hadWrapper = true
	}
	if taskFailedStatusPrefixPattern.MatchString(msg) {
		msg = strings.TrimSpace(taskFailedStatusPrefixPattern.ReplaceAllString(msg, ""))
		hadWrapper = true
	}
	return msg, capturedCode, hadWrapper
}

// NormalizeWan3MediaError translates Wan 3.0 (Ali DashScope & Tencent VOD) and
// HappyWan (Ali DashScope) reference media constraint errors into actionable
// zh/en copy, using mediaKinds when available to identify the exact
// @图片N / @视频N / @音频N slot.
func NormalizeWan3MediaError(raw, code string, mediaKinds []string, zh bool) (string, string, bool) {
	msg, _, _ := stripTaskFailureWrappers(raw)
	if msg == "" {
		return "", "", false
	}
	mediaIdx := extractWan3MediaIndex(msg)

	if m := wan3DurationAtMostPattern.FindStringSubmatch(msg); len(m) == 3 {
		maxSec := formatCompactSeconds(m[1])
		gotSec := formatCompactSeconds(m[2])
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "", zh)
		if zh {
			return fmt.Sprintf("%s时长超出上限（当前约 %s 秒，上限 %s 秒），本次未扣费，请裁剪到 %s 秒以内后重试", subject, gotSec, maxSec, maxSec), "InvalidParameter", true
		}
		return fmt.Sprintf("%s duration exceeds the limit (current %ss, max %ss); no charge was incurred, please trim to at most %ss and retry", subject, gotSec, maxSec, maxSec), "InvalidParameter", true
	}

	if m := wan3DurationAtLeastPattern.FindStringSubmatch(msg); len(m) == 3 {
		minSec := formatCompactSeconds(m[1])
		gotSec := formatCompactSeconds(m[2])
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "", zh)
		if zh {
			return fmt.Sprintf("%s时长过短（当前约 %s 秒，至少需要 %s 秒），本次未扣费，请更换或延长至 %s 秒以上后重试", subject, gotSec, minSec, minSec), "InvalidParameter", true
		}
		return fmt.Sprintf("%s duration is too short (current %ss, min %ss); no charge was incurred, please use at least %ss and retry", subject, gotSec, minSec, minSec), "InvalidParameter", true
	}

	if m := wan3DurationBetweenPattern.FindStringSubmatch(msg); len(m) == 4 {
		minSec := formatCompactSeconds(m[1])
		maxSec := formatCompactSeconds(m[2])
		gotSec := formatCompactSeconds(m[3])
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "", zh)
		if zh {
			return fmt.Sprintf("%s时长不符合要求（当前约 %s 秒，需在 %s–%s 秒之间），本次未扣费，请裁剪或更换后重试", subject, gotSec, minSec, maxSec), "InvalidParameter", true
		}
		return fmt.Sprintf("%s duration is outside the allowed range (current %ss, required %s–%ss); no charge was incurred, please adjust and retry", subject, gotSec, minSec, maxSec), "InvalidParameter", true
	}

	if m := wan3TotalAudioDurationAtMostPattern.FindStringSubmatch(msg); len(m) == 2 {
		maxSec := formatCompactSeconds(m[1])
		if zh {
			return fmt.Sprintf("参考音频总时长超出上限（最多 %s 秒），本次未扣费，请裁剪或减少参考音频后重试", maxSec), "InvalidParameter", true
		}
		return fmt.Sprintf("Total reference audio duration exceeds the limit (max %ss); no charge was incurred, please trim or reduce the reference audio and retry", maxSec), "InvalidParameter", true
	}

	if m := wan3ImageResAtLeastPattern.FindStringSubmatch(msg); len(m) == 5 {
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "image", zh)
		if zh {
			return fmt.Sprintf("%s分辨率过低（当前 %s×%s，最低要求 %s×%s），本次未扣费，请更换更高清的图片后重试", subject, m[3], m[4], m[1], m[2]), "invalid_reference_media", true
		}
		return fmt.Sprintf("%s resolution is too low (current %sx%s, min %sx%s); no charge was incurred, please use a higher-resolution image and retry", subject, m[3], m[4], m[1], m[2]), "invalid_reference_media", true
	}

	if m := wan3ImageResAtMostPattern.FindStringSubmatch(msg); len(m) == 5 {
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "image", zh)
		if zh {
			return fmt.Sprintf("%s分辨率超出上限（当前 %s×%s，上限 %s×%s），本次未扣费，请缩小图片尺寸后重试", subject, m[3], m[4], m[1], m[2]), "invalid_reference_media", true
		}
		return fmt.Sprintf("%s resolution exceeds the limit (current %sx%s, max %sx%s); no charge was incurred, please resize the image and retry", subject, m[3], m[4], m[1], m[2]), "invalid_reference_media", true
	}

	if m := wan3MediaFormatPattern.FindStringSubmatch(msg); len(m) == 3 {
		kind := strings.ToLower(m[1])
		fmtName := strings.ToLower(m[2])
		if kind == "image" {
			if len(mediaKinds) > 0 && mediaIdx > 0 {
				subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, "image", zh)
				if zh {
					return fmt.Sprintf("%s格式不受支持（不支持 %s），本次未扣费，请转换为 JPG/PNG/WEBP 后重试", subject, fmtName), "invalid_reference_media", true
				}
				return fmt.Sprintf("%s format (%s) is not supported; no charge was incurred, please convert to JPG/PNG/WEBP and retry", subject, fmtName), "invalid_reference_media", true
			}
			if zh {
				return fmt.Sprintf("参考图片格式不受支持（不支持 %s），本次未扣费，请转换为 JPG/PNG/WEBP 后重试", fmtName), "invalid_reference_media", true
			}
			return fmt.Sprintf("Reference image format (%s) is not supported; no charge was incurred, please convert to JPG/PNG/WEBP and retry", fmtName), "invalid_reference_media", true
		}
		subject := ResolveMediaSlotLabel(mediaKinds, mediaIdx, kind, zh)
		if kind == "audio" {
			if zh {
				return fmt.Sprintf("%s格式不受支持（不支持 %s），本次未扣费，请转换为 MP3/WAV 后重试", subject, fmtName), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s format (%s) is not supported; no charge was incurred, please convert to MP3/WAV and retry", subject, fmtName), "invalid_reference_media", true
		}
		if zh {
			return fmt.Sprintf("%s格式不受支持（不支持 %s），本次未扣费，请转换为 MP4 后重试", subject, fmtName), "invalid_reference_media", true
		}
		return fmt.Sprintf("%s format (%s) is not supported; no charge was incurred, please convert to MP4 and retry", subject, fmtName), "invalid_reference_media", true
	}

	// HappyWan (Ali DashScope) 0-based media[N]: / Unable to inspect media[N] errors.
	hwOneBased, hwBody, hwMatched := extractHappyWanMediaOneBased(msg)
	hwKind := resolvedMediaSlotKind(mediaKinds, hwOneBased)

	if hwMatched && happyWanMediaDimensionsPattern.MatchString(hwBody) {
		subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, "media", zh)
		switch hwKind {
		case "image":
			if zh {
				return fmt.Sprintf("%s尺寸超出模型支持范围（单边像素需在 240–8000 之间，且长宽比不超过 8:1），本次未扣费，请调整该图片分辨率或裁切比例后重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s pixel dimensions are out of range (each side must be 240–8000 px with aspect ratio <= 8:1); no charge was incurred, please resize or crop the image and retry", subject), "invalid_reference_media", true
		case "video":
			if zh {
				return fmt.Sprintf("%s画面尺寸超出模型支持范围（单边像素需在 240–4096 之间，且长宽比不超过 8:1），本次未扣费，请调整该视频分辨率或裁切比例后重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s video frame dimensions are out of range (each side must be 240–4096 px with aspect ratio <= 8:1); no charge was incurred, please resize or crop the video and retry", subject), "invalid_reference_media", true
		default:
			if zh {
				return fmt.Sprintf("%s尺寸超出模型支持范围（图片单边需 240–8000 像素、视频单边需 240–4096 像素，且长宽比不超过 8:1），本次未扣费，请调整该素材分辨率或比例后重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s pixel dimensions are out of range (images: 240–8000 px per side, videos: 240–4096 px per side, aspect ratio <= 8:1); no charge was incurred, please resize or crop the media and retry", subject), "invalid_reference_media", true
		}
	}

	if m := happyWanAspectRatioPattern.FindStringSubmatch(hwBody); len(m) == 2 {
		subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, "media", zh)
		if zh {
			return fmt.Sprintf("%s长宽比超出上限（最大支持 %s），本次未扣费，请裁切或调整该素材比例后重试", subject, m[1]), "invalid_reference_media", true
		}
		return fmt.Sprintf("%s aspect ratio is beyond the %s limit; no charge was incurred, please crop or resize the media and retry", subject, m[1]), "invalid_reference_media", true
	}

	if hwMatched {
		if m := happyWanDurationRangePattern.FindStringSubmatch(hwBody); len(m) == 4 {
			hintKind := strings.ToLower(m[1])
			minSec := formatCompactSeconds(m[2])
			maxSec := formatCompactSeconds(m[3])
			subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, hintKind, zh)
			if zh {
				return fmt.Sprintf("%s时长不符合要求（需在 %s–%s 秒之间），本次未扣费，请裁剪或更换该素材后重试", subject, minSec, maxSec), "InvalidParameter", true
			}
			return fmt.Sprintf("%s duration must stay within %s–%s seconds; no charge was incurred, please trim or replace it and retry", subject, minSec, maxSec), "InvalidParameter", true
		}
	}

	if m := happyWanVideoFPSRangePattern.FindStringSubmatch(hwBody); len(m) == 3 {
		minFPS := formatCompactSeconds(m[1])
		maxFPS := formatCompactSeconds(m[2])
		subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, "video", zh)
		if zh {
			return fmt.Sprintf("%s帧率不符合模型要求（需在 %s–%s fps 之间），本次未扣费，请转换该视频帧率后重试", subject, minFPS, maxFPS), "invalid_reference_media", true
		}
		return fmt.Sprintf("%s frame rate is outside the supported range (must be %s–%s fps); no charge was incurred, please convert the video frame rate and retry", subject, minFPS, maxFPS), "invalid_reference_media", true
	}

	if happyWanFileTypePattern.MatchString(hwBody) {
		subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, "media", zh)
		switch hwKind {
		case "image":
			if zh {
				return fmt.Sprintf("%s文件格式无法识别或不受支持，本次未扣费，请转换为 JPG/PNG/WEBP 后重新上传重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s file format is unreadable or unsupported; no charge was incurred, please convert it to JPG/PNG/WEBP and retry", subject), "invalid_reference_media", true
		case "video":
			if zh {
				return fmt.Sprintf("%s文件格式无法识别或不受支持，本次未扣费，请转换为 MP4/MOV 后重新上传重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s file format is unreadable or unsupported; no charge was incurred, please convert it to MP4/MOV and retry", subject), "invalid_reference_media", true
		case "audio":
			if zh {
				return fmt.Sprintf("%s文件格式无法识别或不受支持，本次未扣费，请转换为 MP3/WAV 后重新上传重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s file format is unreadable or unsupported; no charge was incurred, please convert it to MP3/WAV and retry", subject), "invalid_reference_media", true
		default:
			if zh {
				return fmt.Sprintf("%s文件格式无法识别或不受支持，本次未扣费，请转换为常见格式（图片 JPG/PNG/WEBP、视频 MP4/MOV、音频 MP3/WAV）后重新上传重试", subject), "invalid_reference_media", true
			}
			return fmt.Sprintf("%s file format is unreadable or unsupported; no charge was incurred, please convert it to a supported format (JPG/PNG/WEBP, MP4/MOV, or MP3/WAV) and retry", subject), "invalid_reference_media", true
		}
	}

	if happyWanInspectMediaIndexPattern.MatchString(msg) {
		subject := ResolveMediaSlotLabel(mediaKinds, hwOneBased, "media", zh)
		if zh {
			return fmt.Sprintf("%s无法读取或链接已失效，本次未扣费，请检查素材并重新上传后重试", subject), "media_download_failed", true
		}
		return fmt.Sprintf("%s could not be read by upstream or its link expired; no charge was incurred, please re-upload the media and retry", subject), "media_download_failed", true
	}

	return "", "", false
}

// NormalizeImageConstraintUpstreamError translates Seedream, HY Image, and
// other image-provider parameter/moderation rejections into actionable copy
// regardless of whether the upstream echoed a URL or matched a single slot.
func NormalizeImageConstraintUpstreamError(raw, code, slotLabel string, zh bool) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	if slotLabel == "" {
		slotLabel = resolveAnchoredSlotLabel(trimmed, zh)
	}
	subject := slotLabel
	if subject == "" {
		if zh {
			subject = "参考图"
		} else {
			subject = "Reference image"
		}
	}
	lower := strings.ToLower(trimmed)

	if m := seedreamPixelAtMostPattern.FindStringSubmatch(trimmed); len(m) == 4 {
		bound := formatPixelBoundLabel(m[1], zh)
		if zh {
			return fmt.Sprintf("%s总像素过高（当前 %s×%s，超过上限 %s），本次未扣费，请缩小图片分辨率后重试", subject, m[2], m[3], bound), "InvalidParameter", true
		}
		return fmt.Sprintf("%s has too many pixels (current %sx%s, max %s); no charge was incurred, please resize and retry", subject, m[2], m[3], bound), "InvalidParameter", true
	}

	if m := seedreamPixelAtLeastPattern.FindStringSubmatch(trimmed); len(m) == 4 {
		bound := formatPixelBoundLabel(m[1], zh)
		if zh {
			return fmt.Sprintf("%s分辨率过低（当前 %s×%s，低于最低要求 %s），本次未扣费，请更换更高清的图片后重试", subject, m[2], m[3], bound), "InvalidParameter", true
		}
		return fmt.Sprintf("%s resolution is too low (current %sx%s, min %s); no charge was incurred, please use a higher-resolution image and retry", subject, m[2], m[3], bound), "InvalidParameter", true
	}

	if m := arkImageDimAtMostPattern.FindStringSubmatch(trimmed); len(m) == 5 {
		dimZh, dimEn := "宽度", "width"
		if strings.EqualFold(m[1], "height") {
			dimZh, dimEn = "高度", "height"
		}
		if zh {
			return fmt.Sprintf("%s%s超出上限（当前 %s×%s 像素，%s最大支持 %s 像素），本次未扣费，请缩小图片尺寸后重试", subject, dimZh, m[3], m[4], dimZh, m[2]), "InvalidParameter", true
		}
		return fmt.Sprintf("%s %s exceeds the limit (current %sx%s px, max %s %s px); no charge was incurred, please resize and retry", subject, dimEn, m[3], m[4], dimEn, m[2]), "InvalidParameter", true
	}

	if m := arkImageDimAtLeastPattern.FindStringSubmatch(trimmed); len(m) == 5 {
		dimZh, dimEn := "宽度", "width"
		if strings.EqualFold(m[1], "height") {
			dimZh, dimEn = "高度", "height"
		}
		if zh {
			return fmt.Sprintf("%s%s过小（当前 %s×%s 像素，%s至少需 %s 像素），本次未扣费，请更换更高分辨率的图片后重试", subject, dimZh, m[3], m[4], dimZh, m[2]), "InvalidParameter", true
		}
		return fmt.Sprintf("%s %s is too small (current %sx%s px, min %s %s px); no charge was incurred, please use a higher-resolution image and retry", subject, dimEn, m[3], m[4], dimEn, m[2]), "InvalidParameter", true
	}

	if m := arkImageAspectRatioBetweenPattern.FindStringSubmatch(trimmed); len(m) == 4 {
		if zh {
			return fmt.Sprintf("%s宽高比不符合要求（当前 %s，需在 %s–%s 之间），本次未扣费，请裁剪或更换该图片后重试", subject, m[3], m[1], m[2]), "InvalidParameter", true
		}
		return fmt.Sprintf("%s aspect ratio (%s) must be between %s and %s; no charge was incurred, please crop or replace it and retry", subject, m[3], m[1], m[2]), "InvalidParameter", true
	}

	if strings.Contains(lower, "transparent background requires a png input with at least one transparent pixel") {
		if zh {
			return "透明背景生成要求 PNG 参考图包含透明区域（当前图片不含透明像素），本次未扣费，请更换带透明通道的 PNG 图片后重试", "InvalidParameter", true
		}
		return "Transparent background requires a PNG reference image with at least one transparent pixel; no charge was incurred, please upload a transparent PNG and retry", "InvalidParameter", true
	}

	if strings.Contains(lower, "transparent background requires a png input") {
		if zh {
			return "透明背景生成仅支持 PNG 格式的参考图（当前图片不是 PNG 文件），本次未扣费，请转换为 PNG 后重试", "InvalidParameter", true
		}
		return "Transparent background requires a PNG reference image; no charge was incurred, please convert the image to PNG and retry", "InvalidParameter", true
	}

	if m := seedreamImageSizeLimitPattern.FindStringSubmatch(trimmed); len(m) == 3 {
		if zh {
			return fmt.Sprintf("%s文件体积过大（当前 %s，超过上限 %s），本次未扣费，请压缩图片后重试", subject, strings.TrimSpace(m[1]), strings.TrimSpace(m[2])), "InvalidParameter", true
		}
		return fmt.Sprintf("%s file size (%s) exceeds the limit (%s); no charge was incurred, please compress the image and retry", subject, strings.TrimSpace(m[1]), strings.TrimSpace(m[2])), "InvalidParameter", true
	}

	if strings.Contains(lower, "could not be processed for layer decomposition") {
		if zh {
			return fmt.Sprintf("%s内容无法进行图层拆分，本次未扣费，请更换主体更清晰的参考图后重试", subject), "InvalidParameter", true
		}
		return fmt.Sprintf("%s could not be processed for layer decomposition; no charge was incurred, please try another image with clearer subjects", subject), "InvalidParameter", true
	}

	if strings.Contains(lower, "too complex to decompose into layers") {
		if zh {
			return fmt.Sprintf("%s画面结构过于复杂，无法进行图层拆分，本次未扣费，请更换主体更清晰的参考图后重试", subject), "InvalidParameter", true
		}
		return fmt.Sprintf("%s is too complex to decompose into layers; no charge was incurred, please try another image with clearer subjects", subject), "InvalidParameter", true
	}

	if strings.Contains(lower, "generated image hit security rule") {
		if zh {
			return "生成图片未通过内容安全审核，本次未扣费，请调整提示词或参考素材后重试", "content_policy_violation", true
		}
		return "Generated image did not pass content safety checks; no charge was incurred, please adjust your prompt or reference media and retry", "content_policy_violation", true
	}

	if hasExplicitImageFormatOrDecodeMarker(lower) {
		if zh {
			return fmt.Sprintf("%s格式不受支持或图片文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/WebP）后重试", subject), "InvalidParameter", true
		}
		return fmt.Sprintf("%s has an unsupported format or corrupted image data; no charge was incurred, please re-export as PNG/JPG/WebP and retry", subject), "InvalidParameter", true
	}

	if !blamesOutputDelivery(lower) {
		if m := downloadHTTP5xxPattern.FindStringSubmatch(trimmed); len(m) == 2 {
			if zh {
				return fmt.Sprintf("%s在模型服务拉取时出现临时网络波动（HTTP %s），本次未扣费，请稍后直接重试", subject, m[1]), "media_download_timeout", true
			}
			return fmt.Sprintf("%s hit a temporary network error while upstream fetched it (HTTP %s); no charge was incurred, please retry", subject, m[1]), "media_download_timeout", true
		}
	}

	return "", "", false
}

var unambiguousImageFormatMarkers = []string{
	"unsupported_file_mimetype",
	"unsupported mimetype",
	"unsupported image",
	"unsupported color profile",
	"supported file formats are",
	"invalid image format",
}

var contextualImageDecodeMarkers = []string{
	"unsupported media format",
	"format not supported",
	"corrupted",
	"cannot decode",
	"failed to decode",
}

func hasAudioContextWithoutImage(lower string) bool {
	hasAudio := strings.Contains(lower, "audio") || strings.Contains(lower, "mp3") ||
		strings.Contains(lower, ".wav") || strings.Contains(lower, "wav ") ||
		strings.Contains(lower, "pcm") || strings.Contains(lower, "aac") ||
		strings.Contains(lower, "flac") || strings.Contains(lower, "ogg") ||
		strings.Contains(lower, "tts") || strings.Contains(lower, "speech") ||
		strings.Contains(lower, "voice")
	return hasAudio && !hasImageContextMarker(lower)
}

func hasImageContextMarker(lower string) bool {
	for _, kw := range []string{
		"image", "img", "picture", "photo", "avatar",
		"image frame", "reference frame", "first_frame", "last_frame", "first/last frame",
		"png", "jpg", "jpeg", "webp", "gif", "bmp", "tiff", "heic", "heif",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isGeneratedOutputMessage(lower string) bool {
	if blamesOutputDelivery(lower) {
		return true
	}
	for _, kw := range []string{
		"generated image", "generated video", "generated output", "generated result",
		"output image", "output video", "output file", "output media",
		"生成图片", "生成视频", "生成结果",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func hasExplicitImageFormatOrDecodeMarker(lower string) bool {
	if isGeneratedOutputMessage(lower) || hasAudioContextWithoutImage(lower) {
		return false
	}
	for _, marker := range unambiguousImageFormatMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if !hasImageContextMarker(lower) {
		return false
	}
	for _, marker := range contextualImageDecodeMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// HasExplicitImageConstraintError reports whether raw carries a concrete,
// non-download image/format/safety constraint rejection (e.g. Ark wrapping
// width/aspect-ratio limits inside "Error while downloading image, error: ...").
// Download HTTP 5xx and transport failures deliberately return false so true
// fetch failures still route through download/timeout recovery and messaging.
func HasExplicitImageConstraintError(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if seedreamPixelAtMostPattern.MatchString(trimmed) ||
		seedreamPixelAtLeastPattern.MatchString(trimmed) ||
		arkImageDimAtMostPattern.MatchString(trimmed) ||
		arkImageDimAtLeastPattern.MatchString(trimmed) ||
		arkImageAspectRatioBetweenPattern.MatchString(trimmed) ||
		seedreamImageSizeLimitPattern.MatchString(trimmed) ||
		refDimensionRangePattern.MatchString(trimmed) ||
		refAspectRatioRangePattern.MatchString(trimmed) {
		return true
	}
	for _, marker := range []string{
		"transparent background requires a png input",
		"could not be processed for layer decomposition",
		"too complex to decompose into layers",
		"generated image hit security rule",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return hasExplicitImageFormatOrDecodeMarker(lower)
}

// NormalizeProviderOrLifecycleTaskError translates provider runtime, managed
// audio, and gateway reconciliation lifecycle errors observed in production.
func NormalizeProviderOrLifecycleTaskError(raw, code string, zh bool) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" && strings.TrimSpace(code) == "" {
		return "", "", false
	}
	lower := strings.ToLower(trimmed)
	lowerCode := strings.ToLower(strings.TrimSpace(code))

	if strings.Contains(lower, "voice id not exist") || strings.Contains(lower, "voice_id not exist") || strings.Contains(lower, "voice does not exist") {
		if zh {
			return "当前选择的音色不存在或已失效，本次未扣费，请重新选择音色后重试", "invalid_voice", true
		}
		return "The selected voice does not exist or is no longer available; no charge was incurred, please choose another voice and retry", "invalid_voice", true
	}

	if lowerCode == "429005" || strings.Contains(lower, "concurrency limit reached") {
		if zh {
			return CrowdedTaskPublicMessage, "upstream_crowded", true
		}
		return "The generation channel is currently busy; no charge was incurred, please retry later", "upstream_crowded", true
	}

	if strings.EqualFold(trimmed, "model_unavailable") || lowerCode == "model_unavailable" {
		if zh {
			return "当前模型服务暂时不可用，本次未扣费，请稍后重试或切换其他模型", "model_unavailable", true
		}
		return "This model service is temporarily unavailable; no charge was incurred, please retry later or switch models", "model_unavailable", true
	}

	if strings.EqualFold(strings.TrimRight(trimmed, "."), "generation failed") {
		if zh {
			return InternalTaskPublicMessage, "upstream_error", true
		}
		return "Generation failed on the upstream service; no charge was incurred, please retry later", "upstream_error", true
	}

	if strings.Contains(lower, "gateway restarted while job was in flight") || strings.Contains(lower, "gpu host migrated during execution") {
		if zh {
			return "任务执行期间计算节点临时重启或迁移，本次未扣费，请直接重试", "provider_restarted", true
		}
		return "The compute node restarted or migrated during execution; no charge was incurred, please retry", "provider_restarted", true
	}

	if strings.EqualFold(trimmed, "http error 404: not found") {
		if zh {
			return "模型任务状态不存在或已过期，本次未扣费，请重新提交生成", "task_not_found", true
		}
		return "The upstream task could not be found or has expired; no charge was incurred, please submit again", "task_not_found", true
	}

	if strings.Contains(lower, "submission interrupted before contacting provider") {
		if zh {
			return "请求在提交到模型服务前中断，本次未扣费，请直接重试", "submission_interrupted", true
		}
		return "The request was interrupted before reaching the model provider; no charge was incurred, please retry", "submission_interrupted", true
	}

	if strings.Contains(lower, "provider did not confirm acceptance before the reconciliation deadline") {
		if zh {
			return "模型服务未在规定时间内确认接收任务，预扣费用已自动退回，请直接重试", "provider_acceptance_timeout", true
		}
		return "The model provider did not confirm acceptance in time; the reservation was refunded, please retry", "provider_acceptance_timeout", true
	}

	if strings.Contains(lower, "the original submission did not start and was not charged") {
		if zh {
			return "原请求未实际开始且未扣费，请直接重新点击生成", "video_submission_not_started", true
		}
		return "The original submission did not start and was not charged; please submit a new request", "video_submission_not_started", true
	}

	if strings.Contains(lower, "role must be specified for image contents") {
		if zh {
			return "参考图缺少用途角色设置（首帧/尾帧/参考图），本次未扣费，请重新选择参考模式后重试", "InvalidParameter", true
		}
		return "Each image input must specify a role (first frame, last frame, or reference); no charge was incurred, please check your mode and retry", "InvalidParameter", true
	}

	if strings.Contains(lower, "do request failed: upstream error") {
		if zh {
			return InternalTaskPublicMessage, "upstream_error", true
		}
		return "Upstream service request failed; no charge was incurred, please retry later", "upstream_error", true
	}

	if h3Msg, h3Code, ok := NormalizeH3SGLangMediaError(trimmed, true, zh); ok {
		return h3Msg, h3Code, true
	}

	return "", "", false
}

func unwrapH3GatewayHTTPError(raw string) (inner string, httpStatus int, wrapped bool) {
	trimmed := strings.TrimSpace(raw)
	m := h3GatewayUpstreamHTTPPattern.FindStringSubmatch(trimmed)
	if len(m) != 3 {
		return trimmed, 0, false
	}
	status, _ := strconv.Atoi(m[1])
	body := strings.TrimSpace(m[2])
	if strings.HasPrefix(body, "{") {
		if env := UnwrapUpstreamEnvelope(body); strings.TrimSpace(env.PrimaryMessage) != "" {
			body = strings.TrimSpace(env.PrimaryMessage)
		}
	}
	return body, status, true
}

func h3MediaKindLabels(kind string) (zhLabel, enLabel string) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "image":
		return "图", "image"
	case "video":
		return "视频", "video"
	case "audio", "soundtrack":
		return "音频", "audio"
	default:
		return "素材", "media"
	}
}

func formatH3Seconds(raw string) string {
	trimmed := strings.TrimSpace(raw)
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 86400 {
		return trimmed
	}
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(s, "0")
	return strings.TrimRight(s, ".")
}

func formatH3AspectRatio(wStr, hStr string) string {
	w, errW := strconv.ParseFloat(strings.TrimSpace(wStr), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(hStr), 64)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return ""
	}
	if w >= h {
		r := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", w/h), "0"), ".")
		return r + ":1"
	}
	r := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", h/w), "0"), ".")
	return "1:" + r
}

func formatH3MaxMB(maxBytes int64) string {
	mb := float64(maxBytes) / (1024 * 1024)
	if math.Abs(mb-math.Round(mb)) < 0.01 {
		return fmt.Sprintf("%.0f MB", math.Round(mb))
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", mb), "0"), ".") + " MB"
}

// NormalizeH3SGLangMediaError translates specific self-hosted MiniMax-H3
// SGLang pre-queue HTTP 400 validation errors and h3_gateway.py reference-media
// download/size errors into clear, user-actionable copy.
// It intentionally does NOT match generic wrapped HTTP 400/422/429/5xx bodies
// so callers can run other provider-specific matchers before falling back via
// NormalizeH3GatewayHTTPFallbackError.
// When allowTransientFallback is false (sync validation path), HTTP 408/429/5xx
// download errors are deliberately left unmatched.
func NormalizeH3SGLangMediaError(raw string, allowTransientFallback, zh bool) (string, string, bool) {
	inner, _, wrapped := unwrapH3GatewayHTTPError(raw)
	if inner == "" && !wrapped {
		return "", "", false
	}
	if !wrapped && strings.HasPrefix(inner, "{") {
		if env := UnwrapUpstreamEnvelope(inner); strings.TrimSpace(env.PrimaryMessage) != "" {
			inner = strings.TrimSpace(env.PrimaryMessage)
		}
	}
	lower := strings.ToLower(inner)

	if m := h3RefImageRatioRangePattern.FindStringSubmatch(inner); len(m) == 5 {
		minR, maxR, w, h := m[1], m[2], m[3], m[4]
		if w != "" && h != "" {
			ratio := formatH3AspectRatio(w, h)
			if zh {
				if ratio != "" {
					return fmt.Sprintf("参考图比例过长或过扁（当前 %s×%s 像素，约 %s，需在 %s 到 %s 之间），本次未扣费，请裁剪图片比例后重试", w, h, ratio, minR, maxR), "invalid_reference_media", true
				}
				return fmt.Sprintf("参考图比例过长或过扁（当前 %s×%s 像素，需在 %s 到 %s 之间），本次未扣费，请裁剪图片比例后重试", w, h, minR, maxR), "invalid_reference_media", true
			}
			if ratio != "" {
				return fmt.Sprintf("Reference image aspect ratio is out of range (current %s×%s px, about %s; must be between %s and %s). You were not charged. Please crop the image and retry", w, h, ratio, minR, maxR), "invalid_reference_media", true
			}
			return fmt.Sprintf("Reference image aspect ratio is out of range (current %s×%s px; must be between %s and %s). You were not charged. Please crop the image and retry", w, h, minR, maxR), "invalid_reference_media", true
		}
		if zh {
			return fmt.Sprintf("参考图比例过长或过扁（需在 %s 到 %s 之间），本次未扣费，请裁剪图片比例后重试", minR, maxR), "invalid_reference_media", true
		}
		return fmt.Sprintf("Reference image aspect ratio is out of range (must be between %s and %s). You were not charged. Please crop the image and retry", minR, maxR), "invalid_reference_media", true
	}

	if m := h3AdaptShapeRatioPattern.FindStringSubmatch(inner); len(m) == 4 {
		minR, maxR, gotR := m[1], m[2], m[3]
		if gotR != "" {
			if zh {
				return fmt.Sprintf("参考图或所选画面比例太细长或太扁（当前 %s，需在 %s 到 %s 之间），本次未扣费，请裁剪图片或换个画面比例后重试", gotR, minR, maxR), "invalid_reference_media", true
			}
			return fmt.Sprintf("Reference image or selected aspect ratio is out of range (current %s; must be between %s and %s). You were not charged. Please crop the image or choose another aspect ratio and retry", gotR, minR, maxR), "invalid_reference_media", true
		}
		if zh {
			return fmt.Sprintf("参考图或所选画面比例太细长或太扁（需在 %s 到 %s 之间），本次未扣费，请裁剪图片或换个画面比例后重试", minR, maxR), "invalid_reference_media", true
		}
		return fmt.Sprintf("Reference image or selected aspect ratio is out of range (must be between %s and %s). You were not charged. Please crop the image or choose another aspect ratio and retry", minR, maxR), "invalid_reference_media", true
	}

	if strings.Contains(lower, "has no usable display geometry") ||
		strings.Contains(lower, "reference image width and height must be positive finite numbers") {
		if zh {
			return "无法识别参考图或参考视频的画面尺寸（文件可能已损坏或格式不支持），本次未扣费，请重新导出为标准 JPG/PNG 图片或 MP4 视频后重试", "invalid_reference_media", true
		}
		return "Could not read reference image or video dimensions (the file may be damaged or unsupported). You were not charged. Please re-export as standard JPG/PNG or MP4 and retry", "invalid_reference_media", true
	}

	if m := h3AudioDurationRangePattern.FindStringSubmatch(inner); len(m) == 4 {
		minS := formatH3Seconds(m[1])
		maxS := formatH3Seconds(m[2])
		if m[3] != "" {
			got := formatH3Seconds(m[3])
			if zh {
				return fmt.Sprintf("参考音频时长不符合要求（当前约 %s 秒，需在 %s–%s 秒之间），本次未扣费，请裁剪或更换音频后重试", got, minS, maxS), "InvalidParameter", true
			}
			return fmt.Sprintf("Reference audio duration is out of range (current %ss, must be %s–%ss). You were not charged. Please trim or replace the audio and retry", got, minS, maxS), "InvalidParameter", true
		}
		if zh {
			return fmt.Sprintf("参考音频时长不符合要求（需在 %s–%s 秒之间），本次未扣费，请裁剪或更换音频后重试", minS, maxS), "InvalidParameter", true
		}
		return fmt.Sprintf("Reference audio duration is out of range (must be %s–%ss). You were not charged. Please trim or replace the audio and retry", minS, maxS), "InvalidParameter", true
	}

	if strings.Contains(lower, "audio reference has no positive probed duration") ||
		strings.Contains(lower, "has no usable audio duration") {
		if zh {
			return "参考音频无法读取时长（文件可能损坏或里面没有声音），本次未扣费，请重新导出为 MP3/WAV 格式后重试（请勿直接改文件后缀）", "invalid_reference_media", true
		}
		return "Reference audio has no readable duration (the file may be damaged or contain no sound). You were not charged. Please re-export as MP3/WAV and retry", "invalid_reference_media", true
	}

	if m := h3StartTimeExceedsPattern.FindStringSubmatch(inner); len(m) == 4 {
		kindZh, kindEn := h3MediaKindLabels(m[1])
		dur := formatH3Seconds(m[2])
		if m[3] != "" {
			got := formatH3Seconds(m[3])
			if zh {
				return fmt.Sprintf("参考%s的起始截取时间超出素材总时长（当前设为 %s 秒，素材总长约 %s 秒，需小于 %s 秒），本次未扣费，请调小起始时间后重试", kindZh, got, dur, dur), "InvalidParameter", true
			}
			return fmt.Sprintf("Reference %s start time exceeds media duration (current %ss, total %ss). You were not charged. Please lower the start time and retry", kindEn, got, dur), "InvalidParameter", true
		}
		if zh {
			return fmt.Sprintf("参考%s的起始截取时间超出素材总时长（素材总长约 %s 秒），本次未扣费，请调小起始时间后重试", kindZh, dur), "InvalidParameter", true
		}
		return fmt.Sprintf("Reference %s start time exceeds media duration (total %ss). You were not charged. Please lower the start time and retry", kindEn, dur), "InvalidParameter", true
	}

	if strings.Contains(lower, "start_time_seconds requires a video with a positive probed duration") {
		if zh {
			return "参考视频无法读取有效时长，无法按起始时间截取，本次未扣费，请重新导出为标准 MP4 视频后重试", "invalid_reference_media", true
		}
		return "Reference video has no readable duration for start-time trimming. You were not charged. Please re-export as standard MP4 and retry", "invalid_reference_media", true
	}

	if strings.Contains(lower, "fl2va requires one or two keyframe materials") {
		if zh {
			return "首尾帧生成需要 1 张（首帧）或 2 张（首帧+尾帧）参考图，本次未扣费，请保留 1 张或 2 张参考图后重试", "InvalidParameter", true
		}
		return "First/last frame generation requires 1 (first frame) or 2 (first + last frame) reference images. You were not charged. Please keep 1 or 2 images and retry", "InvalidParameter", true
	}

	if strings.Contains(lower, "frame_index must be -1 or in [0,") {
		if zh {
			return "参考图指定出现的位置超出了当前视频时长，本次未扣费，请把位置/时间往回调小后重试", "InvalidParameter", true
		}
		return "The specified reference frame position is past the end of the target video. You were not charged. Please choose an earlier position and retry", "InvalidParameter", true
	}

	if m := h3GatewayRefDL4xxPattern.FindStringSubmatch(inner); len(m) == 3 {
		kindZh, kindEn := h3MediaKindLabels(m[1])
		status := m[2]
		if status == "408" || status == "429" {
			if !allowTransientFallback {
				return "", "", false
			}
			if zh {
				return fmt.Sprintf("读取参考%s时出现临时网络波动，不用改素材，本次未扣费，请等几秒后直接重试（错误码：%s）", kindZh, status), "media_download_timeout", true
			}
			return fmt.Sprintf("A temporary error occurred while reading the reference %s. You were not charged. Please retry in a few seconds (code %s)", kindEn, status), "media_download_timeout", true
		}
		reuploadNoun := "该素材"
		switch kindEn {
		case "image":
			reuploadNoun = "这张图片"
		case "video":
			reuploadNoun = "这段视频"
		case "audio":
			reuploadNoun = "这段音频"
		}
		if zh {
			return fmt.Sprintf("参考%s暂时读取不到（可能是上传状态已过期或无访问权限），本次未扣费，请重新上传%s后重试（错误码：%s）", kindZh, reuploadNoun, status), "media_download_failed", true
		}
		return fmt.Sprintf("The reference %s could not be accessed (the upload may have expired or lack permission). You were not charged. Please re-upload it and retry (code %s)", kindEn, status), "media_download_failed", true
	}

	if allowTransientFallback {
		if m := h3GatewayRefDL5xxPattern.FindStringSubmatch(inner); len(m) == 3 {
			kindZh, kindEn := h3MediaKindLabels(m[1])
			status := m[2]
			if zh {
				return fmt.Sprintf("读取参考%s时出现临时网络波动，不用改素材，本次未扣费，请等几秒后直接重试（错误码：%s）", kindZh, status), "media_download_timeout", true
			}
			return fmt.Sprintf("A temporary network error occurred while reading the reference %s. You were not charged. Please retry in a few seconds (code %s)", kindEn, status), "media_download_timeout", true
		}
	}

	if m := h3GatewayRefSizeLimitPattern.FindStringSubmatch(inner); len(m) == 3 {
		kindZh, kindEn := h3MediaKindLabels(m[1])
		if maxBytes, err := strconv.ParseInt(m[2], 10, 64); err == nil && maxBytes >= 1024*1024 {
			limitLabel := formatH3MaxMB(maxBytes)
			if zh {
				return fmt.Sprintf("参考%s文件体积超出上限（最大 %s），本次未扣费，请压缩后重试", kindZh, limitLabel), "InvalidParameter", true
			}
			return fmt.Sprintf("Reference %s file size exceeds the limit (max %s). You were not charged. Please compress it and retry", kindEn, limitLabel), "InvalidParameter", true
		}
		if zh {
			return fmt.Sprintf("参考%s文件体积超出上限，本次未扣费，请压缩后重试", kindZh), "InvalidParameter", true
		}
		return fmt.Sprintf("Reference %s file size exceeds the limit. You were not charged. Please compress it and retry", kindEn), "InvalidParameter", true
	}

	if m := h3GatewayRefEmptyPattern.FindStringSubmatch(inner); len(m) == 2 {
		kindZh, kindEn := h3MediaKindLabels(m[1])
		if zh {
			return fmt.Sprintf("参考%s文件内容为空或已损坏，请先确认文件能正常打开，再重新上传重试（本次未扣费）", kindZh), "invalid_reference_media", true
		}
		return fmt.Sprintf("Reference %s file is empty or unreadable. You were not charged. Please check that the file opens normally and re-upload it", kindEn), "invalid_reference_media", true
	}

	return "", "", false
}

// NormalizeH3GatewayHTTPFallbackError translates unrecognized
// "Upstream HTTP error (HTTP NNN): ..." wrappers into safe, jargon-free
// fallback copy. Call this ONLY after all specific provider/media matchers.
func NormalizeH3GatewayHTTPFallbackError(raw string, allowTransientFallback, zh bool) (string, string, bool) {
	_, httpStatus, wrapped := unwrapH3GatewayHTTPError(raw)
	if !wrapped {
		return "", "", false
	}
	switch {
	case httpStatus == 400 || httpStatus == 413 || httpStatus == 422:
		if zh {
			return "当前模型不支持这次的设置或内容，本次未扣费。请先检查：① 提示词是否包含敏感词或过长；② 视频时长、画面比例和参考素材是否符合要求；③ 若多次失败，请复制错误信息联系客服", "upstream_rejected", true
		}
		return "This model rejected the current settings or content. You were not charged. Please check your prompt length/content, video duration, aspect ratio, and reference media before retrying", "upstream_rejected", true
	case allowTransientFallback && httpStatus == 429:
		if zh {
			return CrowdedTaskPublicMessage, "upstream_crowded", true
		}
		return "The generation channel is currently busy; no charge was incurred, please retry later", "upstream_crowded", true
	case allowTransientFallback && httpStatus >= 500 && httpStatus <= 599:
		if zh {
			return InternalTaskPublicMessage, "upstream_error", true
		}
		return "Upstream generation service encountered an internal error; no charge was incurred, please retry later", "upstream_error", true
	case allowTransientFallback && httpStatus >= 401 && httpStatus <= 499:
		if zh {
			return "当前模型暂时无法处理这个请求，本次未扣费。请检查参考素材与设置后重试；若多次失败，请联系客服", "upstream_rejected", true
		}
		return "This model could not process the request right now. You were not charged. Please check your reference media and settings before retrying", "upstream_rejected", true
	}
	return "", "", false
}

// ShouldNormalizeExtraTaskPublicError reports whether rawReason/errCode matches
// any pattern handled by media_validation_error.go so ShouldNormalizeTaskPublicError
// never drifts behind newly added normalizations.
func ShouldNormalizeExtraTaskPublicError(errCode, rawReason string) bool {
	trimmed := strings.TrimSpace(rawReason)
	if trimmed == "" {
		return false
	}
	if taskFailedCodePrefixPattern.MatchString(trimmed) {
		return true
	}
	if wan3DurationAtMostPattern.MatchString(trimmed) ||
		wan3DurationAtLeastPattern.MatchString(trimmed) ||
		wan3DurationBetweenPattern.MatchString(trimmed) ||
		wan3TotalAudioDurationAtMostPattern.MatchString(trimmed) ||
		wan3ImageResAtLeastPattern.MatchString(trimmed) ||
		wan3ImageResAtMostPattern.MatchString(trimmed) ||
		wan3MediaFormatPattern.MatchString(trimmed) ||
		happyWanAspectRatioPattern.MatchString(trimmed) ||
		happyWanVideoFPSRangePattern.MatchString(trimmed) ||
		happyWanFileTypePattern.MatchString(trimmed) ||
		happyWanInspectMediaIndexPattern.MatchString(trimmed) {
		return true
	}
	unwrapped, _, _ := stripTaskFailureWrappers(trimmed)
	if _, hwBody, hwMatched := extractHappyWanMediaOneBased(unwrapped); hwMatched &&
		(happyWanMediaDimensionsPattern.MatchString(hwBody) || happyWanDurationRangePattern.MatchString(hwBody)) {
		return true
	}
	if seedreamPixelAtMostPattern.MatchString(trimmed) ||
		seedreamPixelAtLeastPattern.MatchString(trimmed) ||
		seedreamImageSizeLimitPattern.MatchString(trimmed) ||
		arkImageDimAtMostPattern.MatchString(trimmed) ||
		arkImageDimAtLeastPattern.MatchString(trimmed) ||
		arkImageAspectRatioBetweenPattern.MatchString(trimmed) ||
		downloadHTTP5xxPattern.MatchString(trimmed) {
		return true
	}
	lower := strings.ToLower(trimmed)
	lowerCode := strings.ToLower(strings.TrimSpace(errCode))
	if lowerCode == "429005" || lowerCode == "model_unavailable" {
		return true
	}
	for _, needle := range []string{
		"transparent background requires a png input",
		"could not be processed for layer decomposition",
		"too complex to decompose into layers",
		"generated image hit security rule",
		"voice id not exist",
		"voice_id not exist",
		"voice does not exist",
		"concurrency limit reached",
		"model_unavailable",
		"gateway restarted while job was in flight",
		"gpu host migrated during execution",
		"http error 404: not found",
		"submission interrupted before contacting provider",
		"provider did not confirm acceptance before the reconciliation deadline",
		"the original submission did not start and was not charged",
		"role must be specified for image contents",
		"do request failed: upstream error",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	if strings.EqualFold(strings.TrimRight(trimmed, "."), "generation failed") {
		return true
	}
	if _, _, ok := NormalizeH3SGLangMediaError(unwrapped, true, true); ok {
		return true
	}
	if _, _, ok := NormalizeH3GatewayHTTPFallbackError(unwrapped, true, true); ok {
		return true
	}
	return false
}

func wan3MediaItemLabelZh(rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "reference_image":
		return "参考图片"
	case "reference_video":
		return "参考视频"
	case "reference_audio":
		return "参考音频"
	case "first_frame":
		return "首帧图片"
	case "last_frame":
		return "尾帧图片"
	default:
		return "参考素材"
	}
}

func unsupportedParamLabelZh(field string) string {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "seed":
		return "随机种子（seed）"
	case "camera_fixed":
		return "固定镜头（camera_fixed）"
	case "frames":
		return "帧数（frames）"
	case "draft":
		return "草稿模式（draft）"
	case "service_tier":
		return "服务档位（service_tier）"
	case "tools":
		return "联网搜索/扩展工具（tools）"
	case "generate_audio":
		return "音频生成开关（generate_audio）"
	case "audio_url", "audio_urls", "target_audio_url", "reference_audio_urls":
		return "参考音频"
	case "end_image_url", "last_frame_url":
		return "尾帧图片"
	case "middle_image_url", "middle_frame_time":
		return "中间帧图片"
	case "reference_video_urls", "video_urls":
		return "参考视频"
	case "reference_image_urls":
		return "参考图片"
	case "scene_preset":
		return "场景预设（scene_preset）"
	default:
		return field
	}
}

// LocalizeMediaValidationError translates local gateway media validation errors
// (Wan 3.0, HappyWan, Seedance, MiniMax H3 / fal, Kling, Managed Audio) and
// synchronous upstream parameter rejections into clear, actionable copy for
// Chinese callers while preserving clean English copy for English callers.
func LocalizeMediaValidationError(code, raw string, zh bool) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	cleaned := strings.TrimSpace(statusCodeLeadPattern.ReplaceAllString(trimmed, ""))
	// First check deterministic Wan 3.0 / HappyWan and image-parameter constraints
	// that can arrive synchronously on 400 rejections. Never match uncertain
	// 5xx/transport or async lifecycle strings here (those belong only in
	// NormalizeTaskPublicErrorForLang).
	if msg, _, ok := NormalizeWan3MediaError(cleaned, code, nil, zh); ok {
		return msg, true
	}
	if !downloadHTTP5xxPattern.MatchString(cleaned) {
		if msg, _, ok := NormalizeImageConstraintUpstreamError(cleaned, code, "", zh); ok {
			return msg, true
		}
	}
	if msg, _, ok := NormalizeH3SGLangMediaError(cleaned, false, zh); ok {
		return msg, true
	}
	lowerRaw := strings.ToLower(cleaned)
	if strings.Contains(lowerRaw, "voice id not exist") || strings.Contains(lowerRaw, "voice_id not exist") || strings.Contains(lowerRaw, "voice does not exist") {
		if zh {
			return "当前选择的音色不存在或已失效，本次未扣费，请重新选择音色后重试", true
		}
		return "The selected voice does not exist or is no longer available; no charge was incurred, please choose another voice and retry", true
	}
	if strings.Contains(lowerRaw, "role must be specified for image contents") {
		if zh {
			return "参考图缺少用途角色设置（首帧/尾帧/参考图），本次未扣费，请重新选择参考模式后重试", true
		}
		return "Each image input must specify a role (first frame, last frame, or reference); no charge was incurred, please check your mode and retry", true
	}

	if !zh {
		return "", false
	}

	lower := strings.ToLower(cleaned)

	// 1. Wan 3.0 (Ali & VOD) local validations
	if m := localWan3DurationPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("Wan 3.0 生成时长需在 %s–%s 秒之间，本次未扣费，请调整时长后重试", m[1], m[2]), true
	}
	if m := localWan3TooManyPattern.FindStringSubmatch(cleaned); len(m) == 2 {
		return fmt.Sprintf("Wan 3.0 传入的%s数量超过上限，本次未扣费，请减少数量后重试", wan3MediaItemLabelZh(m[1])), true
	}
	switch {
	case strings.Contains(lower, "wan3.0-video supports 480p, 720p or 1080p"):
		return "Wan 3.0 仅支持 480P、720P 或 1080P 分辨率，本次未扣费，请切换分辨率后重试", true
	case strings.Contains(lower, "unsupported wan3.0-video ratio") || strings.Contains(lower, "vod wan supports adaptive, 16:9, 9:16"):
		return "当前画幅比例不受 Wan 3.0 支持（支持自适应、16:9、9:16、4:3、3:4、1:1），本次未扣费，请调整画幅比例后重试", true
	case strings.Contains(lower, "unsupported wan3.0-video size"):
		return "当前输出尺寸不受 Wan 3.0 支持，本次未扣费，请改用 480P/720P/1080P 与标准画幅比例后重试", true
	case strings.Contains(lower, "last frame requires first frame"):
		return "使用尾帧时必须同时提供首帧图片，本次未扣费，请补充首帧图片后重试", true
	case strings.Contains(lower, "frame and reference modes cannot be mixed"):
		return "首尾帧模式不能与参考素材同时混用，本次未扣费，请仅保留首尾帧或切换为全能参考模式后重试", true
	case strings.Contains(lower, "wan 3 image_to_video accepts at most two frame images"):
		return "图生视频模式最多支持 2 张首尾帧图片，本次未扣费，请移除多余素材或切换为全能参考模式后重试", true
	case strings.Contains(lower, "wan 3 reference mode cannot use frame roles"):
		return "全能参考模式不支持设置首尾帧角色，本次未扣费，请将图片设为普通参考图或切换为首尾帧模式后重试", true
	case strings.Contains(lower, "wan 3 operation and references disagree"):
		return "当前生成模式与参考素材不匹配（文生视频不可附带素材，图生或参考模式需至少传入一个素材），本次未扣费，请检查后重试", true
	case strings.Contains(lower, "unsupported wan 3 operation"):
		return "Wan 3.0 不支持当前生成模式，本次未扣费，请切换为文生视频、图生视频或全能参考模式", true
	case strings.Contains(lower, "vod wan does not document seed support"):
		return "当前 Wan 3.0 通道暂不支持固定随机种子（seed），本次未扣费，请清空随机种子后重试", true
	case strings.Contains(lower, "unsupported wan 3 media url") || strings.Contains(lower, "invalid wan 3 media type or url"):
		return "参考素材链接或类型无效，本次未扣费，请重新上传参考素材后重试", true
	case strings.Contains(lower, "file/link requires prompt_extend"):
		return "传入文档或链接素材时需要开启提示词优化（prompt_extend），本次未扣费，请开启后重试", true
	}

	// 1b. HappyWan (Ali DashScope) & owned reference video local validations
	if m := localHappyWanDurationPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("HappyWan 生成时长需为自动（-1）或在 %s–%s 秒之间，本次未扣费，请调整时长后重试", m[1], m[2]), true
	}
	if m := localHappyWanTooManyPattern.FindStringSubmatch(cleaned); len(m) == 2 {
		return fmt.Sprintf("HappyWan 传入的%s数量超过上限，本次未扣费，请减少数量后重试", wan3MediaItemLabelZh(m[1])), true
	}
	if m := localOwnedRefVideoLimitPattern.FindStringSubmatch(cleaned); len(m) == 2 {
		return fmt.Sprintf("参考视频文件体积超出上限（最大 %s MB），本次未扣费，请压缩或裁剪视频后重试", m[1]), true
	}
	switch {
	case strings.Contains(lower, "reference video metadata could not be verified"):
		return "参考视频文件信息校验失败，本次未扣费，请重新上传参考视频后重试", true
	case strings.Contains(lower, "4k requires happywan-prime"):
		return "4K 分辨率仅限 happywan-prime 模型使用，当前模型仅支持 480P、720P 或 1080P，本次未扣费，请切换为 happywan-prime 或调低分辨率后重试", true
	case strings.Contains(lower, "happywan-prime supports 480p, 720p, 1080p or 4k"):
		return "HappyWan Prime 仅支持 480P、720P、1080P 或 4K 分辨率，本次未扣费，请切换分辨率后重试", true
	case strings.Contains(lower, "happywan supports 480p, 720p or 1080p"):
		return "HappyWan 仅支持 480P、720P 或 1080P 分辨率，本次未扣费，请切换分辨率后重试", true
	case strings.Contains(lower, "dynamic_range must be a string") || strings.Contains(lower, "happywan dynamic_range must be sdr or hdr"):
		return "动态范围（dynamic_range）仅支持字符串 sdr 或 hdr，本次未扣费，请调整参数后重试", true
	case strings.Contains(lower, "happywan dynamic_range hdr is only supported on happywan-prime at 4k resolution"):
		return "HDR 高动态范围仅在 happywan-prime 模型的 4K 分辨率下可用，本次未扣费，请切换为 happywan-prime + 4K 或关闭 HDR 后重试", true
	case strings.Contains(lower, "happywan 4k only supports mp4 output_format"):
		return "HappyWan Prime 4K 仅支持 mp4 输出格式（不支持 mov），本次未扣费，请将输出格式改为 mp4 后重试", true
	case strings.Contains(lower, "ratio requires 4k resolution on happywan-prime"):
		return "UHD / DCI 电影画幅仅在 happywan-prime 模型的 4K 分辨率下可用，本次未扣费，请切换为 4K 或改用常规画幅后重试", true
	case strings.Contains(lower, "happywan image_to_video does not support uhd or dci ratio"):
		return "首尾帧图生视频不支持 UHD / DCI 画幅，本次未扣费，请改用 16:9 或自适应画幅后重试", true
	case strings.Contains(lower, "wan3.0-video does not support dynamic_range"):
		return "万相 Wan 3.0 暂不支持 dynamic_range 参数，本次未扣费，请移除该参数或切换支持 HDR 的模型后重试", true
	case strings.Contains(lower, "unsupported happywan ratio"):
		return "当前画幅比例不受 HappyWan 支持（支持自适应、21:9、16:9、4:3、1:1、3:4、9:16；happywan-prime 4K 另支持 UHD、DCI），本次未扣费，请调整画幅比例后重试", true
	case strings.Contains(lower, "unsupported happywan size"):
		return "当前输出尺寸不受 HappyWan 支持，本次未扣费，请改用 480P/720P/1080P（happywan-prime 另支持 4K）与标准画幅比例后重试", true
	case strings.Contains(lower, "happywan edit task requires duration -1"):
		return "HappyWan 视频编辑模式仅支持自动时长（-1），本次未扣费，请将时长设为自动后重试", true
	case strings.Contains(lower, "happywan edit task requires at least one reference_video"):
		return "HappyWan 视频编辑模式需要至少传入 1 段参考视频，本次未扣费，请添加参考视频后重试", true
	case strings.Contains(lower, "happywan edit task requires ratio adaptive"):
		return "HappyWan 视频编辑模式要求画幅比例设为「自适应（adaptive）」，本次未扣费，请切换画幅比例后重试", true
	case strings.Contains(lower, "happywan extend task accepts only reference_video media"):
		return "HappyWan 视频续写模式仅支持传入参考视频，不能混入图片或音频，本次未扣费，请仅保留参考视频后重试", true
	case strings.Contains(lower, "happywan extend task requires ratio adaptive"):
		return "HappyWan 视频续写模式要求画幅比例设为「自适应（adaptive）」，本次未扣费，请切换画幅比例后重试", true
	case strings.Contains(lower, "happywan reference task requires at least one reference media item"):
		return "HappyWan 全能参考模式至少需要传入 1 个参考素材（图片、视频或音频），本次未扣费，请添加参考素材后重试", true
	case strings.Contains(lower, "happywan requires at least prompt or media"):
		return "HappyWan 生成至少需要提供提示词或参考素材，本次未扣费，请补充后重试", true
	case strings.Contains(lower, "happywan output_format must be mp4 or mov"):
		return "HappyWan 仅支持 mp4 或 mov 输出格式，本次未扣费，请调整输出格式后重试", true
	case strings.Contains(lower, "happywan image_to_video accepts at most two frame images"):
		return "HappyWan 首尾帧模式最多支持 2 张图片，本次未扣费，请移除多余素材或切换为全能参考模式后重试", true
	case strings.Contains(lower, "happywan image_to_video requires first_frame and/or last_frame images"):
		return "HappyWan 首尾帧模式需要提供首帧或尾帧图片，本次未扣费，请添加首尾帧图片后重试", true
	case strings.Contains(lower, "happywan reference/edit/extend mode cannot use frame roles"):
		return "HappyWan 参考/编辑/续写模式不支持设置首尾帧角色，本次未扣费，请将图片设为普通参考图或切换为首尾帧模式后重试", true
	case strings.Contains(lower, "happywan text_to_video does not accept media"):
		return "HappyWan 文生视频模式不能附带参考素材，本次未扣费，请清空参考素材或切换为参考/首尾帧模式后重试", true
	case strings.Contains(lower, "happywan operation and references disagree"):
		return "HappyWan 当前生成模式与参考素材不匹配（文生视频不可附带素材，图生或参考模式需至少传入一个素材），本次未扣费，请检查后重试", true
	case strings.Contains(lower, "unsupported happywan operation"):
		return "HappyWan 不支持当前生成模式，本次未扣费，请切换为模型支持的生成模式后重试", true
	case strings.Contains(lower, "unsupported happywan reference_task_type") ||
		strings.Contains(lower, "happywan frame-guided tasks require reference_task_type auto") ||
		(strings.Contains(lower, "happywan ") && (strings.Contains(lower, "requires reference_task_type") || strings.Contains(lower, "cannot use reference_task_type"))):
		return "HappyWan 任务类型参数与当前模式不匹配，本次未扣费，请检查生成模式设置后重试", true
	case strings.Contains(lower, "invalid happywan media type or url") ||
		strings.Contains(lower, "unsupported happywan media url") ||
		strings.Contains(lower, "invalid happywan media") ||
		strings.Contains(lower, "invalid happywan content"):
		return "参考素材链接或格式无效，本次未扣费，请重新上传参考素材后重试", true
	case strings.Contains(lower, "supply happywan media once") ||
		strings.Contains(lower, "supply media once") ||
		strings.Contains(lower, "do not mix images and media"):
		return "请勿在同一次请求中重复传入多种格式的参考素材字段，本次未扣费，请调整参数后重试", true
	}

	// 2. Measured reference audio / video validations (Seedance & fal H3)
	if m := localRefAudioDurationPattern.FindStringSubmatch(cleaned); len(m) == 5 {
		return fmt.Sprintf("第 %s 段参考音频（@音频%s）时长不符合要求（当前约 %s 秒，需在 %s–%s 秒之间），本次未扣费，请裁剪或更换该音频后重试", m[1], m[1], formatCompactSeconds(m[2]), formatCompactSeconds(m[3]), formatCompactSeconds(m[4])), true
	}
	if m := localRefAudioBytesPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		if maxBytes, err := strconv.ParseInt(m[2], 10, 64); err == nil && maxBytes > 0 {
			maxMB := float64(maxBytes) / (1024 * 1024)
			return fmt.Sprintf("第 %s 段参考音频（@音频%s）文件体积超出上限（最大 %.0f MB），本次未扣费，请压缩后重试", m[1], m[1], maxMB), true
		}
		return fmt.Sprintf("第 %s 段参考音频（@音频%s）文件体积超出上限，本次未扣费，请压缩后重试", m[1], m[1]), true
	}
	if m := localRefAudioTotalPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("参考音频总时长超出上限（当前合计约 %s 秒，最多支持 %s 秒），本次未扣费，请缩短或减少参考音频后重试", formatCompactSeconds(m[1]), formatCompactSeconds(m[2])), true
	}
	if m := localFalRefDurPattern.FindStringSubmatch(cleaned); len(m) == 6 {
		kind := strings.ToLower(m[1])
		label := ReferenceAssetSlotLabel(kind, atoiPositive(m[2]), true)
		return fmt.Sprintf("%s时长不符合要求（当前约 %s 秒，需在 %s–%s 秒之间），本次未扣费，请裁剪或更换后重试", label, formatCompactSeconds(m[3]), formatCompactSeconds(m[4]), formatCompactSeconds(m[5])), true
	}
	if m := localFalRefSizePattern.FindStringSubmatch(cleaned); len(m) == 4 {
		kind := strings.ToLower(m[1])
		label := ReferenceAssetSlotLabel(kind, atoiPositive(m[2]), true)
		if m[3] != "" {
			return fmt.Sprintf("%s文件体积超出上限（最大 %s MB），本次未扣费，请压缩后重试", label, m[3]), true
		}
		return fmt.Sprintf("%s文件体积超出上限，本次未扣费，请压缩后重试", label), true
	}
	if m := localFalRefUnreadablePattern.FindStringSubmatch(cleaned); len(m) == 3 {
		kind := strings.ToLower(m[1])
		label := ReferenceAssetSlotLabel(kind, atoiPositive(m[2]), true)
		return fmt.Sprintf("%s无法读取或格式不受支持，本次未扣费，请检查素材链接或重新上传后重试", label), true
	}
	if m := localFalRefTotalPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		if strings.HasPrefix(strings.ToLower(m[1]), "video") {
			return fmt.Sprintf("参考视频总时长超出上限（最多支持 %s 秒），本次未扣费，请缩短或减少参考视频后重试", formatCompactSeconds(m[2])), true
		}
		return fmt.Sprintf("参考音频总时长超出上限（最多支持 %s 秒），本次未扣费，请缩短或减少参考音频后重试", formatCompactSeconds(m[2])), true
	}

	// 3. Generic catalog, Seedance, fal H3, Kling, and Music validations
	if m := localCatalogDurationPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("生成时长需在 %s–%s 秒之间，本次未扣费，请调整时长后重试", m[1], m[2]), true
	}
	if m := localFalDurationRangePattern.FindStringSubmatch(cleaned); len(m) == 3 {
		if m[1] != "" && m[2] != "" {
			if strings.Contains(lower, "whole-second") || strings.Contains(lower, "whole seconds") {
				return fmt.Sprintf("生成时长需在 %s–%s 秒之间且为整数秒，本次未扣费，请调整时长后重试", formatCompactSeconds(m[1]), formatCompactSeconds(m[2])), true
			}
			return fmt.Sprintf("生成时长需在 %s–%s 秒之间，本次未扣费，请调整时长后重试", formatCompactSeconds(m[1]), formatCompactSeconds(m[2])), true
		}
		return "生成时长超出当前模型支持的范围，本次未扣费，请调整时长后重试", true
	}
	if m := localFalUnsupportedKeyPattern.FindStringSubmatch(cleaned); len(m) == 2 {
		return fmt.Sprintf("当前模型不支持 %s，本次未扣费，请取消该设置后重试", unsupportedParamLabelZh(m[1])), true
	}
	if m := localSeedanceUnsupportedField.FindStringSubmatch(cleaned); len(m) == 2 {
		return fmt.Sprintf("当前模型暂不支持 %s，本次未扣费，请关闭该选项后重试", unsupportedParamLabelZh(m[1])), true
	}
	if localSeedanceToolsUnsupported.MatchString(cleaned) {
		return fmt.Sprintf("当前模型暂不支持 %s，本次未扣费，请关闭该选项后重试", unsupportedParamLabelZh("tools")), true
	}
	if m := localMusicLyricsLimitPattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("音乐描述不能超过 %s 字，歌词不能超过 %s 字，本次未扣费，请精简文字后重试", m[1], m[2]), true
	}
	if m := localPriorityRangePattern.FindStringSubmatch(cleaned); len(m) == 3 {
		return fmt.Sprintf("任务优先级需在 %s–%s 之间，本次未扣费，请调整后重试", m[1], m[2]), true
	}

	if m := localUnsupportedVideoParamPattern.FindStringSubmatch(cleaned); len(m) == 2 {
		param := strings.TrimSpace(m[1])
		if label, ok := knownCrossModelVideoParamLabelsZh[strings.ToLower(param)]; ok {
			return fmt.Sprintf("当前模型不支持「%s」参数（%s），本次未扣费，请先切换到其他模型再切回当前模型以重置不兼容参数，或新建节点后重试", label, param), true
		}
	}

	switch {
	case strings.Contains(lower, "video resolution is not supported") || strings.Contains(lower, "unsupported fal h3 resolution"):
		return "当前模型不支持所选分辨率，本次未扣费，请切换其他分辨率后重试", true
	case strings.Contains(lower, "h3 styles outputs 768p"):
		return "当前风格模型仅支持 768P 分辨率，本次未扣费，请切换为 768P 后重试", true
	case strings.Contains(lower, "resolution with images is not supported"):
		return "带参考图生成时不支持当前分辨率，本次未扣费，请切换为模型支持的分辨率后重试", true
	case strings.Contains(lower, "video ratio is not supported") || strings.Contains(lower, "unsupported reference aspect ratio"):
		return "当前模型不支持所选画幅比例，本次未扣费，请切换其他画幅比例后重试", true
	case strings.Contains(lower, "audio generation is not supported"):
		return "当前模型不支持生成音频，本次未扣费，请关闭声音开关或更换支持有声的模型后重试", true
	case strings.Contains(lower, "automatic duration is not supported"):
		return "当前模型不支持自动时长，本次未扣费，请手动选择具体秒数后重试", true
	case strings.Contains(lower, "this frame task requires ratio adaptive"):
		return "首尾帧模式要求画幅比例设为「自适应（adaptive）」，本次未扣费，请切换画幅比例后重试", true
	case strings.Contains(lower, "draft mode requires 480p resolution"):
		return "草稿模式仅支持 480P 分辨率，本次未扣费，请将分辨率切换为 480P 后重试", true
	case strings.Contains(lower, "draft mode does not support reference videos"):
		return "草稿模式暂不支持传入参考视频，本次未扣费，请移除参考视频或关闭草稿模式后重试", true
	case strings.Contains(lower, "draft_task_id requires 1080p resolution"):
		return "基于样片精修（draft_task_id）仅支持 1080P 分辨率，本次未扣费，请调整分辨率后重试", true
	case strings.Contains(lower, "draft_task_id requires 720p or 1080p resolution"):
		return "从草稿精修生成仅支持 720P 或 1080P 分辨率，本次未扣费，请切换分辨率后重试", true
	case strings.Contains(lower, "draft_task_id does not accept media references"):
		return "从草稿精修生成时不能额外传入参考素材，本次未扣费，请清空参考素材后重试", true
	case strings.Contains(lower, "draft cannot be combined with draft_task_id"):
		return "不能同时开启草稿模式与草稿精修，本次未扣费，请取消其中一项后重试", true
	case strings.Contains(lower, "draft_task_id is not supported"):
		return "当前模型不支持草稿精修（draft_task_id），本次未扣费，请更换支持的模型后重试", true
	case strings.Contains(lower, "web_search requires a text-only request"):
		return "开启联网搜索时仅支持纯文生视频，不能附带参考素材，本次未扣费，请移除参考素材或关闭联网搜索后重试", true
	case strings.Contains(lower, "edit requires a reference video, ratio adaptive, and duration -1"):
		return "视频编辑模式需要传入参考视频、将画幅设为自适应并选择自动时长，本次未扣费，请检查参数后重试", true
	case strings.Contains(lower, "extend requires a reference video and ratio adaptive"):
		return "视频续写模式需要传入参考视频并将画幅设为自适应，本次未扣费，请检查参数后重试", true
	case strings.Contains(lower, "video output format is not supported"):
		return "当前模型不支持所选视频输出格式，本次未扣费，请切换为默认格式后重试", true
	case strings.Contains(lower, "reference_to_video requires references without frame roles"):
		return "全能参考模式需要传入参考素材且不能设置首尾帧角色，本次未扣费，请检查参考素材设置后重试", true
	case strings.Contains(lower, "image_to_video requires first_frame or last_frame"):
		return "首尾帧/图生视频模式至少需要提供首帧图片，本次未扣费，请上传首帧图片后重试", true
	case strings.Contains(lower, "tokenhub kling image-to-video accepts a single first frame image"):
		return "当前 Kling 模型图生视频仅支持 1 张首帧图片，本次未扣费，请保留 1 张图片后重试", true
	case strings.Contains(lower, "h3 styles accepts one first frame") || strings.Contains(lower, "h3 styles content requires a first_frame image"):
		return "当前风格模型最多支持 1 张首帧图片，本次未扣费，请移除多余素材后重试", true
	case strings.Contains(lower, "unsupported media in h3 frame mode"):
		return "首尾帧模式仅支持图片作为首/尾帧，不能混入视频或音频，本次未扣费，请切换为全能参考模式或移除多余素材后重试", true
	case strings.EqualFold(cleaned, "prompt is required"):
		return "请先输入提示词后再生成", true
	case strings.Contains(lower, "reference video must be 2–15 seconds within the size limit") || strings.Contains(lower, "reference video must be 2-15 seconds within the size limit"):
		return "参考视频时长需在 2–15 秒之间且不超过体积上限，本次未扣费，请裁剪或压缩参考视频后重试", true
	case strings.Contains(lower, "reference audio must be 2–15 seconds within the size limit") || strings.Contains(lower, "reference audio must be 2-15 seconds within the size limit"):
		return "参考音频时长需在 2–15 秒之间且不超过体积上限，本次未扣费，请裁剪或压缩参考音频后重试", true
	}

	if msg, _, ok := NormalizeH3GatewayHTTPFallbackError(cleaned, false, true); ok {
		return msg, true
	}

	return "", false
}

func atoiPositive(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
