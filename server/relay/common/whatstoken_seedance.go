package common

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// IsWhatsTokenSeedance scopes provider quirks to the exact supplier hosts and
// both of its model naming schemes. Other Ark providers keep native behavior.
func IsWhatsTokenSeedance(baseURL, model string) bool {
	return IsWhatsTokenBaseURL(baseURL) && (strings.HasPrefix(model, "seedance-2.") || strings.HasPrefix(model, "seedance-2-"))
}

func IsWhatsTokenBaseURL(baseURL string) bool {
	u, err := url.Parse(baseURL)
	return err == nil && (strings.EqualFold(u.Hostname(), "whatstoken.ai") || strings.EqualFold(u.Hostname(), "www.whatstoken.ai"))
}

// WhatsTokenSeedanceRequestError describes measured incompatibilities, not a
// replacement for the public model's capability/pricing catalog. Admission and
// direct submissions share it so explicit false cannot be dropped to fit a route.
func WhatsTokenSeedanceRequestError(baseURL, model, resolution string, generateAudio *bool) error {
	if !IsWhatsTokenSeedance(baseURL, model) {
		return nil
	}
	switch model {
	case "seedance-2.0-self-developed", "seedance-2.0-self-developed-NSFW":
		if strings.EqualFold(strings.TrimSpace(resolution), "480p") {
			return fmt.Errorf("this upstream video model does not support 480p")
		}
	case "seedance-2.0-proxy":
		if generateAudio != nil && !*generateAudio {
			return fmt.Errorf("this upstream video model cannot disable generated audio")
		}
	}
	return nil
}

// Official Relay uses the normal Seedance parameter validation. Its public
// 480p/720p rates are consistent; 1080P/1080p contain conflicting prices.
// Keep opaque assets and caller-owned callbacks on their existing routes.
// Selection and the final mapped body share this supplier-specific check.
func WhatsTokenOfficialRelayRequestError(baseURL, model string, eff SeedanceEffective, managedCallback string) error {
	if !IsWhatsTokenBaseURL(baseURL) || model != "seedance-2.5-official-relay" {
		return nil
	}
	allowed := eff.Resolution == nil || *eff.Resolution == "480p" || *eff.Resolution == "720p"
	if eff.CallbackURL != nil && *eff.CallbackURL != "" && (*eff.CallbackURL != managedCallback || managedCallback == "") {
		allowed = false
	}
	for _, item := range eff.Items {
		switch item["type"] {
		case "text":
		case "image_url", "video_url", "audio_url":
			kind, _ := item["type"].(string)
			media, _ := item[kind].(map[string]any)
			source, _ := media["url"].(string)
			u, err := url.Parse(source)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" {
				allowed = false
			}
		default:
			allowed = false
		}
	}
	if !allowed {
		return fmt.Errorf("this video channel currently supports 480p/720p with public HTTPS references")
	}
	return nil
}

const (
	seedanceMediaDownloadFailedPrefix = "[Failed to download media from the provided URL."
	seedanceMediaConvertFailedPrefix  = "素材转换失败:"
	seedanceMediaConvertFailedPrefixZ = "素材转换失败："
	seedanceUnsupportedMediaPrefix    = "[Unsupported media format.]"
	seedanceMediaProcessTimeoutPrefix = "素材处理超时"
	seedanceUpstreamCreateFailedPref  = "上游创建任务失败:"
	seedanceUpstreamCreateFailedPrefZ = "上游创建任务失败："
	seedanceInputModerationPrefix     = "The request failed because the input "
	seedanceOutputModerationPrefix    = "The request failed because the output "
	seedanceInvalidImageURLPrefix     = "Please input the ImageURL that can be retrieved"

	seedanceErrCodeMediaDownload     = "media_download_failed"
	seedanceErrCodeMediaConvert      = "media_convert_failed"
	seedanceErrCodeUnsupportedMedia  = "unsupported_media_format"
	seedanceErrCodeMediaTimeout      = "media_process_timeout"
	seedanceErrCodeUpstreamCreate    = "upstream_create_failed"
	seedanceErrCodeContentModeration = "content_moderation_failed"
	seedanceErrCodeInvalidParameter  = "invalid_parameter"
)

