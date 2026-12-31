package common

import (
	"regexp"
	"strings"
)

var (
	policyArkCodePattern          = regexp.MustCompile(`(?i)^(input|output)(text|image|video|audio|media)?(?:sensitivecontentdetected|riskdetection)(?:\.(policyviolation|privacyinformation|deepfake))?$`)
	policyCopyrightCodePattern    = regexp.MustCompile(`(?i)^(input|output)(text|image|video|audio|media)copyrightrestricted$`)
	policySensitiveCodePattern    = regexp.MustCompile(`(?i)^(input|output)(text|image|video|audio|media)sensitivecontent$`)
	policySubjectPattern          = regexp.MustCompile(`(?i)\b(input|output|reference)\s+(text|prompt|image|video|audio|media)\b`)
	policyRealPersonPattern       = regexp.MustCompile(`(?i)\bmay contain (?:a\s+)?real persons?\b`)
	policySignalPattern           = regexp.MustCompile(`(?i)may contain sensitive information|includes sensitive content|content (?:safety|policy)|safety policy|copyright restrictions|may contain (?:a\s+)?real persons?|counterfeit documents or credentials|violat(?:es?|ed|ing|ion)\s+(?:the\s+)?(?:content\s+)?(?:safety\s+)?(?:moderation|policy)|policy\s+violation|content\s+violat(?:ed|ion)`)
	policyGenericSubjectPattern   = regexp.MustCompile(`(?i)\b(?:the\s+)?(input|output)\s+(?:content\s+)?(?:may\s+(?:contain|be\s+related\s+to)|includes\s+sensitive\s+content|violat(?:es?|ed|ing|ion)\s+(?:the\s+)?(?:content\s+)?(?:safety\s+)?(?:moderation|policy))`)
	policyAmbiguousSubjectPattern = regexp.MustCompile(`(?i)(?:prompt\s+or\s+(?:reference|input)\s+|(?:input|request)\s+or\s+(?:generated\s+)?output\b)`)
	policyAuditBlockPattern       = regexp.MustCompile(`(?i)\baudit\s+block(?:\s+([a-z][a-z0-9_-]*))?(?:\s*[:：]\s*(.*))?`)
	policyGreenNetPattern         = regexp.MustCompile(`(?i)\bgreen\s+net\s+check\s+rejected(?:\s+(text|prompt|image|video|audio|media))?(?:\s*\(\s*(input|output)\s*\))?`)
	policyCopyrightLabelPattern   = regexp.MustCompile(`(?i)\b(?:copyright|infringement|ip_?infringement|intellectual[_\s]+property)\b`)
	policyPrivacyLabelPattern     = regexp.MustCompile(`(?i)\b(?:privacy|real[_\s]+person|portrait)\b`)
	policyDeepFakeLabelPattern    = regexp.MustCompile(`(?i)\bdeep[_\s-]?fake\b`)
)

type mediaPolicyKey struct {
	direction string
	media     string
	cause     string
}

var (
	zhPolicyInputLabels  = map[string]string{"text": "输入文本", "image": "参考图片", "video": "参考视频", "audio": "参考音频", "media": "参考素材"}
	zhPolicyOutputLabels = map[string]string{"text": "生成文字", "image": "生成图片", "video": "生成视频", "audio": "生成音频", "media": "生成结果"}
	enPolicyInputLabels  = map[string]string{"text": "Input text", "image": "Reference image", "video": "Reference video", "audio": "Reference audio", "media": "Reference media"}
	enPolicyOutputLabels = map[string]string{"text": "Generated text", "image": "Generated image", "video": "Generated video", "audio": "Generated audio", "media": "Generated output"}
	zhMediaPolicyLookup  = map[string]mediaPolicyKey{}
	enMediaPolicyLookup  = map[string]mediaPolicyKey{}
)

