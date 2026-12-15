package tencent

import (
	"fmt"
	"net/http"
	"regexp"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

type vodImageCopy struct{ reason, action string }

var vodImageDebugID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

var vodImageCopies = map[string]vodImageCopy{
	"capacity":        {"图片服务当前繁忙", "请稍后再试"},
	"rate":            {"图片服务请求过于频繁", "请稍后再试"},
	"channel_auth":    {"当前图片服务未通过授权", "请联系支持检查渠道权限后再试"},
	"channel_config":  {"当前图片服务配置有误", "请联系支持检查服务配置后再试"},
	"input_missing":   {"参考素材不存在或已无法访问", "请检查并更换参考素材后重新生成"},
	"invalid_params":  {"图片生成参数不符合要求", "请检查模型、尺寸、格式和数量后再试"},
	"invalid_media":   {"参考素材格式不受当前模型支持", "请转换图片格式后更换参考素材"},
	"duplicate":       {"检测到已有相同的图片任务", "请先查看原任务结果，不要重复提交"},
	"create_unknown":  {"尚未确认图片任务是否创建成功", "请联系支持核对原任务，不要重复提交"},
	"task_internal":   {"图片任务因模型服务内部错误而失败", "请保留排查信息并联系支持核对结果，再决定是否重新生成"},
	"task_failed":     {"模型未能完成这次图片生成", "请保留排查信息并联系支持核对原因，再决定是否重新生成"},
	"task_timeout":    {"图片任务执行超时", "请联系支持查询原任务结果，不要立即重新生成"},
	"cancelled":       {"图片任务已取消", "如仍需生成，请确认后重新提交"},
	"query_failed":    {"暂时无法查询图片任务结果", "请稍后查看原任务，不要重复提交"},
	"query_rejected":  {"原图片任务查询被服务拒绝", "请联系支持修复查询，不要重复提交"},
	"query_missing":   {"暂时无法找到原图片任务", "请联系支持核对任务记录，不要重复提交"},
	"query_auth":      {"图片服务暂时无权查询原任务", "请联系支持检查渠道权限并恢复查询，不要重复提交"},
	"unknown":         {"图片任务结果尚未确认", "请先查看原任务或联系支持核对，不要重复提交"},
	"partial":         {"部分图片已生成，任务未全部完成", "请联系支持取回图片，再决定是否补做"},
	"results_missing": {"图片任务已结束，但未返回可用图片", "请联系支持核对原任务，不要重复提交"},
	"download_failed": {"图片已生成，但下载失败", "请联系支持取回原图片，不要重新生成"},
	"request_large":   {"图片请求的数据量超过服务上限", "请减少参考素材或压缩图片后再试"},
	"unsupported":     {"当前图片服务不支持这次请求", "请联系支持检查模型、接口和地域设置"},
	"response_large":  {"图片服务返回的数据超过接口上限", "请联系支持取回结果，不要重复提交"},
	"source_busy":     {"图片任务所需资源正在被占用", "请确认参考素材可用后再试"},
	"dry_run":         {"本次为服务检查，未执行图片生成", "请联系支持检查渠道配置后再试"},
	"moderation":      {"提示词或参考素材未通过内容安全审核", "请调整提示词或参考素材后重新生成"},
}

func vodImageErrorKey(stage, code string) string {
	if stage == "query" {
		switch code {
		case "InvalidParameter", "InvalidParameterValue", "MissingParameter", "UnknownParameter", "InvalidRequest", "InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed":
			return "query_rejected"
		case "ResourceNotFound":
			return "query_missing"
		case "FailedOperation.InvalidVodUser", "InvalidParameterValue.SessionContextTooLong", "InvalidParameterValue.SessionIdTooLong", "InvalidParameterValue.SubAppId", "UnauthorizedOperation", "AuthFailure", "AuthFailure.InvalidAuthorization", "AuthFailure.InvalidSecretId", "AuthFailure.MFAFailure", "AuthFailure.SecretIdNotFound", "AuthFailure.SignatureExpire", "AuthFailure.SignatureFailure", "AuthFailure.TokenFailure", "AuthFailure.UnauthorizedOperation", "IpInBlacklist", "IpNotInWhitelist":
			return "query_auth"
		default:
			return "query_failed"
		}
	}
	if stage == "task" {
		switch code {
		case "RequestLimitExceeded", "FailedOperation", "ResourceInsufficient":
			return "capacity"
		case "InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed":
			return "moderation"
		case "InvalidParameterValue", "InvalidParameter":
			return "invalid_params"
		case "InternalError":
			return "task_internal"
		case "InvalidParameter.MediaFormat":
			return "invalid_media"
		case "ModelGenerateFailed":
			return "task_failed"
		case "ResourceNotFound":
			return "input_missing"
		case "OperationCanceled":
			return "cancelled"
		case "TaskTimeout":
			return "task_timeout"
		default:
			return "task_failed"
		}
	}
	switch code {
	case "FailedOperation", "InternalError":
		return "create_unknown"
	case "FailedOperation.InvalidVodUser", "InvalidParameterValue.SessionContextTooLong", "InvalidParameterValue.SessionIdTooLong", "InvalidParameterValue.SubAppId":
		return "channel_config"
	case "InvalidParameter", "InvalidParameterValue", "InvalidRequest", "MissingParameter", "UnknownParameter":
		return "invalid_params"
	case "InvalidParameterValue.FileId", "ResourceNotFound":
		return "input_missing"
	case "InvalidParameterValue.SessionId":
		return "duplicate"
	case "LimitExceeded.Quota", "LimitExceeded", "ResourceInsufficient", "ResourceUnavailable", "ServiceUnavailable":
		return "capacity"
	case "UnauthorizedOperation", "AuthFailure", "AuthFailure.InvalidAuthorization", "AuthFailure.InvalidSecretId", "AuthFailure.MFAFailure", "AuthFailure.SecretIdNotFound", "AuthFailure.SignatureExpire", "AuthFailure.SignatureFailure", "AuthFailure.TokenFailure", "AuthFailure.UnauthorizedOperation", "IpInBlacklist", "IpNotInWhitelist":
		return "channel_auth"
	case "ActionOffline", "InvalidAction", "NoSuchProduct", "NoSuchVersion", "UnsupportedOperation", "UnsupportedProtocol", "UnsupportedRegion":
		return "unsupported"
	case "DryRunOperation":
		return "dry_run"
	case "RequestLimitExceeded", "RequestLimitExceeded.GlobalRegionUinLimitExceeded", "RequestLimitExceeded.IPLimitExceeded", "RequestLimitExceeded.UinLimitExceeded":
		return "rate"
	case "RequestSizeLimitExceeded":
		return "request_large"
	case "ResourceInUse":
		return "source_busy"
	case "ResponseSizeLimitExceeded":
		return "response_large"
	case "InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed":
		return "moderation"
	default:
		return "create_unknown"
	}
}

func vodImageTaskErrorKey(code, message string) string {
	key := vodImageErrorKey("task", code)
	if key == "task_failed" && relaycommon.HasExplicitImageConstraintError(message) {
		return "invalid_media"
	}
	return key
}

// All copy is gateway-authored. Preserve upstream diagnostics only internally.
func vodImagePresentationError(key, code, message, taskID, requestID string, status int) *types.NewAPIError {
	copy, ok := vodImageCopies[key]
	if !ok {
		key = "unknown"
		copy = vodImageCopies[key]
	}
	publicCode := "vod_image_" + key
	if key == "moderation" {
		publicCode = "content_policy_violation"
	}
	if status == 0 {
		status = http.StatusBadRequest
	}
	terminalNoOutput := false
	switch key {
	case "capacity", "rate", "channel_auth", "channel_config", "input_missing",
		"invalid_params", "invalid_media", "moderation", "results_missing",
		"cancelled", "task_failed", "task_internal":
		terminalNoOutput = true
	}
	canonical := relaycommon.ClassifyCanonicalError(relaycommon.CanonicalClassifyInput{
		Provider:          "tencent_vod",
		HTTPStatus:        status,
		Code:              code,
		RawMessage:        message,
		TerminalNoOutput:  terminalNoOutput,
		UpstreamTaskID:    taskID,
		UpstreamRequestID: requestID,
	})
	canonical.PublicCode = publicCode
	err := types.WithOpenAIError(types.OpenAIError{
		Code: publicCode, Type: "invalid_request_error",
		Message: copy.reason + "。" + copy.action + "。",
	}, status, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage(), types.ErrOptionWithCanonical(canonical))
	if vodImageDebugID.MatchString(taskID) {
		err.SetMessage(err.Error() + " (upstream_task_id: " + taskID + ")")
	}
	if vodImageDebugID.MatchString(requestID) {
		err.SetMessage(err.Error() + " (upstream_request_id: " + requestID + ")")
	}
	err.OriginalErr = fmt.Errorf("VOD image failure [%s]: %s (VOD task_id: %s, request_id: %s)", code, message, taskID, requestID)
	return err
}
