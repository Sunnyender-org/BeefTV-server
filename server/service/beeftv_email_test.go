package service

import (
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
)

func TestBeefTVEmailBrandAndLinks(t *testing.T) {
	check := func(subject, body string) {
		t.Helper()
		if !strings.Contains(subject, "BeefTV") || strings.Contains(body, "BeefAPI") || strings.Contains(body, "beefapi.com") {
			t.Fatalf("unexpected email brand: %s", subject)
		}
		for _, link := range regexp.MustCompile(`(?:href|src)="([^"]+)"`).FindAllStringSubmatch(body, -1) {
			if !strings.HasPrefix(link[1], "https://beeftv.app/") && link[1] != "https://beeftv.app" {
				t.Fatalf("off-brand email destination: %s", link[1])
			}
		}
		if strings.Contains(body, "<script>") {
			t.Fatal("unescaped email input")
		}
	}
	check(buildBeefTVWelcomeEmail("<script>@example.invalid"))
	check(buildBeefTVTopUpEmail("<script>@example.invalid", "10", "10", "<script>", "20"))
	check(beefTVAuthMail("验证邮箱", "验证你的账号", "123456", 10))
	check(beefTVResetMail("https://beeftv.app/user/reset?token=test&email=x", 10))
	check(renderBeefTVEmailNotify(dto.Notify{Type: dto.NotifyTypeQuotaExceed, Values: []interface{}{"unused", "¥1"}}))
}

func TestBeefTVNotificationUsesRequestAudience(t *testing.T) {
	// An explicit request context must not consult the user's signup brand.
	if got := userEmailAudience(0, SiteMarketEnterprise, "beeftv"); got != "beeftv" {
		t.Fatalf("BeefTV request audience = %s", got)
	}
	if got := userEmailAudience(0, SiteMarketEnterprise, ""); got != "beeftv" {
		t.Fatalf("enterprise request audience = %s", got)
	}
	if got := userEmailAudience(0, SiteMarketDomestic, "beeftv"); got == "beeftv" {
		t.Fatal("brand must not change a domestic wallet's email audience")
	}
}
