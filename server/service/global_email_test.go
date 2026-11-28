package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestBuildGlobalTesterCampaignCopy(t *testing.T) {
	subject, html := buildGlobalTesterIdleEmail("Ada")
	if subject != "Your BeefAPI credit is sitting unused" {
		t.Fatalf("unexpected idle subject: %q", subject)
	}
	for _, want := range []string{
		"Hi Ada,",
		"we put test credit on the account",
		"https://global.beefapi.com/console",
		"https://global.beefapi.com/docs",
		"BeefAPI Team",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("idle email missing %q", want)
		}
	}
	assertGlobalEmailChrome(t, subject, html)
	writeGlobalEmailPreview(t, "idle", html)

	subject, html = buildGlobalTesterSurveyEmail("Ada")
	if subject != "5 minutes on how BeefAPI is going" {
		t.Fatalf("unexpected survey subject: %q", subject)
	}
	for _, want := range []string{
		"Hi Ada,",
		"https://forms.gle/7oL8omxgbH4vafFC9",
		"A public post is not the ask",
		"BeefAPI Team",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("survey email missing %q", want)
		}
	}
	assertGlobalEmailChrome(t, subject, html)
	writeGlobalEmailPreview(t, "survey", html)

	_, html = buildGlobalTesterIdleEmail("  ")
	if !strings.Contains(html, "Hi there,") {
		t.Fatalf("expected fallback greeting, got %q", html)
	}
}

func TestBuildGlobalWelcomeAndReceiptCopy(t *testing.T) {
	subject, html := buildGlobalWelcomeEmail("https://global.beefapi.com", "user@example.com")
	if subject != "Your BeefAPI account is ready" {
		t.Fatalf("unexpected welcome subject: %q", subject)
	}
	if !strings.Contains(html, "Your BeefAPI account is ready") {
		t.Fatalf("expected welcome copy, got %q", html)
	}
	assertGlobalEmailChrome(t, subject, html)
	writeGlobalEmailPreview(t, "welcome", html)

	subject, html = buildGlobalTopUpSuccessEmail("user@example.com", "10.00", "10.00", "global_abc", "22.50")
	if subject != "Your BeefAPI credit is ready" {
		t.Fatalf("unexpected top-up subject: %q", subject)
	}
	if strings.Contains(html, "¥") {
		t.Fatalf("global receipt leaked RMB: %q", html)
	}
	assertGlobalEmailChrome(t, subject, html)
	writeGlobalEmailPreview(t, "receipt", html)
}

func TestBuildGlobalSubscriptionAndExpiryCopy(t *testing.T) {
	subject, html := buildGlobalSubscriptionSuccessEmail("user@example.com", "精选会员", "$5.00", "1 个月")
	if subject != "Your BeefAPI plan is active" {
		t.Fatalf("unexpected subscription subject: %q", subject)
	}
	if !strings.Contains(html, "Select") || !strings.Contains(html, "1 month") {
		t.Fatalf("expected English plan copy, got %q", html)
	}
	assertGlobalEmailChrome(t, subject, html)

	subject, html = buildGlobalExpiryReminderEmail("user@example.com", "精选会员", "2026-06-22", "3", 9)
	if subject != "Your BeefAPI plan expires in 3 days" {
		t.Fatalf("unexpected expiry subject: %q", subject)
	}
	if !strings.Contains(html, "renewal_subscription_id=9") {
		t.Fatalf("expected renew link, got %q", html)
	}
	assertGlobalEmailChrome(t, subject, html)
}

func TestRenderGlobalEmailNotifyQuotaUsesEnglish(t *testing.T) {
	data := dto.NewNotify(
		dto.NotifyTypeQuotaExceed,
		"您的额度即将用尽",
		"{{value}}，当前剩余额度为 {{value}}。",
		[]interface{}{"您的额度即将用尽", "$1.25"},
	)
	subject, html := renderGlobalEmailNotify(data)
	if subject != "Your BeefAPI credit is running low" {
		t.Fatalf("unexpected quota notify subject: %q", subject)
	}
	if !strings.Contains(html, "Current balance: $1.25.") {
		t.Fatalf("expected remaining balance, got %q", html)
	}
	assertGlobalEmailChrome(t, subject, html)
}

