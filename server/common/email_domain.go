package common

import (
	"errors"
	"strings"
)

// EmailDomainPolicyError 是 CheckEmailDomainPolicy 的具名 sentinel，
// 调用方可以用 errors.Is 区分域名限制和其他错误（例如无效邮箱格式）。
var EmailDomainPolicyError = errors.New("email domain not allowed")

type emailDomainPolicyError struct {
	message string
}

func (e emailDomainPolicyError) Error() string        { return e.message }
func (e emailDomainPolicyError) Is(target error) bool { return target == EmailDomainPolicyError }

// CheckEmailDomainPolicy 校验邮箱域名是否被白名单或黑名单规则放行。
//
// 调用顺序：白名单先于黑名单——白名单仅允许列表内域名，黑名单拒绝列表内域名。
// 若同一个域名同时出现在两边，黑名单后判断并拒绝。
//
// 比对均按小写加 TrimSpace 处理，空条目会被跳过。
// 返回非空 error 时的文案面向终端用户，可直接传给 ApiErrorMsg。
func CheckEmailDomainPolicy(email string) error {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return errors.New("无效的邮箱地址")
	}
	domain := strings.ToLower(strings.TrimSpace(parts[1]))
	if domain == "" {
		return errors.New("无效的邮箱地址")
	}

	if EmailDomainRestrictionEnabled {
		allowed := false
		for _, raw := range EmailDomainWhitelist {
			entry := strings.ToLower(strings.TrimSpace(raw))
			if entry == "" {
				continue
			}
			if entry == domain {
				allowed = true
				break
			}
		}
		if !allowed {
			return emailDomainPolicyError{
				message: "为防范恶意注册，暂不支持该邮箱后缀，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。",
			}
		}
	}

	if EmailDomainBlacklistEnabled {
		for _, raw := range EmailDomainBlacklist {
			entry := strings.ToLower(strings.TrimSpace(raw))
			if entry == "" {
				continue
			}
			if entry == domain {
				return emailDomainPolicyError{
					message: "为防范恶意注册，暂不支持使用该邮箱后缀注册，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。",
				}
			}
		}
	}

	return nil
}
