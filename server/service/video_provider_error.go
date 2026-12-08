package service

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	core "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// videoProviderDiagnosticKey carries the provider's own rejection body so the
// operator-visible task record can keep it even when the caller receives our
// localized sentence.
// VideoProviderDiagnosticKey is the context key the relay uses to hand the
// provider's rejection body to the task record.
const VideoProviderDiagnosticKey = "video_provider_diagnostic"
const VideoProviderStatusKey = "video_provider_status"

// Only this verified provider/code means rejection before a task was created.
// Generic 5xx and transport failures must retain the uncertain-acceptance hold.
func VideoProviderExplicitlyUnavailable(baseURL string, status int, body []byte) bool {
	u, err := url.Parse(baseURL)
	if err != nil || status != 503 || (u.Hostname() != "www.whatstoken.ai" && u.Hostname() != "whatstoken.ai") {
		return false
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		ID     string `json:"id"`
		TaskID string `json:"task_id"`
	}
	return core.Unmarshal(body, &envelope) == nil && envelope.ID == "" && envelope.TaskID == "" && envelope.Error.Code == "model_temporarily_unavailable" && strings.Contains(envelope.Error.Message, "无可用线路")
}

// ManagedAudioExplicitlyRejected reports whether an upstream managed_audio
// HTTP 502 response body is a structured TokenHub upstream business rejection
// (code "502001" / type "CodeUpstreamError" or a non-zero MiniMax base_resp)
// with no audio payload or in-progress status. TokenHub wand audio routes are
// synchronous and wrap MiniMax business rejections (such as an invalid
// voice_id) in HTTP 502; generic 5xx/504/408 gateway timeouts remain unknown.
func ManagedAudioExplicitlyRejected(status int, body []byte) bool {
	if status != 502 && status != 500 {
		return false
	}
	var envelope struct {
		Code    int64  `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Audio  string `json:"audio"`
			Status int    `json:"status"`
		} `json:"data"`
		Output struct {
			Data string `json:"data"`
		} `json:"output"`
		Status   string `json:"status"`
		BaseResp struct {
			StatusCode int64  `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
		Error *struct {
			Code      string `json:"code"`
			Type      string `json:"type"`
			Message   string `json:"message"`
			MessageZH string `json:"message_zh"`
		} `json:"error"`
	}
	if core.Unmarshal(body, &envelope) != nil {
		return false
	}
	if strings.TrimSpace(envelope.Data.Audio) != "" || envelope.Data.Status != 0 || strings.TrimSpace(envelope.Output.Data) != "" || strings.EqualFold(strings.TrimSpace(envelope.Status), "completed") {
		return false
	}
	if status == 500 {
		return envelope.Code >= 40000000 && strings.TrimSpace(envelope.Message) != ""
	}
	if envelope.BaseResp.StatusCode != 0 {
		return true
	}
	return envelope.Error != nil &&
		strings.TrimSpace(envelope.Error.Code) == "502001" &&
		strings.TrimSpace(envelope.Error.Type) == "CodeUpstreamError" &&
		(strings.TrimSpace(envelope.Error.Message) != "" || strings.TrimSpace(envelope.Error.MessageZH) != "")
}

// videoProviderDiagnostic returns the provider's own words recorded for this
// request, if the relay captured them.
func videoProviderDiagnostic(c *gin.Context) string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.GetString(VideoProviderDiagnosticKey))
}

// VideoProviderErrorContext describes what the gateway already knows about the
// model's reference limits, so a rejection message quotes the model's real
// ceiling instead of a number the provider computed for this one request.
type VideoProviderErrorContext struct {
	VideoLimit int
	AudioLimit int
	ImageLimit int
	// ReferenceTotalSeconds is the configured ceiling on the sum of reference
	// material. Zero means the gateway has no configured value, so duration
	// rejections stay verbatim.
	ReferenceTotalSeconds int
}

