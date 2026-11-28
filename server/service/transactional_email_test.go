package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

func TestTransactionalEmailHashNormalizesAddress(t *testing.T) {
	left := transactionalEmailHash(" User@Example.COM ")
	right := transactionalEmailHash("user@example.com")

	if left == "" {
		t.Fatal("expected non-empty hash")
	}
	if left != right {
		t.Fatalf("expected normalized hashes to match, got %q and %q", left, right)
	}
	if len(left) != 16 {
		t.Fatalf("expected 16-char audit hash, got %d", len(left))
	}
}

func TestSanitizeTransactionalEmailErrorMasksRecipient(t *testing.T) {
	email := "User@Example.COM"
	err := errors.New("smtp rejected recipient User@Example.COM")

	sanitized := sanitizeTransactionalEmailError(err, email)
	if strings.Contains(sanitized, email) {
		t.Fatalf("sanitized error leaked recipient: %q", sanitized)
	}
	if !strings.Contains(sanitized, "[email]") {
		t.Fatalf("expected recipient placeholder in sanitized error, got %q", sanitized)
	}
}

func TestSubscriptionDurationDisplayUsesPurchasedMultiplier(t *testing.T) {
	plan := &model.SubscriptionPlan{
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
	}

	if got := subscriptionDurationDisplay(plan, model.SubscriptionQuarterlyDurationMultiplier); got != "3 个月" {
		t.Fatalf("quarterly duration = %q, want %q", got, "3 个月")
	}

	_, htmlContent := buildSubscriptionSuccessEmail("user@example.com", "精选会员", "$50.00", "3 个月")
	if !strings.Contains(htmlContent, "3 个月") {
		t.Fatalf("quarterly activation email did not render purchased duration")
	}
}

func TestSendEmailNotifyRendersBrandTemplate(t *testing.T) {
	data := dto.NewNotify(
		dto.NotifyTypeQuotaExceed,
		"您的订阅额度即将用尽",
		"{{value}}，当前剩余额度为 {{value}}。",
		[]interface{}{"您的订阅额度即将用尽", "¥0.00"},
	)
	htmlContent := renderEmailNotify(data)

	for _, want := range []string{"<!DOCTYPE html>", logoURL, "BeefAPI", "您的订阅额度即将用尽", "¥0.00"} {
		if !strings.Contains(htmlContent, want) {
			t.Fatalf("expected rendered notification email to contain %q", want)
		}
	}
}

func TestBuildWelcomeEmailDomesticKeepsChineseBrand(t *testing.T) {
	body := paragraph(fmt.Sprintf("Hi %s,", "user@example.com")) +
		paragraph("欢迎来到 BeefAPI —— 用顶级 AI,像点一碗牛肉粉一样简单。") +
		paragraph("账号已开通,你现在可以:") +
		bulletList(
			"在控制台领取每日免费额度",
			"Claude / GPT / Codex 全家桶,一个 Key 全搞定",
			"升级会员,每天稳定额度,价格 5 折起",
		)
	htmlContent := renderEmail("欢迎来到 BeefAPI 🥩", body, "立即体验", consoleURL)
	for _, want := range []string{logoURL, qqGroup, "欢迎来到 BeefAPI", consoleURL} {
		if !strings.Contains(htmlContent, want) {
			t.Fatalf("domestic welcome email lost %q", want)
		}
	}
}

func TestBuildRiskReviewNoticeEmailUsesUserSafeSummary(t *testing.T) {
	detectedAt := time.Date(2026, 6, 14, 2, 13, 14, 0, time.Local)
	subject, htmlContent := buildRiskReviewNoticeEmail(
		"user@example.com",
		"policy_violation",
		detectedAt,
		"当前已进入人工审核，暂未影响账号使用。",
		"",
	)

	if subject != "BeefAPI 安全提醒：近期请求触发上游安全策略" {
		t.Fatalf("unexpected subject: %q", subject)
	}
	for _, want := range []string{
		"上游安全策略拦截",
		"2026-06-14 02:13:14",
		"当前已进入人工审核，暂未影响账号使用。",
		"BeefAPI 不会在邮件中展示你的具体请求内容。",
	} {
		if !strings.Contains(htmlContent, want) {
			t.Fatalf("expected email html to contain %q", want)
		}
	}
	for _, forbidden := range []string{
		"policy_violation",
		"request_id",
		"channel_id",
		"token_id",
		"prompt",
		"gpt-image-2",
	} {
		if strings.Contains(htmlContent, forbidden) {
			t.Fatalf("email html leaked internal detail %q", forbidden)
		}
	}
}

func TestBuildRiskReviewNoticeEmailIncludesModerationCategory(t *testing.T) {
	detectedAt := time.Date(2026, 6, 22, 15, 30, 24, 0, time.Local)
	_, htmlContent := buildRiskReviewNoticeEmail(
		"user@example.com",
		"moderation_flagged",
		detectedAt,
		"当前已进入人工审核，暂未影响账号使用。",
		"骚扰/辱骂/攻击类内容（最高分 0.526）",
	)

	for _, want := range []string{
		"内容安全检测提醒",
		"检测类别",
		"骚扰/辱骂/攻击类内容（最高分 0.526）",
	} {
		if !strings.Contains(htmlContent, want) {
			t.Fatalf("expected email html to contain %q", want)
		}
	}
	for _, forbidden := range []string{
		"harassment",
		"prompt",
		"request_id",
	} {
		if strings.Contains(htmlContent, forbidden) {
			t.Fatalf("email html leaked internal detail %q", forbidden)
		}
	}
}
