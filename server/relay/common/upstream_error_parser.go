package common

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

// UpstreamErrorCandidate represents one message/field extracted from an upstream
// JSON or text error payload, optionally paired with FastAPI `detail[].loc` hints.
type UpstreamErrorCandidate struct {
	Text          string
	LocIsImage    bool
	LocIsExcluded bool
	LocField      string
	LocSlot       int
	LocFromArray  bool
}

// UpstreamEnvelope holds all structured fields unwrapped from any supported
// upstream JSON envelope (OpenAI, Volcengine Ark, BytePlus, Tencent VOD/MPS,
// Tencent TokenHub, Google Gemini, MiniMax, DashScope, Kling, fal.ai/FastAPI).
type UpstreamEnvelope struct {
	PrimaryMessage string
	Code           string
	SubCode        string
	Type           string
	Source         string
	Vendor         string
	RequestID      string
	TaskID         string
	HTTPStatus     int
	SafeToRetry    *bool
	Metadata       json.RawMessage
	Candidates     []UpstreamErrorCandidate
}

var (
	tokenHubBusinessMsgPattern = regexp.MustCompile(`(?i)\btype\s*:\s*business\b(?:[^,\n]*,\s*code\s*:\s*([A-Za-z0-9._-]+))?(?:[^,\n]*,\s*msg\s*:\s*(.+))?$`)
	vodWrappedHTTPCodePattern  = regexp.MustCompile(`(?i)\bhttp_code\s*:\s*(\d{3})\b`)
	vodWrappedCodePattern      = regexp.MustCompile(`(?i)\bcode\s*:\s*([A-Za-z0-9._-]+)`)
)

// EnvelopeCodeString normalizes a JSON string or integer error code into a
// trimmed string, ignoring zero / nil values.
func EnvelopeCodeString(raw any) string {
	switch v := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || trimmed == "0" {
			return ""
		}
		return trimmed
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
	case json.Number:
		if n, err := v.Int64(); err == nil && n != 0 {
			return strconv.FormatInt(n, 10)
		}
	}
	return ""
}

