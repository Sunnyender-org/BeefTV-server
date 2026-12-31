package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	BeefTVCatalogETagHeader      = "X-BeefTV-Catalog-ETag"
	BeefTVCatalogPricingHeader   = "X-BeefTV-Catalog-Pricing"
	enterpriseCatalogSnapshotKey = "enterprise_catalog_snapshot"
	enterpriseCatalogETagPrefix  = `W/"beeftv-cat-v1-`
	enterprisePriceETagPrefix    = `W/"beeftv-prices-v1-`
)

type enterpriseCatalogSnapshot struct {
	Models    []dto.OpenAIModels
	PriceRows []enterpriseModelPrice
	ETag      string
}

type enterpriseCatalogETagInput struct {
	Models        []dto.OpenAIModels `json:"models"`
	MediaProtocol any                `json:"media_protocol,omitempty"`
}

func getEnterpriseCatalogSnapshot(c *gin.Context) enterpriseCatalogSnapshot {
	if c != nil {
		if cached, ok := c.Get(enterpriseCatalogSnapshotKey); ok {
			if snapshot, valid := cached.(enterpriseCatalogSnapshot); valid {
				return snapshot
			}
		}
	}

	available := enterpriseAvailablePricing(c)
	limited, allow := service.TokenModelAllowlist(c)
	excluded := common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels)
	filtered := available
	if limited || len(excluded) > 0 {
		filtered = make([]model.Pricing, 0, len(available))
		for _, item := range available {
			if limited && !allow[item.ModelName] {
				continue
			}
			if model.TeamModelExcluded(excluded, item.ModelName) {
				continue
			}
			filtered = append(filtered, item)
		}
	}
	if service.IsExternalAPIKeyContext(c) {
		if operation_setting.IsExternalAPIDisabled() {
			filtered = nil
		} else {
			allowedExternal := make([]model.Pricing, 0, len(filtered))
			for _, item := range filtered {
				source, configured := ratio_setting.EnterprisePricedModelSourceGroup(item.ModelName)
				if configured && !service.ModelBlockedByExternalAPIPolicyForGroups([]string{source}, item.ModelName) {
					allowedExternal = append(allowedExternal, item)
				}
			}
			filtered = allowedExternal
		}
	}
	priceRows := enterprisePriceRows(filtered)
	models := buildEnterpriseOpenAIModels(c, filtered, priceRows)
	etag := computeWeakCatalogETag(enterpriseCatalogETagPrefix, enterpriseCatalogETagInput{
		Models:        models,
		MediaProtocol: service.MediaProtocol(),
	})
	snapshot := enterpriseCatalogSnapshot{
		Models:    models,
		PriceRows: priceRows,
		ETag:      etag,
	}

	if c != nil {
		c.Set(enterpriseCatalogSnapshotKey, snapshot)
	}
	return snapshot
}

func buildEnterpriseOpenAIModels(c *gin.Context, filtered []model.Pricing, priceRows []enterpriseModelPrice) []dto.OpenAIModels {
	priceByModel := make(map[string]enterpriseModelPrice, len(priceRows))
	for _, row := range priceRows {
		priceByModel[row.ModelName] = row
	}
	ownedBy := "beefapi"
	if service.IsDedicatedBeefTVServer() || (c != nil && c.Request != nil && middleware.GetSiteContext(c).Brand == "beeftv") {
		ownedBy = "beeftv"
	}
	out := make([]dto.OpenAIModels, 0, len(filtered))
	displayOverrides := model.GetEnterprisePricingDisplayOverrides()
	groupResolvers := map[string]func(string) []constant.EndpointType{}
	for _, p := range filtered {
		source, _ := ratio_setting.EnterprisePricedModelSourceGroup(p.ModelName)
		resolveEndpoints, ok := groupResolvers[source]
		if !ok {
			resolveEndpoints = model.ResolveSupportEndpointTypesForGroups([]string{source})
			groupResolvers[source] = resolveEndpoints
		}
		entry := dto.OpenAIModels{
			Id:                     p.ModelName,
			Object:                 "model",
			Created:                1626777600,
			OwnedBy:                ownedBy,
			SupportedEndpointTypes: resolveEndpoints(p.ModelName),
		}
		if row, hasPrice := priceByModel[p.ModelName]; hasPrice {
			rowCopy := row
			entry.Pricing = &rowCopy
		}
		applyEnterpriseVideoModelCapabilities(&entry)
		if endpoints, ok := enterpriseModelEndpointTypes(entry.Id); ok {
			entry.SupportedEndpointTypes = endpoints
		}
		applyImageModelCapabilities(c, &entry, []string{source})
		applyDeclaredModelContextWindow(&entry)
		applyDeclaredModelInputModalities(&entry)
		applyDeclaredModelMediaReviewSupport(&entry)
		applyDeclaredModelReasoningEfforts(&entry)
		applyDeclaredModelType(&entry)
		applyEnterpriseModelDisplayNameWithOverrides(&entry, displayOverrides)
		out = append(out, entry)
	}
	return out
}

