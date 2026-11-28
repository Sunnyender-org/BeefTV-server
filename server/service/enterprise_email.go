package service

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// Account notices follow the durable signup site. Money-related messages must
// instead use their order or wallet market, since one account can use all sites.
func accountEmailMarket(userID int) string {
	if userID > 0 && model.DB != nil {
		var market string
		if err := model.DB.Model(&model.AnalyticsUserAttribution{}).Select("signup_market").Where("user_id = ?", userID).Limit(1).Scan(&market).Error; err == nil {
			if market == SiteMarketEnterprise || market == SiteMarketGlobal {
				return market
			}
		}
	}
	if IsGlobalSiteUser(userID) {
		return SiteMarketGlobal
	}
	return SiteMarketDomestic
}

// Enterprise wallet account mail now uses BeefTV, including legacy signups.
func renderAccountEmail(title, body, ctaText string, markets ...string) string {
	if emailBrandName(markets...) == "BeefTV" {
		return renderBeefTVEmail(title, body, ctaText, constant.BeefTVCNOrigin+"/console")
	}
	return renderEmail(title, body, ctaText, consoleURL)
}