// VideoProviderErrorContextFor resolves the configured limits for the submitted
// model. An unknown model returns a zero context, which keeps rejections verbatim.
func VideoProviderErrorContextFor(model string) VideoProviderErrorContext {
	spec, ok := ratio_setting.ConfiguredVideoModel(strings.TrimSpace(model))
	if !ok {
		return VideoProviderErrorContext{}
	}
	totalSeconds := spec.Videos.MaxTotalSeconds
	if spec.Audios.MaxTotalSeconds > 0 && (totalSeconds == 0 || spec.Audios.MaxTotalSeconds < totalSeconds) {
		totalSeconds = spec.Audios.MaxTotalSeconds
	}
	return VideoProviderErrorContext{
		VideoLimit:            spec.Videos.Max,
		AudioLimit:            spec.Audios.Max,
		ImageLimit:            spec.Images.Max,
		ReferenceTotalSeconds: int(totalSeconds),
	}
}

// VideoProviderErrorMessage turns a rejected provider response into one sentence a
// client can act on, in the language of the site the caller reached. A limit is
// quoted only from the gateway's own configuration, because the provider states
// the ceiling it derived for this one request.
//
// A rejection that this table does not recognize is deliberately not paraphrased:
// the raw body is returned so operators can see the provider's own words.
func VideoProviderErrorMessage(c *gin.Context, body []byte, limits VideoProviderErrorContext) (message string, translated bool) {
	raw := strings.TrimSpace(string(body))
	code := ""
	if parsedCode, parsedMsg := videoProviderErrorFields(raw); parsedCode != "" || parsedMsg != "" {
		code = parsedCode
		if parsedMsg != "" {
			raw = parsedMsg
		}
	}
	if message, ok := mediaValidationCopy(c, code, raw); ok {
		return message, true
	}
	for _, rule := range videoProviderErrorRules() {
		matches := rule.pattern.FindStringSubmatch(raw)
		if matches == nil {
			continue
		}
		if rendered, ok := rule.render(matches, limits); ok {
			if rendered.key != "" {
				return i18n.T(c, rendered.key, rendered.args), true
			}
			return rendered.text, true
		}
	}
	return strings.TrimSpace(string(body)), false
}

// videoProviderErrorFields extracts the provider's code and message so the
// returned text is not a whole JSON envelope. Supports OpenAI/Ark `error`,
// top-level `message`, and FastAPI/Higgsfield `detail` (string, object, or list).
func videoProviderErrorFields(body string) (code, message string) {
	if body == "" || body[0] != '{' {
		return "", ""
	}
	var envelope struct {
		Error struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Code    any    `json:"code"`
		Message string `json:"message"`
		Detail  any    `json:"detail"`
	}
	if err := core.UnmarshalJsonStr(body, &envelope); err != nil {
		return "", ""
	}
	code = videoProviderCodeString(envelope.Error.Code)
	if code == "" {
		code = videoProviderCodeString(envelope.Code)
	}
	message = strings.TrimSpace(envelope.Error.Message)
	if message == "" {
		message = strings.TrimSpace(envelope.Message)
	}
	if message == "" && envelope.Detail != nil {
		switch d := envelope.Detail.(type) {
		case string:
			message = strings.TrimSpace(d)
		case map[string]any:
			if code == "" {
				if c, ok := d["code"].(string); ok {
					code = strings.TrimSpace(c)
				}
			}
			if m, ok := d["message"].(string); ok && strings.TrimSpace(m) != "" {
				message = strings.TrimSpace(m)
			} else if m, ok := d["msg"].(string); ok {
				message = strings.TrimSpace(m)
			}
		case []any:
			parts := make([]string, 0, len(d))
			for _, item := range d {
				obj, ok := item.(map[string]any)
				if !ok {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						parts = append(parts, strings.TrimSpace(s))
					}
					continue
				}
				msg, _ := obj["msg"].(string)
				msg = strings.TrimSpace(msg)
				if msg == "" {
					msg, _ = obj["message"].(string)
					msg = strings.TrimSpace(msg)
				}
				if msg != "" {
					parts = append(parts, msg)
				}
			}
			message = strings.Join(parts, "; ")
		}
	}
	return code, message
}

