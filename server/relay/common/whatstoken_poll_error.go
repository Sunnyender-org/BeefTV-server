package common

import "strings"

// A query failure never establishes generation failure. Only closed-vocabulary
// diagnostics are retained; raw messages can contain prompts or credentials.
type WhatsTokenPollQueryError struct {
	Type   string
	Reason string
}

func (e *WhatsTokenPollQueryError) Error() string { return e.Type + ": " + e.Reason }

func whatsTokenPollErrorType(code, errorType string) string {
	normalize := func(s string) string {
		return strings.NewReplacer("_", "", "-", "", ".", "").Replace(strings.ToLower(strings.TrimSpace(s)))
	}
	c := normalize(code)
	if len(c) == 3 && c >= "500" && c <= "599" {
		return "server_error"
	}
	// Operational errors take precedence over broad invalid-request labels.
	invalidRequest := false
	for _, value := range []string{c, normalize(errorType)} {
		switch value {
		case "401", "invalidapikey", "authenticationerror", "unauthorized":
			return "authentication_error"
		case "403", "permissionerror", "forbidden":
			return "permission_error"
		case "402", "insufficientbalance", "walletbalancenotenough", "insufficientquota", "insufficientquotaerror":
			return "insufficient_quota"
		case "429", "toomanyrequests", "ratelimitexceeded", "ratelimit", "ratelimiterror":
			return "rate_limit_error"
		case "internalerror", "servererror", "internalservererror", "serviceunavailable", "serviceunavailableerror", "serveroverloaded", "requesttimeout", "gatewaytimeout":
			return "server_error"
		case "404", "tasknotfound", "notfound", "notfounderror", "modelnotfound":
			return "not_found_error"
		case "400", "422", "invalidrequesterror":
			invalidRequest = true
		}
	}
	if invalidRequest {
		return "invalid_request_error"
	}
	return ""
}

func NewWhatsTokenPollQueryError(code, errorType, message string) *WhatsTokenPollQueryError {
	kind := whatsTokenPollErrorType(code, errorType)
	reason := "供应商未返回有效任务状态，请按原任务号核对结果。"
	switch kind {
	case "authentication_error":
		reason = "供应商查询鉴权失败，请检查原任务凭据。"
	case "permission_error":
		reason = "供应商权限或分组异常，请检查原任务账号配置。"
		if strings.TrimSpace(message) == "Seedance requires an OpenAI or composite group" {
			reason = "供应商要求 OpenAI 或 composite 分组，请检查原任务账号配置。"
		}
	case "invalid_request_error":
		reason = "供应商查询接口或参数异常，请按原任务号核对结果。"
		if strings.TrimSpace(message) == "Invalid URL (POST /api/v3/contents/generations/tasks)" {
			reason = "供应商返回创建接口路径无效，请按原任务号核对供应商记录。"
		}
	case "insufficient_quota":
		reason = "供应商账号额度不足，原任务结果仍需核对。"
	case "rate_limit_error":
		reason = "供应商限制状态查询频率，稍后继续查询原任务。"
	case "server_error":
		reason = "供应商查询服务暂不可用，稍后继续查询原任务。"
	case "not_found_error":
		reason = "供应商未找到查询所需资源，请核对模型、任务号与原任务账号。"
	default:
		kind = "query_error"
	}
	return &WhatsTokenPollQueryError{Type: kind, Reason: reason}
}