func TestIsGlobalSiteUserUsesGroupThenSignupMarket(t *testing.T) {
	globalUser := &model.User{Username: "g-" + common.GetUUID(), Password: "password", Group: GlobalUserGroup, AffCode: "aff-g-" + common.GetUUID()[:8]}
	require.NoError(t, model.DB.Create(globalUser).Error)
	upgraded := &model.User{Username: "u-" + common.GetUUID(), Password: "password", Group: "gpt-plus", AffCode: "aff-u-" + common.GetUUID()[:8]}
	require.NoError(t, model.DB.Create(upgraded).Error)
	require.NoError(t, model.DB.Create(&model.AnalyticsUserAttribution{UserID: upgraded.Id, SignupMarket: SiteMarketGlobal}).Error)
	domestic := &model.User{Username: "d-" + common.GetUUID(), Password: "password", Group: "default", AffCode: "aff-d-" + common.GetUUID()[:8]}
	require.NoError(t, model.DB.Create(domestic).Error)
	t.Cleanup(func() {
		ids := []int{globalUser.Id, upgraded.Id, domestic.Id}
		model.DB.Where("user_id IN ?", ids).Delete(&model.AnalyticsUserAttribution{})
		model.DB.Where("id IN ?", ids).Delete(&model.User{})
	})

	if !IsGlobalSiteUser(globalUser.Id) {
		t.Fatal("expected group=global to select English mail")
	}
	if !IsGlobalSiteUser(upgraded.Id) {
		t.Fatal("expected signup_market=global to select English mail after group upgrade")
	}
	if IsGlobalSiteUser(domestic.Id) {
		t.Fatal("domestic user should keep Chinese mail")
	}
	if IsGlobalSiteUser(0) {
		t.Fatal("missing user id must stay domestic")
	}
}

func TestFormatGlobalTopUpCreditUSD(t *testing.T) {
	if got := formatGlobalTopUpCreditUSD(10); got != "10" {
		t.Fatalf("dollar amount = %q, want 10", got)
	}
	if got := formatGlobalTopUpCreditUSD(int64(common.QuotaPerUnit) * 20); got != "20.00" {
		t.Fatalf("quota amount = %q, want 20.00", got)
	}
}

func assertGlobalEmailChrome(t *testing.T, subject, html string) {
	t.Helper()
	if containsCJK(subject) || containsCJK(html) {
		t.Fatalf("global email leaked Chinese text: subject=%q html=%q", subject, html)
	}
	for _, forbidden := range []string{
		"https://beefapi.com/",
		"email-logo.png",
		"912022855",
		"QQ",
		"WeChat",
		"微信",
		"oklch",
	} {
		if strings.Contains(subject, forbidden) || strings.Contains(html, forbidden) {
			t.Fatalf("global email leaked %q", forbidden)
		}
	}
	if !strings.Contains(html, "https://global.beefapi.com") {
		t.Fatal("expected global.beefapi.com footer link")
	}
	if !strings.Contains(html, "BeefAPI") {
		t.Fatal("expected BeefAPI wordmark")
	}
	if !strings.Contains(html, globalEmailMarkURL) {
		t.Fatal("expected hosted global brand mark")
	}
	if !strings.Contains(html, globalPricingURL) || !strings.Contains(html, globalDocsURL) || !strings.Contains(html, globalStatusURL) {
		t.Fatal("expected Pricing / Docs / Status footer")
	}
	if !strings.Contains(html, globalEmailInk) {
		t.Fatal("expected ink header and CTA")
	}
}

func writeGlobalEmailPreview(t *testing.T, name, html string) {
	t.Helper()
	if os.Getenv("WRITE_EMAIL_PREVIEW") == "" {
		return
	}
	markPath, err := filepath.Abs(filepath.Join("..", "web", "public", "global", "email-brand-mark.png"))
	require.NoError(t, err)
	preview := strings.ReplaceAll(html, globalEmailMarkURL, "file://"+filepath.ToSlash(markPath))
	path := filepath.Join(os.TempDir(), "global-email-preview-"+name+".html")
	require.NoError(t, os.WriteFile(path, []byte(preview), 0644))
	t.Log(path)
}
