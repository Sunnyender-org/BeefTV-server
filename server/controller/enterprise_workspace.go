package controller

import (
	"net/http"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// GetEnterpriseWorkspace projects only the authenticated user's enterprise
// facts. It never synthesizes balances, orders, usage or purchasable models.
func GetEnterpriseWorkspace(c *gin.Context) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "Not found"})
		return
	}
	user, err := model.GetUserById(c.GetInt("id"), false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	wallet, err := model.GetUserWalletForMarket(user.Id, model.WalletMarketEnterprise)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	catalog := enterpriseAvailablePricing(c)
	publicModels := make([]gin.H, 0, len(catalog))
	for _, item := range catalog {
		publicModels = append(publicModels, gin.H{"model_name": item.ModelName, "description": item.Description, "supported_endpoint_types": item.SupportedEndpointTypes})
	}
	// Query through the existing controller endpoints for paginated Key, log and
	// order lists. The bootstrap contains no unbounded record dump.
	common.ApiSuccess(c, gin.H{
		"user":   gin.H{"id": user.Id, "username": user.Username, "display_name": user.DisplayName, "email": user.Email},
		"wallet": wallet, "currency": "CNY", "quota_per_unit": common.QuotaPerUnit,
		"api_base":      middleware.GetSiteContext(c).APIBase,
		"relay_enabled": service.EnterpriseRelayEnabled(),
		"models":        publicModels, "prices": enterprisePriceRows(catalog),
	})
}

func isEnterpriseVideoOnlyModel(modelName string) bool {
	if common.IsVideoOnlyModel(modelName) {
		return true
	}
	_, ok := ratio_setting.ResolveEnterpriseVideoModel(modelName)
	return ok
}

func enterpriseAvailablePricing(c *gin.Context) []model.Pricing {
	beeftvOnly := c != nil && middleware.GetSiteContext(c).Brand == "beeftv"
	catalog := make([]model.Pricing, 0)
	for _, item := range model.GetPricing() {
		if isRetiredCatalogModel(item.ModelName) {
			continue
		}
		source, configured := ratio_setting.EnterprisePricedModelSourceGroup(item.ModelName)
		groups := item.EnableGroup
		if beeftvOnly {
			groups = item.BeefTVEnableGroups
		}
		if configured && common.StringsContains(groups, source) {
			item.EnableGroup = nil
			item.BeefTVEnableGroups = nil
			if isEnterpriseVideoOnlyModel(item.ModelName) {
				item.SupportedEndpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
			}
			catalog = append(catalog, item)
		}
	}
	sort.Slice(catalog, func(i, j int) bool {
		return catalog[i].ModelName < catalog[j].ModelName
	})
	return catalog
}

func GetEnterpriseCatalog(c *gin.Context) {
	if middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		c.Status(http.StatusNotFound)
		return
	}
	rows := enterprisePriceRows(enterpriseAvailablePricing(c))
	body := gin.H{"models": rows, "currency": "CNY"}
	etag := computeWeakCatalogETag(enterprisePriceETagPrefix, body)
	c.Header("Cache-Control", "private, no-cache")
	appendVaryHeaders(c, "Accept-Encoding")
	if etag != "" {
		c.Header("ETag", etag)
		if writeNotModifiedIfETagMatches(c, etag) {
			return
		}
	}
	common.ApiSuccess(c, body)
}
