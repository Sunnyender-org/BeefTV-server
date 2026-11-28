package service

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	xhtml "golang.org/x/net/html"
)

func assertMigratedEnterpriseEmail(t *testing.T, subject, content string) {
	t.Helper()
	require.NotEmpty(t, subject)
	require.Contains(t, content, "BeefTV")
	require.NotContains(t, content, "BeefAPI")
	require.NotContains(t, content, "企业版")
	for _, forbidden := range []string{"https://beefapi.com", "https://global.beefapi.com", "每日免费", "升级会员", "912022855", "display:flex", "display:grid"} {
		require.NotContains(t, content, forbidden)
	}
	doc, err := xhtml.Parse(strings.NewReader(content))
	require.NoError(t, err)
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		for _, a := range n.Attr {
			if a.Key == "href" || a.Key == "src" {
				u, err := url.Parse(a.Val)
				require.NoError(t, err)
				if u.Scheme == "mailto" {
					require.Equal(t, "notify@beeftv.app", u.Opaque)
				} else {
					require.Equal(t, "https", u.Scheme)
					require.Contains(t, []string{"beeftv.cn"}, u.Hostname())
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
}

func TestEnterpriseEmailSuiteUsesOnlyBeefTVDestinations(t *testing.T) {
	site := SiteContextForMarket(SiteMarketEnterprise)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	templates := map[string]func() (string, string){
		"bind-new-email": func() (string, string) { return BuildEmailBindVerificationMail(site, "Ignored", "123456", 10, false) },
		"bind-old-email": func() (string, string) { return BuildEmailBindVerificationMail(site, "Ignored", "654321", 10, true) },
		"welcome":        func() (string, string) { return buildWelcomeEmail(site, "reader@example.com") },
		"verification":   func() (string, string) { return BuildEmailVerificationMail(site, "Ignored", "123456", 10) },
		"password-reset": func() (string, string) {
			return BuildPasswordResetMail(site, "Ignored", BuildPasswordResetLink(site, siteURL, "reader@example.com", "test-token"), 10)
		},
		"receipt": func() (string, string) {
			return buildBeefTVTopUpEmail("reader@example.com", "100.00", "100.00", "TEST-RECEIPT", "125.50")
		},
		"experience-credit": func() (string, string) {
			return buildUserEmailNotify(0, dto.NewNotify(dto.NotifyTypeActivityReward, "新用户体验额度已到账", "你已获得 ¥10.00 体验额度，可用于创作。", nil), SiteMarketEnterprise)
		},
		"balance": func() (string, string) {
			return renderBeefTVEmailNotify(dto.NewNotify(dto.NotifyTypeQuotaExceed, "余额提醒", "", []interface{}{"", "¥1.250000"}))
		},
		"cyber-warning": func() (string, string) {
			return buildRiskCyberWarningNoticeEmail("reader@example.com", now, "request-example", "example-model", site.Market)
		},
		"review": func() (string, string) {
			return buildRiskReviewNoticeEmail("reader@example.com", "policy_violation", now, "", "", site.Market)
		},
		"disabled": func() (string, string) {
			return buildRiskAccountDisabledNoticeEmail("reader@example.com", "policy_violation", "", site.Market)
		},
		"temporary-disabled": func() (string, string) {
			return buildRiskAccountTemporaryDisabledNoticeEmail("reader@example.com", "policy_violation", "", now, site.Market)
		},
		"restored": func() (string, string) { return buildRiskAccountRestoredNoticeEmail("reader@example.com", site.Market) },
	}
	for name, build := range templates {
		t.Run(name, func(t *testing.T) {
			subject, content := build()
			assertMigratedEnterpriseEmail(t, subject, content)
			if os.Getenv("WRITE_EMAIL_PREVIEW") != "" {
				path := filepath.Join(os.TempDir(), "enterprise-email-"+name+".html")
				require.NoError(t, os.WriteFile(path, []byte(content), 0600))
				t.Log(path)
			}
		})
	}
	_, content := BuildEmailVerificationMail(site, "Ignored", `<img src="https://evil.invalid">`, 10)
	require.Contains(t, content, "&lt;img")
	assertMigratedEnterpriseEmail(t, "test", content)
}

func TestEnterpriseReceiptUsesOrderWalletDespiteDifferentSignupSite(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.TopUp{}, &model.UserWallet{}))
	user := &model.User{Username: "email-" + common.GetUUID(), Password: "test", Email: "reader@example.com", Group: GlobalUserGroup, AffCode: common.GetUUID()[:8], Quota: 90000000}
	require.NoError(t, model.DB.Create(user).Error)
	require.NoError(t, model.DB.Create(&model.AnalyticsUserAttribution{UserID: user.Id, SignupMarket: SiteMarketGlobal}).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, SiteMarketEnterprise, 6250000))
	order := &model.TopUp{UserId: user.Id, TradeNo: "EMAIL-" + common.GetUUID(), ProductType: model.TopUpProductTypeEnterpriseCredit, Amount: 10, Money: 8.5, Status: common.TopUpStatusSuccess}
	require.NoError(t, model.DB.Create(order).Error)
	t.Cleanup(func() {
		model.DB.Where("id = ?", order.Id).Delete(&model.TopUp{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.UserWallet{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.AnalyticsUserAttribution{})
		model.DB.Delete(user)
	})
	type mail struct{ subject, body string }
	mailbox := make(chan mail, 4)
	old, oldTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	sendBeefTVTransactionalEmail = func(subject, to, content string) error { mailbox <- mail{subject, content}; return nil }
	sendTransactionalEmail = func(subject, to, content string) error { mailbox <- mail{subject, content}; return nil }
	t.Cleanup(func() { sendTransactionalEmail, sendBeefTVTransactionalEmail = old, oldTV })
	// Deliberately wrong caller amounts must not override the persisted order.
	SendTopUpReceiptForOrder(user.Id, 999, 999, order.TradeNo)
	select {
	case m := <-mailbox:
		assertMigratedEnterpriseEmail(t, m.subject, m.body)
		for _, amount := range []string{"¥8.50", "¥10.00", "¥12.50"} {
			require.Contains(t, m.body, amount)
		}
		require.NotContains(t, m.body, "999")
		require.NotContains(t, m.body, "$")
	case <-time.After(3 * time.Second):
		t.Fatal("receipt not dispatched")
	}
	SendTopUpReceiptForOrder(user.Id+1, 1, 1, order.TradeNo)
	SendTopUpReceiptForOrder(user.Id, 1, 1, "missing-order")
	require.NoError(t, model.DB.Model(order).Update("status", common.TopUpStatusPending).Error)
	SendTopUpReceiptForOrder(user.Id, 1, 1, order.TradeNo)
	select {
	case <-mailbox:
		t.Fatal("unverified receipt dispatched")
	default:
	}
	// The reverse case must also hold: enterprise signup, domestic purchase.
	require.NoError(t, model.DB.Model(&model.AnalyticsUserAttribution{}).Where("user_id = ?", user.Id).Update("signup_market", SiteMarketEnterprise).Error)
	require.NoError(t, model.DB.Model(order).Updates(map[string]interface{}{"status": common.TopUpStatusSuccess, "product_type": ""}).Error)
	SendTopUpReceiptForOrder(user.Id, 8.5, 10, order.TradeNo)
	select {
	case m := <-mailbox:
		require.Contains(t, m.body, topupURL)
		require.NotContains(t, m.body, "https://beeftv.cn/console/topup")
		require.NotContains(t, m.body, "https://beeftv.app/console/topup")
	case <-time.After(3 * time.Second):
		t.Fatal("domestic receipt not dispatched")
	}
}

func TestEnterpriseAccountMailRoutingSurvivesGroupChange(t *testing.T) {
	u := &model.User{Username: "account-email-" + common.GetUUID(), Password: "test", Group: GlobalUserGroup, AffCode: common.GetUUID()[:8]}
	require.NoError(t, model.DB.Create(u).Error)
	require.NoError(t, model.DB.Create(&model.AnalyticsUserAttribution{UserID: u.Id, SignupMarket: SiteMarketEnterprise}).Error)
	t.Cleanup(func() {
		model.DB.Where("user_id = ?", u.Id).Delete(&model.AnalyticsUserAttribution{})
		model.DB.Delete(u)
	})
	require.Equal(t, SiteMarketEnterprise, accountEmailMarket(u.Id), fmt.Sprint(u.Id))
	data := dto.NewNotify(dto.NotifyTypeQuotaExceed, "余额提醒", "余额", []interface{}{"", "¥1.25"})
	subject, content := buildUserEmailNotify(u.Id, data, SiteMarketEnterprise)
	assertMigratedEnterpriseEmail(t, subject, content)
	_, domestic := buildUserEmailNotify(u.Id, data, SiteMarketDomestic)
	require.Contains(t, domestic, logoURL)
	require.NotContains(t, domestic, "https://beeftv.cn/console")
	require.NotContains(t, domestic, "https://beeftv.app/console")
	_, global := buildUserEmailNotify(u.Id, data, SiteMarketGlobal)
	require.Contains(t, global, globalTopupURL)

	mailbox := make(chan string, 2)
	old := sendBeefTVTransactionalEmail
	sendBeefTVTransactionalEmail = func(subject, to, content string) error { mailbox <- content; return nil }
	t.Cleanup(func() { sendBeefTVTransactionalEmail = old })
	SendWelcomeEmailForUserOnSite(u.Id, "reader@example.com", SiteContextForMarket(SiteMarketEnterprise))
	SendRiskAccountRestoredNoticeEmailForUser(u.Id, "reader@example.com")
	for i := 0; i < 2; i++ {
		select {
		case content := <-mailbox:
			assertMigratedEnterpriseEmail(t, "test", content)
		case <-time.After(3 * time.Second):
			t.Fatal("account email not dispatched")
		}
	}
}