// enterpriseModelDisplayNames maps catalog model IDs whose console pricing
// label differs from their exact API ID. Only read-only display metadata is
// set here; request routing always uses entry.Id.
var enterpriseModelDisplayNames = map[string]string{
	"dola-seedream-5-5-261028":          "Seedream 5.5",
	"qwen-image-3.5":                    "Qwen Image 3.5",
	"dola-seedream-5-0-pro-260628":      "Seedream 5.0 Pro",
	"dola-seedream-5-0-flash-260915":    "Seedream 5.0 Flash",
	"seedream-5-0-260128":               "Seedream 5.0 Lite",
	"seedream-4-5-251128":               "Seedream 4.5",
	"seedream-4-0-250828":               "Seedream 4.0",
	"seedance-2.0":                      "Seedance 2.0",
	"seedance-2.5":                      "Seedance 2.5",
	"seedance-2.5-flash":                "Seedance 2.5 Flash",
	"seedance-2.0-portrait":             "Seedance 2.0",
	"seedance-2.5-portrait":             "Seedance 2.5",
	"video-subtitle-erase":              "视频去字幕（标准无痕）",
	"video-subtitle-erase-mega":         "视频去字幕（大模型精擦）",
	"video-watermark-erase":             "视频去水印",
	"video-privacy-protect":             "隐私打码",
	"tencent-video-enhance-real":        "长视频 · 实拍清晰",
	"tencent-video-enhance-anime":       "长视频 · 动漫 / AI 清晰",
	"tencent-video-enhance-seedance2":   "AI 生成视频增强",
	"tencent-video-restore":             "老片画质修复",
	"flashvsr-plus-beeftv":              "短视频超分",
	"seedvr2-beeftv":                    "高清图片超分",
	"birefnet-beeftv":                   "BiRefNet 图片抠图",
	"scene-3d-beeftv":                   "单图 3D 场景重建",
	"video-depth-anything-small-beeftv": "Video Depth Anything Small",
	"beeftv-web-search":                 "联网搜索",
	"beeftv-web-fetch":                  "网页读取",
}

func applyEnterpriseModelDisplayName(entry *dto.OpenAIModels) {
	applyEnterpriseModelDisplayNameWithOverrides(entry, model.GetEnterprisePricingDisplayOverrides())
}

func applyEnterpriseModelDisplayNameWithOverrides(entry *dto.OpenAIModels, overrides map[string]model.EnterprisePricingDisplayOverride) {
	if entry == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(entry.Id))
	if ov, ok := overrides[key]; ok && ov.DisplayName != "" {
		entry.DisplayName = ov.DisplayName
		return
	}
	if strings.TrimSpace(entry.DisplayName) != "" {
		return
	}
	if label, ok := enterpriseModelDisplayNames[key]; ok {
		entry.DisplayName = label
	}
}

func setEnterpriseCatalogETagHeader(c *gin.Context) string {
	if c == nil || middleware.GetSiteContext(c).Market != service.SiteMarketEnterprise {
		return ""
	}
	snapshot := getEnterpriseCatalogSnapshot(c)
	if snapshot.ETag != "" {
		c.Header(BeefTVCatalogETagHeader, snapshot.ETag)
	}
	return snapshot.ETag
}

func computeWeakCatalogETag(prefix string, payload any) string {
	encoded, err := common.Marshal(payload)
	if err != nil {
		return ""
	}
	return prefix + common.Sha256(encoded)[:32] + `"`
}

func appendVaryHeaders(c *gin.Context, fields ...string) {
	if c == nil {
		return
	}
	existing := map[string]bool{}
	for _, value := range c.Writer.Header().Values("Vary") {
		for _, field := range strings.Split(value, ",") {
			if trimmed := strings.ToLower(strings.TrimSpace(field)); trimmed != "" {
				existing[trimmed] = true
			}
		}
	}
	for _, field := range fields {
		trimmed := strings.TrimSpace(field)
		if trimmed == "" || existing[strings.ToLower(trimmed)] {
			continue
		}
		c.Writer.Header().Add("Vary", trimmed)
		existing[strings.ToLower(trimmed)] = true
	}
}

func writeNotModifiedIfETagMatches(c *gin.Context, etag string) bool {
	if etag == "" || !weakETagListMatches(c.GetHeader("If-None-Match"), etag) {
		return false
	}
	c.Status(http.StatusNotModified)
	c.Writer.WriteHeaderNow()
	return true
}

func weakETagListMatches(ifNoneMatch, currentETag string) bool {
	candidates := splitETagList(ifNoneMatch)
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" {
			return true
		}
	}
	current := normalizeWeakETag(currentETag)
	if current == "" {
		return false
	}
	for _, candidate := range candidates {
		if normalizeWeakETag(candidate) == current {
			return true
		}
	}
	return false
}

func normalizeWeakETag(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && strings.EqualFold(value[:2], "W/") {
		value = strings.TrimSpace(value[2:])
	}
	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return ""
	}
	return value
}

func splitETagList(value string) []string {
	parts := make([]string, 0, 1)
	start := 0
	inQuotes := false
	for index, char := range value {
		switch char {
		case '"':
			inQuotes = !inQuotes
		case ',':
			if !inQuotes {
				parts = append(parts, value[start:index])
				start = index + 1
			}
		}
	}
	parts = append(parts, value[start:])
	return parts
}