func init() {
	for _, direction := range []string{"input", "output"} {
		for _, media := range []string{"text", "image", "video", "audio", "media"} {
			for _, cause := range []string{"", "policyviolation", "privacyinformation", "deepfake"} {
				k := mediaPolicyKey{direction: direction, media: media, cause: cause}
				zhMediaPolicyLookup[strings.TrimRight(formatMediaPolicyMessage(k, true), "。.")] = k
				enMediaPolicyLookup[strings.TrimRight(formatMediaPolicyMessage(k, false), "。.")] = k
			}
		}
	}
	// Preserve idempotent normalization for legacy coarse copies emitted before per-medium attribution.
	zhMediaPolicyLookup["参考素材触发版权或肖像限制，请更换素材后重试"] = mediaPolicyKey{direction: "input", media: "media", cause: "policyviolation"}
	zhMediaPolicyLookup["生成结果触发版权限制，请调整提示词或参考素材后重试"] = mediaPolicyKey{direction: "output", media: "media", cause: "policyviolation"}
	zhMediaPolicyLookup["提示词触发安全合规审核，请调整描述后重试"] = mediaPolicyKey{direction: "input", media: "text", cause: ""}
	zhMediaPolicyLookup["参考素材触发安全合规审核，请更换素材后重试"] = mediaPolicyKey{direction: "input", media: "media", cause: ""}
	zhMediaPolicyLookup["生成结果未通过安全合规审核，请调整提示词或参考素材后重试"] = mediaPolicyKey{direction: "output", media: "media", cause: ""}
	enMediaPolicyLookup["Reference media triggered copyright or portrait restrictions. Please replace the asset and try again"] = mediaPolicyKey{direction: "input", media: "media", cause: "policyviolation"}
	enMediaPolicyLookup["Generated output triggered copyright restrictions. Please adjust the prompt or reference assets and try again"] = mediaPolicyKey{direction: "output", media: "media", cause: "policyviolation"}
	enMediaPolicyLookup["Prompt triggered content moderation. Please adjust your prompt and try again"] = mediaPolicyKey{direction: "input", media: "text", cause: ""}
	enMediaPolicyLookup["Reference media triggered content moderation. Please replace the asset and try again"] = mediaPolicyKey{direction: "input", media: "media", cause: ""}
	enMediaPolicyLookup["Generated output did not pass content moderation. Please adjust your prompt or reference assets and try again"] = mediaPolicyKey{direction: "output", media: "media", cause: ""}
}

// TranslateUpstreamMediaPolicyError maps upstream copyright, content safety,
// likeness, and synthetic-content rejections across concrete media types into
// localized actionable copy without leaking upstream request IDs.
func TranslateUpstreamMediaPolicyError(raw string, zh bool) (string, string, bool) {
	return TranslateUpstreamMediaPolicyErrorWithCode("", raw, zh)
}

// TranslateUpstreamMediaPolicyErrorFromPoll translates known upstream policy
// messages returned during async task polling while refining medium/cause from errCode.
// Messages without recognized policy prose remain raw here so legacy non-prose
// provider statuses keep their raw Reason (verified by doubao/poll_error_test.go),
// while PublicFailReason and managed projections localize via TranslateUpstreamMediaPolicyErrorWithCode.
func TranslateUpstreamMediaPolicyErrorFromPoll(errCode, raw string, zh bool) (string, string, bool) {
	if _, ok := parseMediaPolicyMessage(raw); !ok {
		return "", "", false
	}
	return TranslateUpstreamMediaPolicyErrorWithCode(errCode, raw, zh)
}

// TranslateUpstreamMediaPolicyErrorWithCode resolves (direction, medium, cause)
// from both errCode and raw message, preserving concrete medium distinctions.
func TranslateUpstreamMediaPolicyErrorWithCode(errCode, raw string, zh bool) (string, string, bool) {
	effectiveRaw := strings.TrimSpace(raw)
	codeKey, codeOK := parseMediaPolicyCode(errCode)
	if strings.HasPrefix(effectiveRaw, "{") {
		env := UnwrapUpstreamEnvelope(effectiveRaw)
		if env.PrimaryMessage != "" || env.Code != "" {
			if !codeOK && env.Code != "" {
				codeKey, codeOK = parseMediaPolicyCode(env.Code)
			}
			if env.PrimaryMessage != "" {
				effectiveRaw = env.PrimaryMessage
			}
		}
	}
	msgKey, msgOK := parseMediaPolicyMessage(effectiveRaw)
	if !codeOK && !msgOK {
		return "", "", false
	}
	merged := mergeMediaPolicyKeys(codeKey, codeOK, msgKey, msgOK)
	return formatMediaPolicyMessage(merged, zh), canonicalMediaPolicyCode(merged), true
}

