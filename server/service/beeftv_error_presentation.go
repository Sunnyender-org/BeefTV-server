package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
)

// MessageWithRequestIDForSite changes the label, never the support reference.
func MessageWithRequestIDForSite(c *gin.Context, message, id string) string {
	if c == nil || c.GetString("site_brand") != "beeftv" {
		return common.MessageWithRequestId(message, id)
	}
	return fmt.Sprintf("%s (%s: %s)", message, i18n.TForSite(c, "relay.request_id"), id)
}

func imageDiagnosticReference(c *gin.Context, field, id string) string {
	label := field
	if c != nil && c.GetString("site_brand") == "beeftv" {
		if field == "upstream_task_id" {
			label = i18n.TForSite(c, "relay.image_task_id")
		}
		if field == "upstream_request_id" {
			label = i18n.TForSite(c, "relay.image_request_id")
		}
	}
	return "(" + label + ": " + id + ")"
}

// VOD's authored suffix contains validated IDs. Only read those suffixes here;
// do not rewrite provider text, stored errors, or arbitrary response fields.
func imageDiagnosticSuffix(c *gin.Context, message string) string {
	if c == nil || c.GetString("site_brand") != "beeftv" {
		_, suffix, found := strings.Cut(message, " (upstream_")
		if found {
			return " (upstream_" + suffix
		}
		return ""
	}
	result := ""
	for _, field := range []string{"upstream_task_id", "upstream_request_id"} {
		prefixes := []string{"(" + field + ": "}
		if c != nil && c.GetString("site_brand") == "beeftv" {
			prefixes = append(prefixes, strings.TrimSuffix(imageDiagnosticReference(c, field, ""), ")"))
		}
		for _, prefix := range prefixes {
			_, tail, found := strings.Cut(message, " "+prefix)
			if !found {
				continue
			}
			id, _, closed := strings.Cut(tail, ")")
			if closed {
				result += " " + imageDiagnosticReference(c, field, id)
			}
			break
		}
	}
	return result
}

// TaskFailReasonForSite recognizes only gateway-authored failures. The caller
// passes a response copy; persisted evidence and administrative output stay raw.
func TaskFailReasonForSite(c *gin.Context, reason string, channelID int) string {
	if c == nil || c.GetString("site_brand") != "beeftv" {
		return reason
	}
	switch reason {
	case fmt.Sprintf("获取渠道信息失败，请联系管理员，渠道ID：%d", channelID):
		return "暂时无法确认任务的执行状态，请联系支持核对。"
	case "当前没有可用的生图渠道，请稍后重试。":
		return "图片服务暂时无法使用，请稍后重试。"
	default:
		return reason
	}
}
