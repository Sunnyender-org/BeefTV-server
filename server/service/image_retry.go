package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ImageResultUnknownKey survives channel retries until an image is delivered.
const ImageResultUnknownKey = "image_result_unknown"
const ImageHeadersWrittenKey = "image_headers_written"
const ImageNoRetryKey = "image_no_retry"
const ImagePollingTimeoutKey = "image_polling_timeout"

// Four distinct submissions: the original plus three owner-approved failovers.
const MaxImageAttempts = 4
const ImageTimeoutFailoverKey = "image_timeout_failover"

// The last attempt owns its presentation; unknown-result evidence is sticky.
const imageRejectionReasonKey = "image_rejection_reason"

type imageRejectionPresentation struct {
	err    *types.NewAPIError
	reason string
}

func imageRejectionReason(c *gin.Context, err *types.NewAPIError) string {
	if c != nil {
		value, _ := c.Get(imageRejectionReasonKey)
		if rejection, ok := value.(imageRejectionPresentation); ok && rejection.err == err {
			return rejection.reason
		}
	}
	return ""
}

// ApplyImageRetryPolicy is evaluated before status mapping. Only a proven
// pre-send failure or a recognized submission rejection is safe to replay.
// Gateway/header timeouts and the recognized polling deadline permit bounded
// failover, accepting duplicate provider cost without additional user billing.
func ApplyImageRetryPolicy(c *gin.Context, err *types.NewAPIError, responseStatus int) {
	if c == nil || err == nil {
		return
	}
	if c.GetBool(ManagedMediaDispatchedContextKey) {
		defer func() { c.Set(ImageNoRetryKey, true); types.MarkSkipRetryError(err) }()
	}
	c.Set(imageRejectionReasonKey, "")
	var reference *ImageReferenceUploadError
	if errors.As(err, &reference) {
		c.Set(ImageNoRetryKey, true)
		types.MarkSkipRetryError(err)
		return
	}
	// Health affects future requests even when this attempt cannot be replayed.
	if responseStatus == http.StatusGatewayTimeout || isImagePollingTimeout(err, responseStatus) || imageRequestTimedOut(c, err, responseStatus) {
		markImageChannelTimeout(c)
	}
	var safe *OnlineExperienceSafeChannelRetryError
	if errors.As(err, &safe) && !types.IsSkipRetryError(err) {
		return
	}
	if reason := classifyImageRejection(err, responseStatus); reason != "" {
		if reason == types.ImageRejectionCapacity && !IsImageCapacityRejection(err) {
			// Preserve exact legacy admission evidence for later health policy.
			cause := err.Err
			if cause == nil {
				cause = errors.New(err.RawError())
			}
			err.Err = &types.ImageSubmissionRejection{Reason: reason, Cause: cause}
		}
		c.Set(imageRejectionReasonKey, imageRejectionPresentation{err: err, reason: reason})
		if reason == types.ImageRejectionModelUnavailable && responseStatus == http.StatusNotFound {
			err.StatusCode = http.StatusServiceUnavailable
		}
		if reason == "review_required" {
			c.Set(ImageNoRetryKey, true)
			types.MarkSkipRetryError(err)
		}
		return
	}
	if isImagePollingTimeout(err, responseStatus) || isImageGatewayTimeout(err, responseStatus) || imageRequestTimedOut(c, err, responseStatus) {
		c.Set(ImageTimeoutFailoverKey, true)
		c.Set(ImagePollingTimeoutKey, true)
		// Keep the unknown-result presentation if no fallback can deliver.
		c.Set(ImageResultUnknownKey, true)
		return
	}
	if !types.IsSkipRetryError(err) && IsImageAdmissionRejectionStatus(responseStatus) {
		return
	}
	c.Set(ImageNoRetryKey, true)
	types.MarkSkipRetryError(err)
	if responseStatus == 0 || responseStatus >= 500 || (responseStatus >= 200 && responseStatus < 300) || responseStatus == 408 {
		c.Set(ImageResultUnknownKey, true)
	}
}

// IsImageAdmissionRejectionStatus reports whether an upstream HTTP status code
// proves an image request was rejected before generation (credentials, billing,
// access/permission, or rate limit), making failover to another channel safe
// without duplicate generation cost.
func IsImageAdmissionRejectionStatus(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	default:
		return false
	}
}

// Only complete, known admission failures qualify. Embedded copies in polling
// diagnostics or text with trailing task state must never authorize another send.
var imageDistributorRejection = regexp.MustCompile(`^分组 [^\r\n]+ 下模型 [^\s]+ 无可用渠道（distributor） \(request id: [A-Za-z0-9_-]+\)$`)

func classifyImageRejection(err *types.NewAPIError, status int) string {
	if err == nil || types.IsSkipRetryError(err) {
		return ""
	}
	var rejected *types.ImageSubmissionRejection
	if errors.As(err, &rejected) {
		switch rejected.Reason {
		case types.ImageRejectionCapacity, types.ImageRejectionModelUnavailable:
			return rejected.Reason
		}
	}
	if reason := classifyLegacyImageTerminalRejection(err, status); reason != "" {
		return reason
	}
	if isImageStartModelNotFound(err, status) {
		return types.ImageRejectionModelUnavailable
	}
	if status == http.StatusBadGateway {
		const prefix = "provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 477 "
		if strings.HasPrefix(err.RawError(), prefix) {
			var body map[string]map[string]string
			if common.Unmarshal([]byte(strings.TrimPrefix(err.RawError(), prefix)), &body) == nil && len(body) == 1 {
				rejection := body["error"]
				if len(rejection) == 3 && rejection["code"] == "image_task_failed_or_requires_review" && rejection["type"] == "server_error" && rejection["message"] == "上游图片任务失败或需要审核，请更换提示词后重试" {
					return "review_required"
				}
			}
		}
	}
	if status == http.StatusServiceUnavailable {
		raw := err.RawError()
		if raw == "No available compatible accounts" || imageDistributorRejection.MatchString(raw) {
			return types.ImageRejectionCapacity
		}
	}
	return ""
}

