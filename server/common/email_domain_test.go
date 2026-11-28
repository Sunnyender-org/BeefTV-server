package common

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckEmailDomainPolicyReturnsHelpfulChineseGuidance(t *testing.T) {
	oldRestrict := EmailDomainRestrictionEnabled
	oldBlacklistEnabled := EmailDomainBlacklistEnabled
	oldWhitelist := append([]string(nil), EmailDomainWhitelist...)
	oldBlacklist := append([]string(nil), EmailDomainBlacklist...)
	t.Cleanup(func() {
		EmailDomainRestrictionEnabled = oldRestrict
		EmailDomainBlacklistEnabled = oldBlacklistEnabled
		EmailDomainWhitelist = oldWhitelist
		EmailDomainBlacklist = oldBlacklist
	})

	EmailDomainRestrictionEnabled = true
	EmailDomainBlacklistEnabled = false
	EmailDomainWhitelist = []string{"qq.com", "gmail.com", "outlook.com"}

	if err := CheckEmailDomainPolicy("creator@qq.com"); err != nil {
		t.Fatalf("expected whitelisted domain to pass, got %v", err)
	}
	if err := CheckEmailDomainPolicy("Creator@Gmail.COM "); err != nil {
		t.Fatalf("expected case-insensitive whitelisted domain to pass, got %v", err)
	}

	err := CheckEmailDomainPolicy("user@163.com")
	if err == nil {
		t.Fatal("expected non-whitelisted domain 163.com to be rejected")
	}
	if !errors.Is(err, EmailDomainPolicyError) {
		t.Fatalf("expected errors.Is(..., EmailDomainPolicyError), got %v", err)
	}
	if strings.Contains(err.Error(), "The administrator has enabled") {
		t.Fatalf("expected Chinese user guidance, got raw English: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "暂不支持该邮箱后缀") || !strings.Contains(err.Error(), "QQ 邮箱") {
		t.Fatalf("unexpected whitelist rejection copy: %q", err.Error())
	}

	EmailDomainRestrictionEnabled = false
	EmailDomainBlacklistEnabled = true
	EmailDomainBlacklist = []string{"126.com", "mail.tm"}

	blackErr := CheckEmailDomainPolicy("user@126.com")
	if blackErr == nil {
		t.Fatal("expected blacklisted domain 126.com to be rejected")
	}
	if !errors.Is(blackErr, EmailDomainPolicyError) {
		t.Fatalf("expected errors.Is(..., EmailDomainPolicyError), got %v", blackErr)
	}
	if !strings.Contains(blackErr.Error(), "暂不支持使用该邮箱后缀注册") || !strings.Contains(blackErr.Error(), "Gmail") {
		t.Fatalf("unexpected blacklist rejection copy: %q", blackErr.Error())
	}
}