// UnwrapUpstreamEnvelope parses a JSON or wrapped text error payload into a
// canonical UpstreamEnvelope without losing numeric codes, Tencent VOD
// `Response.Error`, TokenHub fields, MiniMax `base_resp`, or FastAPI `detail`.
func UnwrapUpstreamEnvelope(raw string) UpstreamEnvelope {
	var out UpstreamEnvelope
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return out
	}
	if !strings.HasPrefix(msg, "{") {
		if inner, httpStatus, wrapped := unwrapH3GatewayHTTPError(msg); wrapped && inner != "" {
			if m := h3GatewayUpstreamHTTPPattern.FindStringSubmatch(msg); len(m) == 3 {
				body := strings.TrimSpace(m[2])
				if strings.HasPrefix(body, "{") {
					nested := UnwrapUpstreamEnvelope(body)
					if nested.HTTPStatus == 0 && httpStatus > 0 {
						nested.HTTPStatus = httpStatus
					}
					return nested
				}
			}
		}
		out.PrimaryMessage = msg
		out.Candidates = []UpstreamErrorCandidate{{Text: msg}}
		unwrapNestedErrorText(&out, msg)
		return out
	}

	var envelope struct {
		Error struct {
			Code           any             `json:"code"`
			Type           string          `json:"type"`
			Message        string          `json:"message"`
			MessageZH      string          `json:"message_zh"`
			Source         string          `json:"source"`
			UpstreamCode   any             `json:"upstream_code"`
			UpstreamStatus int             `json:"upstream_status"`
			RequestID      string          `json:"request_id"`
			Status         string          `json:"status"`
			SafeToRetry    *bool           `json:"safe_to_retry"`
			Metadata       json.RawMessage `json:"metadata"`
		} `json:"error"`
		BaseResp struct {
			StatusCode any    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
		Response struct {
			RequestID string `json:"RequestId"`
			Error     struct {
				Code    any    `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
		Code      any    `json:"code"`
		ErrCode   any    `json:"err_code"`
		Message   string `json:"message"`
		Msg       string `json:"msg"`
		Reason    string `json:"reason"`
		RequestID string `json:"request_id"`
		TaskID    string `json:"task_id"`
		Detail    any    `json:"detail"`
	}
	if appcommon.UnmarshalJsonStr(msg, &envelope) != nil {
		out.PrimaryMessage = msg
		out.Candidates = []UpstreamErrorCandidate{{Text: msg}}
		return out
	}

	for _, c := range []any{
		envelope.Error.Code,
		envelope.Error.UpstreamCode,
		envelope.Code,
		envelope.ErrCode,
		envelope.Response.Error.Code,
		envelope.BaseResp.StatusCode,
	} {
		if code := EnvelopeCodeString(c); code != "" {
			if out.Code == "" {
				out.Code = code
			} else if out.SubCode == "" && code != out.Code {
				out.SubCode = code
			}
		}
	}
	if sub := EnvelopeCodeString(envelope.Error.UpstreamCode); sub != "" && sub != out.Code {
		out.SubCode = sub
	}
	out.Type = firstNonEmptyTrimmed(envelope.Error.Type, envelope.Error.Status)
	out.Source = strings.TrimSpace(envelope.Error.Source)
	switch {
	case EnvelopeCodeString(envelope.BaseResp.StatusCode) != "" || strings.TrimSpace(envelope.BaseResp.StatusMsg) != "":
		out.Vendor = "minimax"
	case EnvelopeCodeString(envelope.Response.Error.Code) != "" || strings.TrimSpace(envelope.Response.RequestID) != "":
		out.Vendor = "vod"
	case strings.TrimSpace(envelope.Error.Source) != "" || EnvelopeCodeString(envelope.Error.UpstreamCode) != "":
		out.Vendor = "tokenhub"
	}
	out.HTTPStatus = envelope.Error.UpstreamStatus
	out.RequestID = firstNonEmptyTrimmed(envelope.Error.RequestID, envelope.RequestID, envelope.Response.RequestID)
	out.TaskID = strings.TrimSpace(envelope.TaskID)
	out.SafeToRetry = envelope.Error.SafeToRetry
	if len(envelope.Error.Metadata) > 0 {
		out.Metadata = envelope.Error.Metadata
	}

	var detailStr string
	switch d := envelope.Detail.(type) {
	case string:
		detailStr = strings.TrimSpace(d)
	case map[string]any:
		if out.Code == "" {
			out.Code = firstNonEmptyTrimmed(EnvelopeCodeString(d["code"]), EnvelopeCodeString(d["type"]))
		}
		detailStr = firstNonEmptyTrimmed(envelopeStringField(d["message"]), envelopeStringField(d["msg"]))
	case []any:
		parts := make([]string, 0, len(d))
		for _, item := range d {
			if m, ok := item.(map[string]any); ok {
				s := firstNonEmptyTrimmed(envelopeStringField(m["msg"]), envelopeStringField(m["message"]))
				if s != "" {
					if out.Code == "" {
						out.Code = firstNonEmptyTrimmed(EnvelopeCodeString(m["type"]), EnvelopeCodeString(m["code"]))
					}
					isImg, isExcl, field, slot, fromArr := classifyFastAPILoc(m["loc"])
					out.Candidates = append(out.Candidates, UpstreamErrorCandidate{
						Text:          s,
						LocIsImage:    isImg,
						LocIsExcluded: isExcl,
						LocField:      field,
						LocSlot:       slot,
						LocFromArray:  fromArr,
					})
					parts = append(parts, s)
				}
			} else if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out.Candidates = append(out.Candidates, UpstreamErrorCandidate{Text: strings.TrimSpace(s)})
				parts = append(parts, strings.TrimSpace(s))
			}
		}
		if len(parts) > 0 {
			detailStr = strings.Join(parts, "; ")
		}
	}

	for _, field := range []string{
		envelope.Error.Message,
		envelope.Error.MessageZH,
		envelope.Message,
		envelope.Msg,
		envelope.Reason,
		detailStr,
		envelope.BaseResp.StatusMsg,
		envelope.Response.Error.Message,
	} {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			if out.PrimaryMessage == "" {
				out.PrimaryMessage = trimmed
			}
			out.Candidates = append(out.Candidates, UpstreamErrorCandidate{Text: trimmed})
		}
	}
	if status := strings.TrimSpace(envelope.Error.Status); isUpperSemanticStatus(status) {
		// Gemini puts semantic codes like IMAGE_SAFETY / RESOURCE_EXHAUSTED on
		// error.status alongside numeric HTTP codes like 400 / 429 on error.code.
		if out.Code == "" || isHTTPStatusCodeString(out.Code) {
			if out.HTTPStatus == 0 && isHTTPStatusCodeString(out.Code) {
				if parsed, err := strconv.Atoi(out.Code); err == nil {
					out.HTTPStatus = parsed
				}
			}
			out.Code = status
		} else if out.SubCode == "" && status != out.Code {
			out.SubCode = status
		}
	}
	if out.PrimaryMessage == "" {
		if len(out.Candidates) > 0 {
			out.PrimaryMessage = out.Candidates[0].Text
		} else {
			out.PrimaryMessage = msg
		}
	}
	if len(out.Candidates) == 0 {
		out.Candidates = []UpstreamErrorCandidate{{Text: out.PrimaryMessage}}
	}
	unwrapNestedErrorText(&out, out.PrimaryMessage)
	return out
}

func isHTTPStatusCodeString(s string) bool {
	if len(s) != 3 {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 100 && n <= 599
}

func isUpperSemanticStatus(s string) bool {
	if s == "" {
		return false
	}
	hasUpper := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case (r >= '0' && r <= '9') || r == '_':
		default:
			return false
		}
	}
	return hasUpper
}

func envelopeStringField(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func unwrapNestedErrorText(env *UpstreamEnvelope, text string) {
	if env == nil || strings.TrimSpace(text) == "" {
		return
	}
	if m := tokenHubBusinessMsgPattern.FindStringSubmatch(text); len(m) >= 2 {
		if env.SubCode == "" && strings.TrimSpace(m[1]) != "" {
			env.SubCode = strings.TrimSpace(m[1])
		}
		if env.Source == "" {
			env.Source = "tokenhub_business"
		}
	}
	if m := vodWrappedCodePattern.FindStringSubmatch(text); len(m) == 2 {
		if c := strings.TrimSpace(m[1]); c != "" && env.SubCode == "" {
			env.SubCode = c
		}
	}
	if env.HTTPStatus == 0 {
		if m := vodWrappedHTTPCodePattern.FindStringSubmatch(text); len(m) == 2 {
			if code, err := strconv.Atoi(m[1]); err == nil {
				env.HTTPStatus = code
			}
		}
	}
}

// CanonicalClassifyInput supplies raw upstream facts to ClassifyCanonicalError.
type CanonicalClassifyInput struct {
	Provider           string
	HTTPStatus         int
	Code               string
	SubCode            string
	RawMessage         string
	Slots              []ReferenceMediaSlot
	MediaKinds         []string
	PreSendProven      bool
	InFlightDispatched bool
	TerminalNoOutput   bool
	UpstreamTaskID     string
	UpstreamRequestID  string
}

// IsTokenHubBusinessPolicyRejection reports whether raw contains TokenHub's
// "type:business" marker together with a recognized policy/moderation rejection
// (either structured via TranslateUpstreamMediaPolicyErrorWithCode or generic
// policy phrasing such as "violates policy" / "sensitive content").
func IsTokenHubBusinessPolicyRejection(raw string) bool {
	_, ok := ParseTokenHubBusinessPolicy(raw)
	return ok
}

// ParseTokenHubBusinessPolicy extracts canonical policy details when raw is a
// TokenHub "type:business" policy/moderation rejection.
func ParseTokenHubBusinessPolicy(raw string) (types.MediaPolicyDetail, bool) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if !strings.Contains(lower, "type:business") {
		return types.MediaPolicyDetail{}, false
	}
	if key, ok := parseMediaPolicyMessage(raw); ok {
		return types.MediaPolicyDetail{Direction: key.direction, Media: key.media, Cause: key.cause}, true
	}
	if hasGenericContentPolicySignal(lower) {
		return types.MediaPolicyDetail{Direction: "input", Media: "text", Cause: ""}, true
	}
	return types.MediaPolicyDetail{}, false
}

func hasGenericContentPolicySignal(lower string) bool {
	return strings.Contains(lower, "violates policy") ||
		strings.Contains(lower, "policy violation") ||
		strings.Contains(lower, "policy_violation") ||
		strings.Contains(lower, "content moderation") ||
		strings.Contains(lower, "content_policy_violation") ||
		strings.Contains(lower, "moderation_blocked") ||
		strings.Contains(lower, "sensitive content") ||
		strings.Contains(lower, "sensitive_content") ||
		strings.Contains(lower, "content safety") ||
		strings.Contains(lower, "safety policy")
}

// ClassifyCanonicalError runs Stage 1 normalization: unwrap envelopes, enforce
// strict Specific > Generic precedence (media constraints & policy BEFORE
// generic 5xx / internal / download wrappers), and attach explicit Certainty.
func ClassifyCanonicalError(in CanonicalClassifyInput) *types.CanonicalError {
	rawTrimmed := strings.TrimSpace(in.RawMessage)
	env := UnwrapUpstreamEnvelope(rawTrimmed)
	msg := env.PrimaryMessage
	if msg == "" {
		msg = rawTrimmed
	}
	code := firstNonEmptyTrimmed(in.Code, env.Code)
	subCode := firstNonEmptyTrimmed(in.SubCode, env.SubCode)
	effStatus := in.HTTPStatus
	if effStatus == 0 && env.HTTPStatus != 0 {
		effStatus = env.HTTPStatus
	}
	effectiveProvider := strings.ToLower(strings.TrimSpace(firstNonEmptyTrimmed(in.Provider, env.Vendor)))

	out := &types.CanonicalError{
		Provider:           effectiveProvider,
		UpstreamHTTPStatus: effStatus,
		UpstreamCode:       code,
		UpstreamSubCode:    subCode,
		UpstreamMessage:    msg,
		UpstreamSource:     env.Source,
		UpstreamTaskID:     firstNonEmptyTrimmed(in.UpstreamTaskID, env.TaskID),
		UpstreamRequestID:  firstNonEmptyTrimmed(in.UpstreamRequestID, env.RequestID),
		Certainty:          baselineCertainty(in, effStatus),
	}

	strippedMsg, wrapperCode, _ := stripTaskFailureWrappers(msg)
	if strings.TrimSpace(strippedMsg) != "" {
		msg = strings.TrimSpace(strippedMsg)
	}
	if (isPlaceholderTaskErrorCode(code) || code == "") && wrapperCode != "" {
		code = wrapperCode
	}
	lowerMsg := strings.ToLower(msg)
	lowerCode := strings.ToLower(code)
	lowerSub := strings.ToLower(subCode)
	lowerRaw := strings.ToLower(rawTrimmed)

	// Stage 1.1: Pre-send transport proof (dial / TLS handshake before wire POST)
	if in.PreSendProven && in.HTTPStatus == 0 {
		out.Kind = types.ErrKindUpstreamTransport
		out.Certainty = types.CertaintyPreSend
		out.Retryable = true
		out.PublicCode = string(types.ErrorCodeDoRequestFailed)
		return out
	}

	// Stage 1.2a: Explicit media constraints (dimensions, aspect, pixels, duration, format/MIME).
	// Runs BEFORE download signal detection and BEFORE generic 5xx/Internal wrappers.
	if cls := ClassifyUpstreamReferenceDownload(code, msg, in.Slots); cls.MatchedSlot != nil {
		out.Slot = &types.MediaSlotAttribution{
			Kind:    cls.MatchedSlot.Kind,
			Ordinal: cls.MatchedSlot.Ordinal,
		}
	}
	if zhCopy, normCode, ok := NormalizeWan3MediaError(msg, code, in.MediaKinds, true); ok {
		enCopy, _, _ := NormalizeWan3MediaError(msg, code, in.MediaKinds, false)
		assignMediaOrDownloadKind(out, normCode, zhCopy, enCopy)
		return out
	}
	slotLabelZh := ""
	slotLabelEn := ""
	if out.Slot != nil {
		slot := ReferenceMediaSlot{Kind: out.Slot.Kind, Ordinal: out.Slot.Ordinal}
		slotLabelZh = referenceMediaSlotLabel(&slot, true)
		slotLabelEn = referenceMediaSlotLabel(&slot, false)
	}
	if zhCopy, normCode, ok := NormalizeImageConstraintUpstreamError(msg, code, slotLabelZh, true); ok {
		enCopy, _, _ := NormalizeImageConstraintUpstreamError(msg, code, slotLabelEn, false)
		assignMediaOrDownloadKind(out, normCode, zhCopy, enCopy)
		return out
	}
	if HasExplicitImageConstraintError(msg) || HasExplicitImageConstraintError(lowerRaw) || lowerSub == "unsupported_file_mimetype" || lowerCode == "invalid_image_format" || lowerCode == "invalidparameter.unsupportedimageformat" || lowerCode == "invalidparameter.mediaformat" {
		out.Kind = types.ErrKindMediaConstraint
		out.PublicCode = "InvalidParameter"
		out.PublicMessageZH = "参考素材格式不受支持或图片文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/WebP）后重试"
		out.PublicMessageEN = "The reference media has an unsupported format or corrupted data; no charge was incurred, please re-export (PNG/JPG/WebP recommended) and retry"
		if out.Slot != nil && slotLabelZh != "" {
			out.PublicMessageZH = slotLabelZh + "格式不受支持或图片文件已损坏，本次未扣费，请重新导出（推荐 PNG/JPG/WebP）后重试"
			out.PublicMessageEN = slotLabelEn + " has an unsupported format or corrupted data; no charge was incurred, please re-export (PNG/JPG/WebP recommended) and retry"
		}
		return out
	}

	// Stage 1.2b: Content policy / safety / copyright / likeness (Specific BEFORE generic 502 / InternalError).
	if policyDetail, ok := ParseTokenHubBusinessPolicy(rawTrimmed); ok {
		k := mediaPolicyKey{direction: policyDetail.Direction, media: policyDetail.Media, cause: policyDetail.Cause}
		out.Kind = types.ErrKindContentPolicy
		out.Certainty = types.CertaintyDefiniteRejection
		out.Policy = &policyDetail
		out.PublicCode = canonicalMediaPolicyCode(k)
		out.PublicMessageZH = formatMediaPolicyMessage(k, true)
		out.PublicMessageEN = formatMediaPolicyMessage(k, false)
		return out
	}
	if detail, normCode, zhCopy, enCopy, ok := classifyProviderPolicy(effectiveProvider, code, subCode, msg, lowerMsg, lowerCode, lowerSub); ok {
		out.Kind = types.ErrKindContentPolicy
		out.Policy = &detail
		out.PublicCode = normCode
		out.PublicMessageZH = zhCopy
		out.PublicMessageEN = enCopy
		return out
	}

	// Stage 1.2c: Specific parameter / voice / model unavailability rejections.
	if zhCopy, normCode, ok := NormalizeProviderOrLifecycleTaskError(msg, firstNonEmptyTrimmed(subCode, code), true); ok {
		enCopy, _, _ := NormalizeProviderOrLifecycleTaskError(msg, firstNonEmptyTrimmed(subCode, code), false)
		out.PublicCode = normCode
		out.PublicMessageZH = zhCopy
		out.PublicMessageEN = enCopy
		switch normCode {
		case "invalid_voice":
			out.Kind = types.ErrKindInvalidVoice
		case "upstream_crowded":
			out.Kind = types.ErrKindUpstreamCapacity
			out.Retryable = out.Certainty.CanSafelyRefund()
			out.IsGenericTemplate = true
		case "model_unavailable":
			out.Kind = types.ErrKindModelUnavailable
			out.Retryable = out.Certainty.CanSafelyRefund()
		case "InvalidParameter":
			out.Kind = types.ErrKindLocalValidation
		case "upstream_rejected":
			out.Kind = types.ErrKindLocalValidation
			out.IsGenericTemplate = true
		case "invalid_reference_media":
			out.Kind = types.ErrKindMediaConstraint
		case "media_download_failed":
			out.Kind = types.ErrKindMediaDownload
		case "media_download_timeout":
			out.Kind = types.ErrKindMediaDownloadTime
		case "submission_interrupted", "provider_restarted", "provider_acceptance_timeout", "video_submission_not_started":
			out.Kind = types.ErrKindResultUnknown
			// Never upgrade a dispatched/5xx/408/2xx response to refundable based on raw text.
			if in.TerminalNoOutput {
				out.Certainty = types.CertaintyTerminalNoOutput
			}
			out.IsGenericTemplate = true
		default:
			out.Kind = types.ErrKindUpstreamInternal
			out.IsGenericTemplate = true
		}
		return out
	}

	// Stage 1.2d: Reference media input download timeout / failure (post-constraints, post-policy).
	if cls := ClassifyUpstreamReferenceDownload(code, msg, in.Slots); cls.IsDownloadTimeout || cls.IsDownloadFailure {
		zhCopy, normCode, ok := FormatUpstreamImageReferenceError(code, msg, in.Slots, true)
		enCopy, _, _ := FormatUpstreamImageReferenceError(code, msg, in.Slots, false)
		if ok {
			out.PublicCode = normCode
			out.PublicMessageZH = zhCopy
			out.PublicMessageEN = enCopy
			if cls.IsDownloadTimeout {
				out.Kind = types.ErrKindMediaDownloadTime
			} else {
				out.Kind = types.ErrKindMediaDownload
			}
			return out
		}
	}

	// Stage 1.3a: Upstream capacity / rate limit / supplier balance.
	// Note: NEVER upgrade a 5xx/2xx/0 error to CertaintyDefiniteRejection or Retryable=true
	// based solely on substring matching (e.g., 502 polling text with "rate limit exceeded").
	if isCanonicalCapacitySignal(effectiveProvider, effStatus, lowerCode, lowerSub, lowerMsg, lowerRaw) {
		out.Kind = types.ErrKindUpstreamCapacity
		out.Retryable = out.Certainty.CanSafelyRefund()
		out.PublicCode = string(types.ErrorCodeUpstreamCrowded)
		out.IsGenericTemplate = true
		out.PublicMessageZH = CrowdedTaskPublicMessage
		out.PublicMessageEN = "The generation channel is currently busy; no charge was incurred, please retry later"
		return out
	}

	// Stage 1.3b: Upstream auth / supplier billing config (Kling 1000-1004, MiniMax 1004, TokenHub 401007, 401/403).
	if isCanonicalAuthSignal(effectiveProvider, effStatus, lowerCode, lowerSub, lowerMsg) {
		out.Kind = types.ErrKindUpstreamAuth
		if lowerCode == "401007" || lowerSub == "401007" || strings.Contains(lowerMsg, "未开启后付费") {
			out.Certainty = types.CertaintyDefiniteRejection
		}
		out.Retryable = out.Certainty.CanSafelyRefund()
		out.PublicCode = string(types.ErrorCodeUpstreamUnavailable)
		out.IsGenericTemplate = true
		return out
	}

	// Stage 1.4: Generic internal / timeout / unknown (preserve ambiguous certainty when dispatched).
	if in.HTTPStatus == 0 {
		out.Kind = types.ErrKindUpstreamTransport
	} else {
		out.Kind = types.ErrKindUpstreamInternal
	}
	out.PublicCode = string(types.ErrorCodeUpstreamError)
	out.IsGenericTemplate = true
	if in.TerminalNoOutput {
		out.Certainty = types.CertaintyTerminalNoOutput
	}
	return out
}

func baselineCertainty(in CanonicalClassifyInput, effStatus int) types.DeliveryCertainty {
	if in.PreSendProven {
		return types.CertaintyPreSend
	}
	if in.TerminalNoOutput {
		return types.CertaintyTerminalNoOutput
	}
	if in.HTTPStatus > 0 {
		return types.CanonicalCertaintyFromHTTPStatus(in.HTTPStatus)
	}
	if in.InFlightDispatched {
		return types.CertaintyAmbiguousInFlight
	}
	if effStatus > 0 {
		return types.CanonicalCertaintyFromHTTPStatus(effStatus)
	}
	return types.CertaintyUnknown
}

func assignMediaOrDownloadKind(out *types.CanonicalError, normCode, zhCopy, enCopy string) {
	out.PublicCode = normCode
	out.PublicMessageZH = zhCopy
	out.PublicMessageEN = enCopy
	switch normCode {
	case "media_download_timeout":
		out.Kind = types.ErrKindMediaDownloadTime
	case "media_download_failed":
		out.Kind = types.ErrKindMediaDownload
	case "content_policy_violation":
		out.Kind = types.ErrKindContentPolicy
	default:
		out.Kind = types.ErrKindMediaConstraint
	}
}

func isMiniMaxProvider(provider string) bool {
	return strings.Contains(provider, "minimax")
}

func isKlingProvider(provider string) bool {
	return strings.Contains(provider, "kling")
}

func isTokenHubOrMagiProvider(provider string) bool {
	return strings.Contains(provider, "tokenhub") || strings.Contains(provider, "magi")
}

func classifyProviderPolicy(provider, code, subCode, msg, lowerMsg, lowerCode, lowerSub string) (types.MediaPolicyDetail, string, string, string, bool) {
	// 1. Existing canonical policy mapper (Ark codes, audit block, subject+signal).
	effectiveCode := firstNonEmptyTrimmed(subCode, code)
	if zhMsg, outCode, ok := TranslateUpstreamMediaPolicyErrorWithCode(effectiveCode, msg, true); ok {
		enMsg, _, _ := TranslateUpstreamMediaPolicyErrorWithCode(effectiveCode, msg, false)
		k, _ := parseMediaPolicyCode(effectiveCode)
		if msgK, msgOK := parseMediaPolicyMessage(msg); msgOK {
			k = mergeMediaPolicyKeys(k, k.media != "", msgK, true)
		}
		if k.direction == "" {
			k.direction = "output"
		}
		if k.media == "" {
			k.media = "media"
		}
		return types.MediaPolicyDetail{Direction: k.direction, Media: k.media, Cause: k.cause}, outCode, zhMsg, enMsg, true
	}

	// 2. Documented provider numeric/string codes (numeric codes scoped by provider):
	//    - MiniMax: 1026 / 1027 (input/output content safety), 1046 (identity policy)
	//    - Kling / TokenHub Magi: 1300 / 1301 (moderation), NOT 1304 (1304 is Kling HTTP 429 capacity failover)
	//    - OpenAI: content_policy_violation, moderation_blocked
	//    - Google Gemini / Veo / Imagen: SAFETY, IMAGE_SAFETY, PROHIBITED_CONTENT, BLOCKLIST, SPII
	//    - fal.ai: content_policy_violation
	//    - DashScope / Wan: SensitiveContentDetected, NSFW
	//    - Tencent VOD: InvalidParameter.VoilationContent, ContentModerationFailed (handled above too)
	var detail *types.MediaPolicyDetail
	switch {
	case isMiniMaxProvider(provider) && (lowerCode == "1026" || lowerSub == "1026"):
		detail = &types.MediaPolicyDetail{Direction: "input", Media: "text"}
	case isMiniMaxProvider(provider) && (lowerCode == "1027" || lowerSub == "1027"):
		detail = &types.MediaPolicyDetail{Direction: "output", Media: "media"}
	case isMiniMaxProvider(provider) && (lowerCode == "1046" || lowerSub == "1046"):
		detail = &types.MediaPolicyDetail{Direction: "input", Media: "text", Cause: "privacyinformation"}
	case (isKlingProvider(provider) || isTokenHubOrMagiProvider(provider)) && (lowerCode == "1300" || lowerSub == "1300" || lowerCode == "1301" || lowerSub == "1301"):
		detail = &types.MediaPolicyDetail{Direction: "input", Media: "media"}
	case lowerCode == "content_policy_violation" || lowerCode == "moderation_blocked" ||
		lowerSub == "content_policy_violation" || lowerSub == "moderation_blocked":
		detail = &types.MediaPolicyDetail{Direction: "input", Media: "text"}
	case lowerCode == "image_safety" || lowerSub == "image_safety":
		detail = &types.MediaPolicyDetail{Direction: "output", Media: "image"}
	case lowerCode == "safety" || lowerCode == "prohibited_content" || lowerCode == "blocklist" || lowerCode == "spii" ||
		lowerSub == "safety" || lowerSub == "prohibited_content" || lowerSub == "blocklist" || lowerSub == "spii" ||
		lowerCode == "nsfw":
		detail = &types.MediaPolicyDetail{Direction: "output", Media: "media"}
	case hasGenericContentPolicySignal(lowerMsg):
		dir := "input"
		if strings.Contains(lowerMsg, "output") || strings.Contains(lowerMsg, "generated") {
			dir = "output"
		}
		detail = &types.MediaPolicyDetail{Direction: dir, Media: "media"}
	}
	if detail == nil {
		return types.MediaPolicyDetail{}, "", "", "", false
	}
	k := mediaPolicyKey{direction: detail.Direction, media: detail.Media, cause: detail.Cause}
	return *detail, canonicalMediaPolicyCode(k), formatMediaPolicyMessage(k, true), formatMediaPolicyMessage(k, false), true
}

func isCanonicalCapacitySignal(provider string, status int, lowerCode, lowerSub, lowerMsg, lowerRaw string) bool {
	if status == http.StatusTooManyRequests {
		return true
	}
	for _, c := range []string{lowerCode, lowerSub} {
		switch c {
		case "429005", "rate_limit_exceeded", "credit_balance_exhausted",
			"requestlimitexceeded", "resource_exhausted", "insufficientbalance",
			"insufficient_credits", "account_queue_full", "queue_full",
			"concurrent_requests_limit", "resourceinsufficient", "model_temporarily_unavailable":
			return true
		case "1002", "1008", "1045":
			if isMiniMaxProvider(provider) {
				return true
			}
		case "1100", "1101", "1102", "1302", "1303", "1304":
			if isKlingProvider(provider) {
				return true
			}
		}
		if strings.HasPrefix(c, "requestlimitexceeded.") || strings.HasPrefix(c, "limitexceeded") {
			return true
		}
	}
	for _, needle := range []string{
		"concurrency limit reached",
		"rate limit exceeded",
		"reached the maximum concurrency",
		"reached the account concurrency limit",
		"account_queue_full",
		"queue_full",
		"insufficient balance",
		"insufficient credits",
		"credit_balance_exhausted",
		"concurrent_requests_limit",
		"resource_exhausted",
	} {
		if strings.Contains(lowerMsg, needle) || strings.Contains(lowerRaw, needle) {
			return true
		}
	}
	return false
}

func isCanonicalAuthSignal(provider string, status int, lowerCode, lowerSub, lowerMsg string) bool {
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return true
	}
	for _, c := range []string{lowerCode, lowerSub} {
		switch c {
		case "invalid_api_key", "account_deactivated", "401007":
			return true
		case "1004":
			if isMiniMaxProvider(provider) || isKlingProvider(provider) {
				return true
			}
		case "1000", "1001", "1002", "1003":
			if isKlingProvider(provider) {
				return true
			}
		}
		if strings.HasPrefix(c, "authfailure") || strings.Contains(c, "unauthorized") {
			return true
		}
	}
	return strings.Contains(lowerMsg, "incorrect api key provided") ||
		strings.Contains(lowerMsg, "未开启后付费")
}
