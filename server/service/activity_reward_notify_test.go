package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestActivityRewardUsesWalletBrandAndConfiguredRecipient(t *testing.T) {
	oldLimit := constant.NotifyLimitCount
	constant.NotifyLimitCount = 20
	t.Cleanup(func() { constant.NotifyLimitCount = oldLimit })
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	old, oldTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail, sendBeefTVTransactionalEmail = old, oldTV })
	for _, tc := range []struct{ market, signup, body, sender, link string }{
		{SiteMarketEnterprise, SiteMarketDomestic, "你已获得 ¥10.00 体验额度，可用于创作。", "BeefTV", "https://beeftv.app/console"},
		{SiteMarketEnterprise, SiteMarketEnterprise, "你已获得 ¥10.00 体验额度，可用于创作。", "BeefTV", "https://beeftv.app/console"},
		{SiteMarketDomestic, SiteMarketEnterprise, "你已获得体验额度。", "BeefAPI", "https://beefapi.com"},
		{SiteMarketGlobal, SiteMarketEnterprise, "You received $10.00 in trial credit.", "BeefAPI", "https://global.beefapi.com/console"},
	} {
		t.Run(tc.market+"-signup-"+tc.signup, func(t *testing.T) {
			u := &model.User{Username: common.GetUUID(), Email: "account@example.invalid", AffCode: common.GetUUID()[:8], Setting: `{"notification_email":"notice@example.invalid"}`}
			require.NoError(t, model.DB.Create(u).Error)
			require.NoError(t, model.DB.Create(&model.AnalyticsUserAttribution{UserID: u.Id, SignupMarket: tc.signup, SignupEntryHost: "enterprise.beefapi.com"}).Error)
			t.Cleanup(func() {
				model.DB.Where("user_id = ?", u.Id).Delete(&model.AnalyticsUserAttribution{})
				model.DB.Delete(u)
			})
			var sender, recipient, body string
			sendTransactionalEmail = func(subject, to, content string) error { sender, recipient, body = "BeefAPI", to, content; return nil }
			sendBeefTVTransactionalEmail = func(subject, to, content string) error { sender, recipient, body = "BeefTV", to, content; return nil }
			require.NoError(t, notifyActivityReward(model.ActivityRewardNotification{UserId: u.Id, Title: "Credit added", Content: tc.body, Market: tc.market}))
			require.Equal(t, tc.sender, sender)
			require.Equal(t, "notice@example.invalid", recipient)
			require.Contains(t, body, tc.body)
			require.Contains(t, body, tc.link)
			require.NotContains(t, body, "market=")
			if tc.market == SiteMarketEnterprise {
				require.NotContains(t, body, "BeefAPI")
				require.NotContains(t, body, "beefapi.com")
			}
		})
	}
}
