package service

import (
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBeefTVBrandKeepsEnterpriseWalletContext(t *testing.T) {
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "false")
	tv := ResolveSiteContext("BEEFTV.APP:443")
	legacy := ResolveSiteContext("enterprise.beefapi.com")
	require.Equal(t, "beeftv", tv.Brand)
	require.Equal(t, "beeftv", tv.SiteVariant)
	require.Equal(t, SiteMarketEnterprise, tv.Market)
	require.Equal(t, legacy.Market, tv.Market)
	require.Equal(t, legacy.PricebookID, tv.PricebookID)
	require.Equal(t, legacy.DisplayCurrency, tv.DisplayCurrency)
	require.Equal(t, "https://beeftv.app/", tv.AppOrigin)
	require.Equal(t, "https://beeftv.app/v1", tv.APIBase)
	require.Equal(t, "zh-CN", SiteLocaleForHost("beeftv.app"))
	require.NotEqual(t, "beeftv", legacy.Brand)
	require.Equal(t, "https://enterprise.beefapi.com/", SiteContextForMarket(SiteMarketEnterprise).AppOrigin)
	for _, host := range []string{"beeftv.app.evil.test", "evil.beeftv.app", "beeftv.localhost"} {
		require.NotEqual(t, SiteMarketEnterprise, ResolveSiteContext(host).Market, host)
	}
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	preview := ResolveSiteContext("beeftv.localhost:35181")
	require.Equal(t, "beeftv", preview.Brand)
	require.Equal(t, SiteMarketEnterprise, preview.Market)
	require.Equal(t, "http://beeftv.localhost:35181/", preview.AppOrigin)
}

func TestBeefTVPersistedTopUpOriginOwnsReturnDestination(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "topup.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TopUp{}))
	for i, tc := range []struct{ name, product, host, origin, market string }{
		{"BeefTV enterprise", model.TopUpProductTypeEnterpriseCredit, "beeftv.app", "https://beeftv.app/", SiteMarketEnterprise},
		{"BeefTV CN enterprise", model.TopUpProductTypeEnterpriseCredit, "beeftv.cn", "https://beeftv.cn/", SiteMarketEnterprise},
		{"BeefTV CN www enterprise", model.TopUpProductTypeEnterpriseCredit, "www.beeftv.cn", "https://beeftv.cn/", SiteMarketEnterprise},
		{"BeefTV app www enterprise", model.TopUpProductTypeEnterpriseCredit, "www.beeftv.app", "https://beeftv.app/", SiteMarketEnterprise},
		{"legacy enterprise", model.TopUpProductTypeEnterpriseCredit, "enterprise.beefapi.com", "https://enterprise.beefapi.com/", SiteMarketEnterprise},
		{"pre-brand enterprise order", model.TopUpProductTypeEnterpriseCredit, "", "https://enterprise.beefapi.com/", SiteMarketEnterprise},
		{"untrusted persisted host", model.TopUpProductTypeEnterpriseCredit, "evil.test", "https://enterprise.beefapi.com/", SiteMarketEnterprise},
		{"lookalike persisted host", model.TopUpProductTypeEnterpriseCredit, "beeftv.app.evil.test", "https://enterprise.beefapi.com/", SiteMarketEnterprise},
		{"lookalike CN persisted host", model.TopUpProductTypeEnterpriseCredit, "beeftv.cn.evil.test", "https://enterprise.beefapi.com/", SiteMarketEnterprise},
		{"domestic wallet cannot become enterprise", "", "beeftv.app", "https://beefapi.com/", SiteMarketDomestic},
		{"domestic wallet cannot become enterprise via cn", "", "beeftv.cn", "https://beefapi.com/", SiteMarketDomestic},
		{"global wallet cannot become enterprise", "global_credit", "beeftv.app", "https://global.beefapi.com/", SiteMarketGlobal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := model.TopUp{Id: i + 1, TradeNo: tc.name, ProductType: tc.product, EntryHost: tc.host}
			require.NoError(t, db.Create(&order).Error)
			var restored model.TopUp
			require.NoError(t, db.First(&restored, order.Id).Error)
			require.Equal(t, tc.host, restored.EntryHost)
			require.Equal(t, tc.market, restored.WalletMarket())
			site := SiteContextForTopUp(&restored)
			require.Equal(t, tc.origin, site.AppOrigin)
			require.Equal(t, tc.market, site.Market)
		})
	}
	require.Equal(t, "https://beefapi.com/", SiteContextForTopUp(nil).AppOrigin)
}