func videoProviderCodeString(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v != 0 && v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
	case int:
		if v != 0 {
			return strconv.Itoa(v)
		}
	case int64:
		if v != 0 {
			return strconv.FormatInt(v, 10)
		}
	}
	return ""
}

// videoProviderMessage is either a localized key with arguments or literal copy for
// the cases where no customer wording is warranted.
type videoProviderMessage struct {
	key  string
	args map[string]any
	text string
}

type videoProviderErrorRule struct {
	pattern *regexp.Regexp
	// render returns false when the gateway cannot state this constraint
	// honestly, which leaves the provider's own body in place.
	render func(matches []string, limits VideoProviderErrorContext) (videoProviderMessage, bool)
}

func videoProviderErrorRules() []videoProviderErrorRule {
	return []videoProviderErrorRule{
		{
			pattern: regexp.MustCompile(`(?i)reference[_ ]audio\s+cannot\s+be\s+the\s+only\s+reference\s+input`),
			render: func(_ []string, _ VideoProviderErrorContext) (videoProviderMessage, bool) {
				return videoProviderMessage{key: i18n.MsgRelayVideoReferenceAudioNeedsMedia}, true
			},
		},
		{
			// The provider states the ceiling it derived for this request, which is
			// not the model's published limit, so the configured value is used.
			pattern: regexp.MustCompile(`(?i)(?:video|audio)\s+total\s+duration`),
			render: func(_ []string, limits VideoProviderErrorContext) (videoProviderMessage, bool) {
				if limits.ReferenceTotalSeconds <= 0 {
					return videoProviderMessage{}, false
				}
				return videoProviderMessage{
					key:  i18n.MsgRelayVideoReferenceDuration,
					args: map[string]any{"Seconds": limits.ReferenceTotalSeconds},
				}, true
			},
		},
		{
			pattern: regexp.MustCompile(`(?i)expected\s+at\s+most\s+([0-9]+)\s+video\s+(?:contents?|reference\s+inputs?)`),
			render:  videoProviderCountLimit(func(limits VideoProviderErrorContext) int { return limits.VideoLimit }, i18n.MsgRelayVideoReferenceCountVideos),
		},
		{
			pattern: regexp.MustCompile(`(?i)expected\s+at\s+most\s+([0-9]+)\s+audio\s+(?:contents?|reference\s+inputs?)`),
			render:  videoProviderCountLimit(func(limits VideoProviderErrorContext) int { return limits.AudioLimit }, i18n.MsgRelayVideoReferenceCountAudios),
		},
		{
			pattern: regexp.MustCompile(`(?i)expected\s+at\s+most\s+([0-9]+)\s+image\s+(?:contents?|reference\s+inputs?)`),
			render:  videoProviderCountLimit(func(limits VideoProviderErrorContext) int { return limits.ImageLimit }, i18n.MsgRelayVideoReferenceCountImages),
		},
		{
			pattern: regexp.MustCompile(`(?i)expected\s+at\s+most\s+one\s+text`),
			render: func(_ []string, _ VideoProviderErrorContext) (videoProviderMessage, bool) {
				return videoProviderMessage{key: i18n.MsgRelayVideoSingleTextPrompt}, true
			},
		},
	}
}

// The smaller of the provider's statement and the configured ceiling is still the
// binding constraint, so quoting it never overstates what the model accepts.
func videoProviderCountLimit(configured func(VideoProviderErrorContext) int, nounKey string) func([]string, VideoProviderErrorContext) (videoProviderMessage, bool) {
	return func(matches []string, limits VideoProviderErrorContext) (videoProviderMessage, bool) {
		limit := 0
		if len(matches) > 1 {
			if parsed, err := strconv.Atoi(matches[1]); err == nil {
				limit = parsed
			}
		}
		if declared := configured(limits); declared > 0 && (limit == 0 || declared < limit) {
			limit = declared
		}
		if limit <= 0 {
			return videoProviderMessage{}, false
		}
		return videoProviderMessage{key: nounKey, args: map[string]any{"Limit": limit}}, true
	}
}