var (
	pollReasonURLPattern    = regexp.MustCompile(`(?i)https?://[^\s"'<>)\]]+`)
	pollReasonMultiSpacePat = regexp.MustCompile(`\s{2,}`)
	pollReasonEscapedSlash  = strings.NewReplacer(`\/`, `/`, `\u002f`, `/`, `\u002F`, `/`)
)

// SanitizePollFailureReason removes embedded http(s) URLs (including JSON
// backslash-escaped or fullwidth-colon-glued URLs) from an upstream failure
// reason so internal capability URLs or presigned asset links are never
// persisted in task.FailReason, task.Data, or public error payloads.
func SanitizePollFailureReason(msg string) string {
	trimmed := strings.TrimSpace(msg)
	if !strings.Contains(strings.ToLower(trimmed), "http") {
		return trimmed
	}
	normalized := pollReasonEscapedSlash.Replace(trimmed)
	if !pollReasonURLPattern.MatchString(normalized) {
		return trimmed
	}
	cleaned := pollReasonURLPattern.ReplaceAllString(normalized, "")
	cleaned = pollReasonMultiSpacePat.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.TrimRight(cleaned, ":：,;([ ")
	return strings.TrimSpace(cleaned)
}

// ParseWhatsTokenPollRejection recognizes terminal task-level rejections that
// WhatsToken returns as HTTP 200 plain text or error-only JSON on task queries.
// Account errors, rate limits, internal errors, and "task not found" responses
// return ok=false so the caller retains the pending task.
func ParseWhatsTokenPollRejection(errCode, errType, errMsg string) (code, reason string, ok bool) {
	trimmedCode := strings.TrimSpace(errCode)
	trimmedMsg := strings.TrimSpace(errMsg)

	if kind := whatsTokenPollErrorType(trimmedCode, errType); kind != "" && kind != "invalid_request_error" {
		return "", "", false
	}

	var fallbackCode string
	switch {
	case strings.Contains(trimmedCode, "SensitiveContentDetected"),
		trimmedCode == "DataInspectionFailed",
		trimmedCode == "IPInfringementSuspect":
		fallbackCode = trimmedCode
	case strings.HasPrefix(trimmedMsg, seedanceMediaDownloadFailedPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败: "+seedanceMediaDownloadFailedPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败："+seedanceMediaDownloadFailedPrefix):
		fallbackCode = seedanceErrCodeMediaDownload
	case strings.HasPrefix(trimmedMsg, seedanceUnsupportedMediaPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败: "+seedanceUnsupportedMediaPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败："+seedanceUnsupportedMediaPrefix):
		fallbackCode = seedanceErrCodeUnsupportedMedia
	case strings.HasPrefix(trimmedMsg, seedanceMediaProcessTimeoutPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败: "+seedanceMediaProcessTimeoutPrefix),
		strings.HasPrefix(trimmedMsg, "素材转换失败："+seedanceMediaProcessTimeoutPrefix):
		fallbackCode = seedanceErrCodeMediaTimeout
	case strings.HasPrefix(trimmedMsg, seedanceMediaConvertFailedPrefix),
		strings.HasPrefix(trimmedMsg, seedanceMediaConvertFailedPrefixZ):
		fallbackCode = seedanceErrCodeMediaConvert
	case strings.HasPrefix(trimmedMsg, seedanceUpstreamCreateFailedPref),
		strings.HasPrefix(trimmedMsg, seedanceUpstreamCreateFailedPrefZ):
		fallbackCode = seedanceErrCodeUpstreamCreate
	case strings.HasPrefix(trimmedMsg, seedanceInvalidImageURLPrefix):
		fallbackCode = seedanceErrCodeMediaDownload
	case strings.HasPrefix(trimmedMsg, seedanceInputModerationPrefix),
		strings.HasPrefix(trimmedMsg, seedanceOutputModerationPrefix):
		fallbackCode = seedanceErrCodeContentModeration
	case strings.HasPrefix(trimmedMsg, "The parameter ") && strings.Contains(trimmedMsg, "specified in the request is not valid"):
		fallbackCode = seedanceErrCodeInvalidParameter
	default:
		return "", "", false
	}

	code = trimmedCode
	if code == "" {
		code = fallbackCode
	}
	reason = SanitizePollFailureReason(trimmedMsg)
	if reason == "" {
		reason = "video task failed"
	}
	return code, reason, true
}