// IsUpstreamMediaPolicyError reports whether errCode or raw identifies a known
// upstream media policy/moderation rejection.
func IsUpstreamMediaPolicyError(errCode, raw string) bool {
	_, _, ok := TranslateUpstreamMediaPolicyErrorWithCode(errCode, raw, true)
	return ok
}

func parseMediaPolicyCode(code string) (mediaPolicyKey, bool) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return mediaPolicyKey{}, false
	}
	if m := policyArkCodePattern.FindStringSubmatch(trimmed); len(m) == 4 {
		media := strings.ToLower(m[2])
		if media == "" {
			media = "media"
		}
		return mediaPolicyKey{direction: strings.ToLower(m[1]), media: media, cause: strings.ToLower(m[3])}, true
	}
	if m := policyCopyrightCodePattern.FindStringSubmatch(trimmed); len(m) == 3 {
		return mediaPolicyKey{direction: strings.ToLower(m[1]), media: strings.ToLower(m[2]), cause: "policyviolation"}, true
	}
	if m := policySensitiveCodePattern.FindStringSubmatch(trimmed); len(m) == 3 {
		return mediaPolicyKey{direction: strings.ToLower(m[1]), media: strings.ToLower(m[2]), cause: ""}, true
	}
	switch strings.ToLower(trimmed) {
	case "invalidparameter.violationcontent",
		"invalidparameter.voilationcontent",
		"contentviolated",
		"contentmoderationfailed",
		"failedoperation.contentmoderationfailed",
		"contentreviewfailed",
		"failedoperation.contentreviewfailed",
		"contentauditfailed",
		"failedoperation.contentauditfailed",
		"datainspectionfailed",
		"sensitivecontentdetected":
		return mediaPolicyKey{direction: "", media: "media", cause: ""}, true
	case "ipinfringementsuspect":
		return mediaPolicyKey{direction: "", media: "media", cause: "policyviolation"}, true
	case "facedetectionsuspect":
		return mediaPolicyKey{direction: "input", media: "media", cause: "privacyinformation"}, true
	}
	return mediaPolicyKey{}, false
}

func parseAuditBlockMessage(lower string) (mediaPolicyKey, bool) {
	m := policyAuditBlockPattern.FindStringSubmatch(lower)
	if len(m) != 3 {
		return mediaPolicyKey{}, false
	}
	target := strings.TrimSpace(m[1])
	detail := strings.TrimSpace(m[2])
	direction, media := "output", "media"
	switch target {
	case "video_output", "output_video", "video":
		direction, media = "output", "video"
	case "audio_output", "output_audio", "audio":
		direction, media = "output", "audio"
	case "image_output", "output_image":
		direction, media = "output", "image"
	case "video_input", "input_video":
		direction, media = "input", "video"
	case "image_input", "input_image", "image":
		direction, media = "input", "image"
	case "audio_input", "input_audio":
		direction, media = "input", "audio"
	case "text", "prompt", "text_input", "input_text", "prompt_input", "input_prompt":
		direction, media = "input", "text"
	case "input":
		direction, media = "input", "media"
	}
	cause := ""
	switch {
	case policyCopyrightLabelPattern.MatchString(detail):
		cause = "policyviolation"
	case policyPrivacyLabelPattern.MatchString(detail):
		cause = "privacyinformation"
	case policyDeepFakeLabelPattern.MatchString(detail):
		cause = "deepfake"
	}
	return mediaPolicyKey{direction: direction, media: media, cause: cause}, true
}