// This legacy provider wraps a model lookup rejection at image_start in HTTP
// 502. It proves generation did not start, unlike a polling 404 or lost response.
// Preserve the 502 for ordinary channel failover and exhausted-error handling.
func isImageStartModelNotFound(err *types.NewAPIError, responseStatus int) bool {
	if responseStatus != http.StatusBadGateway || types.IsSkipRetryError(err) {
		return false
	}
	const prefix = "provider request failed: image_start: 404 "
	raw := err.RawError()
	if !strings.HasPrefix(raw, prefix) {
		return false
	}
	var rejection map[string]string
	return common.Unmarshal([]byte(strings.TrimPrefix(raw, prefix)), &rejection) == nil &&
		len(rejection) == 1 && rejection["detail"] == "Model not found"
}

func isImagePollingTimeout(err *types.NewAPIError, responseStatus int) bool {
	if responseStatus != http.StatusBadGateway || types.IsSkipRetryError(err) {
		return false
	}
	const timeout = "provider request failed: ChatGPT 图片查询超时（最长 3 分钟）"
	raw := err.RawError()
	return raw == timeout || raw == timeout+"：未获取到生成图片结果" || (strings.HasPrefix(raw, timeout+"；最近查询错误：") &&
		strings.TrimSpace(strings.TrimPrefix(raw, timeout+"；最近查询错误：")) != "")
}

// Only a failed dial or pre-HTTP TLS handshake timeout proves no HTTP generation request reached the provider.
func ImageTransportWasNotSent(err error) bool {
	if err == nil {
		return false
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout() && strings.Contains(timeout.Error(), "TLS handshake timeout")
}

// NormalizeImageRejectionStatus handles the legacy terminal-failure envelope
// used by OpenAI-compatible image providers and TokenHub's 502-wrapped business
// policy rejection. A nested 429 alone is insufficient: polling errors and
// unfinished tasks must remain unknown and must not replay.
// Keep this scoped to image submission responses, before retry policy/mapping.
func NormalizeImageRejectionStatus(err *types.NewAPIError, responseStatus int) int {
	if err == nil || responseStatus != http.StatusBadGateway || types.IsSkipRetryError(err) {
		return responseStatus
	}
	raw := err.RawError()
	if canonical := err.CanonicalError(); canonical != nil && canonical.Kind == types.ErrKindContentPolicy && canonical.Certainty == types.CertaintyDefiniteRejection {
		err.StatusCode = http.StatusBadRequest
		if canonical.PublicCode != "" {
			err.SetErrorCode(types.ErrorCode(canonical.PublicCode))
		}
		types.MarkSkipRetryError(err)
		return http.StatusBadRequest
	}
	if _, ok := relaycommon.ParseTokenHubBusinessPolicy(raw); ok {
		canonical := relaycommon.ClassifyCanonicalError(relaycommon.CanonicalClassifyInput{
			Provider:   "tokenhub",
			HTTPStatus: responseStatus,
			Code:       string(err.GetErrorCode()),
			RawMessage: raw,
		})
		err.SetCanonicalError(canonical)
		err.StatusCode = http.StatusBadRequest
		if canonical.PublicCode != "" {
			err.SetErrorCode(types.ErrorCode(canonical.PublicCode))
		}
		types.MarkSkipRetryError(err)
		return http.StatusBadRequest
	}
	const prefix = "provider request failed: 上游任务已明确失败: custom upstream temporary error: 429 "
	if !strings.HasPrefix(raw, prefix) {
		return responseStatus
	}
	var rejection struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if common.Unmarshal([]byte(strings.TrimPrefix(raw, prefix)), &rejection) != nil || rejection.Error.Type != "rate_limit_error" {
		return responseStatus
	}
	err.StatusCode = http.StatusTooManyRequests
	return http.StatusTooManyRequests
}

// Only an actual gateway timeout authorizes lossy failover. Adapter skip-retry
// evidence (result obtained, partial output, download failure) always wins.
func isImageGatewayTimeout(err *types.NewAPIError, status int) bool {
	return err != nil && status == http.StatusGatewayTimeout && !types.IsSkipRetryError(err)
}

// Only a transport timeout before an HTTP response is eligible. Cancellation,
// response-body failures, and adapter no-retry evidence never opt into failover.
func imageRequestTimedOut(c *gin.Context, err *types.NewAPIError, status int) bool {
	if status != 0 || types.IsSkipRetryError(err) || errors.Is(err, context.Canceled) {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

// IsImageCapacityRejection is adapter evidence, not a keyword/status heuristic.
// Capacity may be occupied by other healthy requests; exclude this attempt,
// without persistently disabling the serving channel.
func IsImageCapacityRejection(err *types.NewAPIError) bool {
	if err == nil || types.IsSkipRetryError(err) {
		return false
	}
	var rejection *types.ImageSubmissionRejection
	return errors.As(err, &rejection) && rejection.Reason == types.ImageRejectionCapacity
}
