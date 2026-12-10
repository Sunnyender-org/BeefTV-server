package operation_setting

import "strings"

var DemoSiteEnabled = false
var SelfUseModeEnabled = false

var AutomaticDisableKeywords = []string{
	"Your credit balance is too low",
	"This organization has been disabled.",
	"You exceeded your current quota",
	"Permission denied",
	"The security token included in the request is invalid",
	"Operation not allowed",
	"Your account is not authorized",
	"overdue balance",
	// new-api 系列上游耗尽余额时返回的特征文案（service/billing_session.go），
	// 命中即把该上游渠道自动禁用，避免持续把"上游用户没钱"的报错透传给我方
	// 终端用户。配合 service/error.go:sanitizeRelayErrorMessage 一起：sanitize
	// 负责藏住单次报错里的金额数字，这里负责让该渠道下次不再被选中。
	"预扣费额度失败",
	"用户剩余额度",
	"用户额度不足",
}

func AutomaticDisableKeywordsToString() string {
	return strings.Join(AutomaticDisableKeywords, "\n")
}

func AutomaticDisableKeywordsFromString(s string) {
	AutomaticDisableKeywords = []string{}
	ak := strings.Split(s, "\n")
	for _, k := range ak {
		k = strings.TrimSpace(k)
		k = strings.ToLower(k)
		if k != "" {
			AutomaticDisableKeywords = append(AutomaticDisableKeywords, k)
		}
	}
}