func parseMediaPolicyMessage(raw string) (mediaPolicyKey, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return mediaPolicyKey{}, false
	}
	normalized := strings.TrimRight(strings.TrimSpace(StripGatewayRequestID(trimmed)), "。.")
	if k, ok := zhMediaPolicyLookup[normalized]; ok {
		return k, true
	}
	if k, ok := enMediaPolicyLookup[normalized]; ok {
		return k, true
	}
	if k, ok := parseMediaPolicyCode(trimmed); ok {
		return k, true
	}
	if policyAmbiguousSubjectPattern.MatchString(trimmed) {
		return mediaPolicyKey{}, false
	}
	lower := strings.ToLower(trimmed)
	if k, ok := parseAuditBlockMessage(lower); ok {
		return k, true
	}
	if m := policyGreenNetPattern.FindStringSubmatch(lower); len(m) == 3 && (m[1] != "" || m[2] != "") {
		media := m[1]
		if media == "prompt" {
			media = "text"
		}
		if media == "" {
			media = "media"
		}
		direction := m[2]
		if direction == "" {
			if media == "text" {
				direction = "input"
			} else {
				direction = "output"
			}
		}
		return mediaPolicyKey{direction: direction, media: media}, true
	}
	if strings.Contains(lower, "check input text security failed") {
		return mediaPolicyKey{direction: "input", media: "text"}, true
	}
	var cause string
	switch {
	case strings.Contains(lower, "copyright restrictions"):
		cause = "policyviolation"
	case policyRealPersonPattern.MatchString(lower):
		cause = "privacyinformation"
	case strings.Contains(lower, "counterfeit documents or credentials"):
		cause = "deepfake"
	}
	if m := policySubjectPattern.FindStringSubmatch(lower); len(m) == 3 && policySignalPattern.MatchString(lower) {
		direction := m[1]
		if direction == "reference" {
			direction = "input"
		}
		media := m[2]
		if media == "prompt" {
			media = "text"
		}
		return mediaPolicyKey{direction: direction, media: media, cause: cause}, true
	}
	if m := policyGenericSubjectPattern.FindStringSubmatch(lower); len(m) == 2 && policySignalPattern.MatchString(lower) {
		return mediaPolicyKey{direction: m[1], media: "media", cause: cause}, true
	}
	return mediaPolicyKey{}, false
}

func mergeMediaPolicyKeys(codeKey mediaPolicyKey, codeOK bool, msgKey mediaPolicyKey, msgOK bool) mediaPolicyKey {
	var merged mediaPolicyKey
	switch {
	case !codeOK:
		merged = msgKey
	case !msgOK:
		merged = codeKey
	default:
		direction := codeKey.direction
		if direction == "" {
			direction = msgKey.direction
		}
		media := codeKey.media
		if (media == "" || media == "media") && msgKey.media != "" && msgKey.media != "media" {
			media = msgKey.media
		} else if media == "" {
			media = msgKey.media
		}
		cause := codeKey.cause
		if cause == "" {
			cause = msgKey.cause
		}
		merged = mediaPolicyKey{direction: direction, media: media, cause: cause}
	}
	if merged.direction == "" {
		merged.direction = "output"
	}
	if merged.media == "" {
		merged.media = "media"
	}
	return merged
}

func canonicalMediaPolicyCode(k mediaPolicyKey) string {
	dirCap := "Input"
	if k.direction == "output" {
		dirCap = "Output"
	}
	if k.media == "media" || k.media == "" {
		switch k.cause {
		case "policyviolation":
			return dirCap + "MediaCopyrightRestricted"
		case "privacyinformation":
			return dirCap + "SensitiveContentDetected.PrivacyInformation"
		case "deepfake":
			return dirCap + "SensitiveContentDetected.DeepFake"
		}
		return dirCap + "MediaSensitiveContent"
	}
	mediaCap := map[string]string{"text": "Text", "image": "Image", "video": "Video", "audio": "Audio"}[k.media]
	if mediaCap == "" {
		return dirCap + "MediaSensitiveContent"
	}
	suffix := ""
	switch k.cause {
	case "policyviolation":
		suffix = ".PolicyViolation"
	case "privacyinformation":
		suffix = ".PrivacyInformation"
	case "deepfake":
		suffix = ".DeepFake"
	}
	return dirCap + mediaCap + "SensitiveContentDetected" + suffix
}

