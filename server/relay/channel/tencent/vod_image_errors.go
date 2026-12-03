package tencent

import (
	"fmt"
	"github.com/QuantumNous/new-api/types"
	"net/http"
	"strings"
)

// Only explicit moderation codes, or the observed safety rejection inside a
// generic model failure, identify moderation. Other codes remain authoritative.
func vodImageModerationFailure(code, message string) bool {
	switch code {
	case "InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed":
		return true
	case "", "ModelGenerateFailed":
		text := strings.ToLower(message)
		return strings.Contains(text, "rejected by the safety system") || strings.Contains(text, "rejected as a result of our safety system") || strings.Contains(text, "rejected as a result of the safety system")
	default:
		return false
	}
}

func vodImageModerationError(code, message, taskID, requestID string) *types.NewAPIError {
	return vodImagePresentationError("moderation", code, message, taskID, requestID, http.StatusBadRequest)
}

// Exact codes only: broad prefix/message matches could replay moderation,
// deduplication, unknown execution or a provider's future error variants.
func vodImageSubmissionRejection(code string) string {
	switch code {
	case "RequestLimitExceeded", "RequestLimitExceeded.GlobalRegionUinLimitExceeded", "RequestLimitExceeded.IPLimitExceeded", "RequestLimitExceeded.UinLimitExceeded", "LimitExceeded", "LimitExceeded.Quota", "ResourceInsufficient", "ResourceUnavailable", "ServiceUnavailable":
		return types.ImageRejectionCapacity
	case "AuthFailure", "AuthFailure.InvalidAuthorization", "AuthFailure.InvalidSecretId", "AuthFailure.MFAFailure", "AuthFailure.SecretIdNotFound", "AuthFailure.SignatureExpire", "AuthFailure.SignatureFailure", "AuthFailure.TokenFailure", "AuthFailure.UnauthorizedOperation", "UnauthorizedOperation", "FailedOperation.InvalidVodUser":
		return types.ImageRejectionModelUnavailable
	default:
		return ""
	}
}

// Authoritative pre-execution rejections from CreateAigcImageTask where no
// upstream task was created. Kept separate from vodImageSubmissionRejection so
// parameter/schema errors fail fast and refund durable tasks without triggering
// cross-channel failover.
func vodImageDefinitiveCreateRejection(code string) bool {
	switch code {
	case "InvalidParameter", "InvalidParameterValue", "InvalidRequest", "MissingParameter", "UnknownParameter",
		"InvalidParameterValue.FileId", "InvalidParameterValue.SubAppId", "InvalidParameterValue.SessionContextTooLong", "InvalidParameterValue.SessionIdTooLong",
		"RequestSizeLimitExceeded",
		"ActionOffline", "InvalidAction", "NoSuchProduct", "NoSuchVersion", "UnsupportedOperation", "UnsupportedProtocol", "UnsupportedRegion",
		"IpInBlacklist", "IpNotInWhitelist", "DryRunOperation":
		return true
	default:
		return false
	}
}

func vodImageCapacityFailure(code, message string) bool {
	switch code {
	case "RequestLimitExceeded", "ResourceInsufficient", "FailedOperation":
		return true
	case "":
		// Historical response observed in production; no arbitrary substring matching.
		return message == "GenerateImage task reached the maximum concurrency."
	default:
		return false
	}
}

func vodImageRetryError(code, message, taskID, requestID, reason string) *types.NewAPIError {
	cause := &types.ImageSubmissionRejection{Reason: reason, Cause: fmt.Errorf("VOD image rejected [%s]: %s (VOD task_id: %s, request_id: %s)", code, message, taskID, requestID)}
	return types.NewErrorWithStatusCode(cause, types.ErrorCodeBadResponse, http.StatusServiceUnavailable)
}
