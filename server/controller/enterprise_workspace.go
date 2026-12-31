package controller

import (
	"net/http"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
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
	now := time.Now()
	membership, _ := model.ResolveEffectiveUserMembership(user.Id, now.Unix())
	teams, _ := listProjectedUserBeefTVTeams(user.Id, now)
	// Query through the existing controller endpoints for paginated Key, log and
	// order lists. The bootstrap contains no unbounded record dump.
	common.ApiSuccess(c, gin.H{
		"user":   gin.H{"id": user.Id, "username": user.Username, "display_name": user.DisplayName, "email": user.Email},
		"wallet": wallet, "currency": "CNY", "quota_per_unit": common.QuotaPerUnit,
		"api_base":      middleware.GetSiteContext(c).APIBase,
		"relay_enabled": service.EnterpriseRelayEnabled(),
		"models":        publicModels, "prices": enterprisePriceRows(catalog),
		"membership": membership,
		"teams":      teams,
	})
}

func isEnterpriseVideoOnlyModel(modelName string) bool {
	if common.IsVideoOnlyModel(modelName) {
		return true
	}
	_, ok := ratio_setting.ResolveEnterpriseVideoModel(modelName)
	return ok
}

func enterpriseModelEndpointTypes(modelName string) ([]constant.EndpointType, bool) {
	if _, isHy3D := ratio_setting.Hy3DForModel(modelName); isHy3D {
		return []constant.EndpointType{"3d"}, true
	}
	if isEnterpriseVideoOnlyModel(modelName) {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, true
	}
	return nil, false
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
			if endpoints, ok := enterpriseModelEndpointTypes(item.ModelName); ok {
				item.SupportedEndpointTypes = endpoints
			}
			catalog = append(catalog, item)
		}
	}
	sort.Slice(catalog, func(i, j int) bool {
		return catalog[i].ModelName < catalog[j].ModelName
	})
	return catalog
}

type enterpriseCatalogCapability struct {
	ImageCapabilities *dto.ImageCapabilityConfig         `json:"image_capabilities,omitempty"`
	VideoCapabilities map[string]any                     `json:"video_capabilities,omitempty"`
	MediaCapabilities map[string]dto.MediaTaskCapability `json:"media_capabilities,omitempty"`
}

func enterpriseCatalogCapabilities(models []dto.OpenAIModels) map[string]enterpriseCatalogCapability {
	out := make(map[string]enterpriseCatalogCapability, len(models))
	for _, entry := range models {
		var capEntry enterpriseCatalogCapability
		if entry.ImageCapabilities != nil {
			// Shallow copy without bulky ratio presets so the pricing catalog stays light
			// and never mutates the cached ImageCapabilityConfig pointer in gin.Context.
			imgCopy := *entry.ImageCapabilities
			imgCopy.Size.Presets = nil
			capEntry.ImageCapabilities = &imgCopy
		}
		if len(entry.VideoCapabilities) > 0 {
			capEntry.VideoCapabilities = entry.VideoCapabilities
		}
		if len(entry.MediaCapabilities) > 0 {
			capEntry.MediaCapabilities = entry.MediaCapabilities
		}
		if capEntry.ImageCapabilities != nil || len(capEntry.VideoCapabilities) > 0 || len(capEntry.MediaCapabilities) > 0 {
			out[entry.Id] = capEntry
		}
	}
	return out
}

const globalPriceETagPrefix = `W/"beeftv-global-prices-v1-`

func GetEnterpriseCatalog(c *gin.Context) {
	market := middleware.GetSiteContext(c).Market
	if market == service.SiteMarketGlobal {
		pricebook := BuildGlobalUSDPublicPricebook()
		body := gin.H{
			"models":          pricebook.Rows,
			"currency":        "USD",
			"pricebook_id":    pricebook.ID,
			"pricing_version": pricebook.Version,
		}
		etag := computeWeakCatalogETag(globalPriceETagPrefix, body)
		c.Header("Cache-Control", "private, no-cache")
		appendVaryHeaders(c, "Accept-Encoding")
		if etag != "" {
			c.Header("ETag", etag)
			if writeNotModifiedIfETagMatches(c, etag) {
				return
			}
		}
		common.ApiSuccess(c, body)
		return
	}
	if market != service.SiteMarketEnterprise {
		c.Status(http.StatusNotFound)
		return
	}
	snapshot := getEnterpriseCatalogSnapshot(c)
	body := gin.H{"models": snapshot.PriceRows, "currency": "CNY"}
	if sectionOrder := model.GetEnterprisePricingSectionOrder(); len(sectionOrder) > 0 {
		body["section_order"] = sectionOrder
	}
	if capabilities := enterpriseCatalogCapabilities(snapshot.Models); len(capabilities) > 0 {
		body["capabilities"] = capabilities
	}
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

// GetEnterprisePricingPreview returns enterprise pricing rows for root admins
// regardless of console hostname so the display and official-price editors can
// inspect live categories, ordering, and discounts from any admin host.
func GetEnterprisePricingPreview(c *gin.Context) {
	rows := enterprisePriceRows(enterpriseAvailablePricing(c))
	body := gin.H{
		"models":   rows,
		"currency": "CNY",
	}
	if sectionOrder := model.GetEnterprisePricingSectionOrder(); len(sectionOrder) > 0 {
		body["section_order"] = sectionOrder
	}
	common.ApiSuccess(c, body)
}