func policyLabel(k mediaPolicyKey, zh bool) string {
	if zh {
		if k.direction == "output" {
			if label := zhPolicyOutputLabels[k.media]; label != "" {
				return label
			}
			return "生成结果"
		}
		if label := zhPolicyInputLabels[k.media]; label != "" {
			return label
		}
		return "参考素材"
	}
	if k.direction == "output" {
		if label := enPolicyOutputLabels[k.media]; label != "" {
			return label
		}
		return "Generated output"
	}
	if label := enPolicyInputLabels[k.media]; label != "" {
		return label
	}
	return "Reference media"
}

func formatMediaPolicyMessage(k mediaPolicyKey, zh bool) string {
	label := policyLabel(k, zh)
	if !zh {
		return formatMediaPolicyMessageEn(k, label)
	}
	reason := label + "未通过内容安全审核"
	action := "请检查并更换" + label + "后重新生成"
	if k.direction == "output" {
		if k.media == "media" {
			action = "请调整提示词或参考素材后重新生成"
		} else {
			action = "请调整提示词；如使用了参考素材，请检查并更换后重新生成"
		}
	} else if k.media == "text" {
		action = "请调整提示词后重新生成"
	}
	switch k.cause {
	// In the Ark code family .PolicyViolation denotes copyright (matched as a prefix
	// by downstream clients), whereas .PrivacyInformation denotes likeness.
	case "policyviolation":
		reason = label + "未通过上游版权审核"
		if k.direction == "output" && k.media == "audio" {
			action = "请调整音乐或音频相关提示词；如使用了参考音频，请检查并更换后重新生成"
		}
	case "privacyinformation":
		reason = label + "未通过隐私审核"
		if k.direction == "input" && (k.media == "image" || k.media == "video" || k.media == "media") {
			reason = label + "疑似包含真人形象，该模型拒绝生成"
		}
	case "deepfake":
		reason = label + "未通过伪造内容审核"
	}
	return reason + "。" + action + "。"
}

func formatMediaPolicyMessageEn(k mediaPolicyKey, label string) string {
	target := strings.ToLower(label)
	if k.media == "media" || k.media == "" {
		target = "asset"
	}
	switch k.cause {
	case "policyviolation":
		if k.direction == "output" {
			if k.media == "audio" {
				return "Generated audio did not pass upstream copyright review. Please adjust music or audio prompts, or replace any reference audio and try again"
			}
			return label + " did not pass upstream copyright review. Please adjust the prompt or replace any reference assets and try again"
		}
		if k.media == "text" {
			return "Input text did not pass upstream copyright review. Please adjust the prompt and try again"
		}
		return label + " triggered copyright or portrait restrictions. Please replace the " + target + " and try again"
	case "privacyinformation":
		if k.direction == "input" && (k.media == "image" || k.media == "video" || k.media == "media") {
			return label + " may contain a real person's likeness and was rejected by this model. Please replace the " + target + " and try again"
		}
		return label + " did not pass privacy review. Please adjust the input and try again"
	case "deepfake":
		if k.direction == "output" {
			return label + " did not pass synthetic content review. Please adjust the prompt or replace any reference assets and try again"
		}
		if k.media == "text" {
			return "Input text did not pass synthetic content review. Please adjust the prompt and try again"
		}
		return label + " did not pass synthetic content review. Please replace the " + target + " and try again"
	default:
		if k.direction == "output" {
			return label + " did not pass content safety review. Please adjust the prompt or replace any reference assets and try again"
		}
		if k.media == "text" {
			return "Input text did not pass content safety review. Please adjust the prompt and try again"
		}
		return label + " did not pass content safety review. Please replace the " + target + " and try again"
	}
}
