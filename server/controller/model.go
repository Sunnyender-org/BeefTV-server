package controller

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/ai360"
	"github.com/QuantumNous/new-api/relay/channel/lingyiwanwu"
	"github.com/QuantumNous/new-api/relay/channel/minimax"
	"github.com/QuantumNous/new-api/relay/channel/moonshot"
	taskfal "github.com/QuantumNous/new-api/relay/channel/task/fal"
	taskhiggsfield "github.com/QuantumNous/new-api/relay/channel/task/higgsfield"
	tasksandai "github.com/QuantumNous/new-api/relay/channel/task/sandai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

// https://platform.openai.com/docs/api-reference/models/list

var openAIModels []dto.OpenAIModels
var openAIModelsMap map[string]dto.OpenAIModels
var channelId2Models map[int][]string

func isRetiredCatalogModel(id string) bool {
	return ratio_setting.SeedancePortraitBase(id) != ""
}

func modelHasConfiguredPriceForGroup(modelName, group string, acceptUnset bool) bool {
	if _, ok := ratio_setting.ResolveVideoModel(modelName, group); ok {
		return true
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(modelName) && ratio_setting.IsCNYPricebookGroup(group) {
		return true
	}
	if _, ok := ratio_setting.Hy3DForModel(modelName); ok && group == ratio_setting.EnterpriseBillingGroup {
		return true
	}
	if _, ok := ratio_setting.TokenHubPrevisPricingFor(modelName); ok && group == ratio_setting.EnterpriseBillingGroup {
		return true
	}
	if acceptUnset {
		return true
	}
	if group == ratio_setting.GlobalUSDPricebookGroup {
		_, ok := ratio_setting.GetGlobalUSDModelPrice(modelName)
		return ok
	}
	if (constant.TencentImageFamily(modelName) != "" || constant.SeedreamFamily(modelName) != "" || constant.IsKlingV4ImageModel(modelName) || constant.IsNanoBanana3Model(modelName) || constant.IsQwenImage35Model(modelName) || modelName == constant.MidjourneyV82Model) && ratio_setting.IsCNYPricebookGroup(group) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
		_, ok := ratio_setting.ResolveWorkBuddyCNYModelPrice(modelName)
		return ok
	}
	_, _, ok := ratio_setting.GetModelRatioOrPrice(modelName)
	return ok
}

func init() {
	// https://platform.openai.com/docs/models/model-endpoint-compatibility
	for i := 0; i < constant.APITypeDummy; i++ {
		if i == constant.APITypeAIProxyLibrary {
			continue
		}
		adaptor := relay.GetAdaptor(i)
		if adaptor == nil {
			continue
		}
		channelName := adaptor.GetChannelName()
		modelNames := adaptor.GetModelList()
		for _, modelName := range modelNames {
			openAIModels = append(openAIModels, dto.OpenAIModels{
				Id:      modelName,
				Object:  "model",
				Created: 1626777600,
				OwnedBy: channelName,
			})
		}
	}
	for _, modelName := range ai360.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: ai360.ChannelName,
		})
	}
	for _, modelName := range moonshot.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: moonshot.ChannelName,
		})
	}
	for _, modelName := range lingyiwanwu.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: lingyiwanwu.ChannelName,
		})
	}
	for _, modelName := range minimax.ModelList {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: minimax.ChannelName,
		})
	}
	for modelName, _ := range constant.MidjourneyModel2Action {
		openAIModels = append(openAIModels, dto.OpenAIModels{
			Id:      modelName,
			Object:  "model",
			Created: 1626777600,
			OwnedBy: "midjourney",
		})
	}
	openAIModelsMap = make(map[string]dto.OpenAIModels)
	openAIModels = append(openAIModels, dto.OpenAIModels{Id: taskfal.Model, Object: "model", Created: 1626777600, OwnedBy: "fal.ai"})
	openAIModels = append(openAIModels, dto.OpenAIModels{Id: taskhiggsfield.Model, Object: "model", Created: 1626777600, OwnedBy: "higgsfield"})
	for _, aiModel := range openAIModels {
		openAIModelsMap[aiModel.Id] = aiModel
	}
	channelId2Models = make(map[int][]string)
	channelId2Models[constant.ChannelTypeFal] = []string{taskfal.Model}
	channelId2Models[constant.ChannelTypeHiggsfield] = []string{taskhiggsfield.Model}
	channelId2Models[constant.ChannelTypeSandAI] = []string{tasksandai.Model}
	for i := 1; i <= constant.ChannelTypeDummy; i++ {
		apiType, success := common.ChannelType2APIType(i)
		if !success || apiType == constant.APITypeAIProxyLibrary {
			continue
		}
		meta := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: i,
		}}
		adaptor := relay.GetAdaptor(apiType)
		if adaptor == nil {
			continue
		}
		adaptor.Init(meta)
		channelId2Models[i] = adaptor.GetModelList()
	}
	openAIModels = lo.UniqBy(openAIModels, func(m dto.OpenAIModels) string {
		return m.Id
	})
}

func ListModels(c *gin.Context, modelType int) {
	userOpenAiModels := make([]dto.OpenAIModels, 0)
	userId := c.GetInt("id")
	userGroup := ""
	if userId > 0 {
		userGroup, _ = model.GetUserGroup(userId, false)
	}

	acceptUnsetRatioModel := operation_setting.SelfUseModeEnabled
	if !acceptUnsetRatioModel {
		userId := c.GetInt("id")
		if userId > 0 {
			userSettings, _ := model.GetUserSetting(userId, false)
			if userSettings.AcceptUnsetRatioModel {
				acceptUnsetRatioModel = true
			}
		}
	}

	modelLimitEnable := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	isEnterpriseMarket := middleware.GetSiteContext(c).Market == service.SiteMarketEnterprise
	enterpriseCatalogETag := ""
	if isEnterpriseMarket {
		snapshot := getEnterpriseCatalogSnapshot(c)
		userOpenAiModels = snapshot.Models
		enterpriseCatalogETag = snapshot.ETag
	} else if modelLimitEnable {
		s, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
		var tokenModelLimit map[string]bool
		if ok {
			tokenModelLimit = s.(map[string]bool)
		} else {
			tokenModelLimit = map[string]bool{}
		}
		for allowModel, _ := range tokenModelLimit {
			if isRetiredCatalogModel(allowModel) {
				continue
			}
			priceGroup := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
			if priceGroup == "" {
				priceGroup = userGroup
			}
			if !modelHasConfiguredPriceForGroup(allowModel, priceGroup, acceptUnsetRatioModel) {
				continue
			}
			if oaiModel, ok := openAIModelsMap[allowModel]; ok {
				oaiModel.SupportedEndpointTypes = model.GetModelSupportEndpointTypes(allowModel)
				userOpenAiModels = append(userOpenAiModels, oaiModel)
			} else {
				userOpenAiModels = append(userOpenAiModels, dto.OpenAIModels{
					Id:                     allowModel,
					Object:                 "model",
					Created:                1626777600,
					OwnedBy:                "custom",
					SupportedEndpointTypes: model.GetModelSupportEndpointTypes(allowModel),
				})
			}
		}
	} else {
		if userId <= 0 || userGroup == "" {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "get user group failed",
			})
			return
		}
		group := userGroup
		tokenGroup := common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
		if tokenGroup != "" {
			group = tokenGroup
		}
		var models []string
		if tokenGroup == "auto" {
			for _, autoGroup := range service.GetUserAutoGroup(userGroup) {
				groupModels := model.GetGroupEnabledModels(autoGroup)
				for _, g := range groupModels {
					if !common.StringsContains(models, g) {
						models = append(models, g)
					}
				}
			}
		} else {
			models = model.GetGroupEnabledModels(group)
		}
		for _, modelName := range models {
			if isRetiredCatalogModel(modelName) {
				continue
			}
			if !modelHasConfiguredPriceForGroup(modelName, group, acceptUnsetRatioModel) {
				continue
			}
			if oaiModel, ok := openAIModelsMap[modelName]; ok {
				oaiModel.SupportedEndpointTypes = model.GetModelSupportEndpointTypes(modelName)
				userOpenAiModels = append(userOpenAiModels, oaiModel)
			} else {
				userOpenAiModels = append(userOpenAiModels, dto.OpenAIModels{
					Id:                     modelName,
					Object:                 "model",
					Created:                1626777600,
					OwnedBy:                "custom",
					SupportedEndpointTypes: model.GetModelSupportEndpointTypes(modelName),
				})
			}
		}
	}
	if !isEnterpriseMarket {
		catalogGroup := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTokenGroup))
		if catalogGroup == "" {
			catalogGroup = userGroup
		}
		if service.IsExternalAPIKeyContext(c) {
			if operation_setting.IsExternalAPIDisabled() {
				userOpenAiModels = []dto.OpenAIModels{}
			} else {
				policyGroups := []string{catalogGroup}
				if catalogGroup == "auto" {
					policyGroups = service.GetUserAutoGroup(userGroup)
				}
				filteredExternal := make([]dto.OpenAIModels, 0, len(userOpenAiModels))
				for _, entry := range userOpenAiModels {
					if !service.ModelBlockedByExternalAPIPolicyForGroups(policyGroups, entry.Id) {
						filteredExternal = append(filteredExternal, entry)
					}
				}
				userOpenAiModels = filteredExternal
			}
		}
		siteCtx := middleware.GetSiteContext(c)
		for i := range userOpenAiModels {
			entryGroup := catalogGroup
			applyVideoModelCapabilities(&userOpenAiModels[i], entryGroup)
			imageGroups := []string{entryGroup}
			if entryGroup == "auto" {
				imageGroups = service.GetUserAutoGroup(userGroup)
			}
			applyImageModelCapabilities(c, &userOpenAiModels[i], imageGroups)
			applyDeclaredModelContextWindow(&userOpenAiModels[i])
			applyDeclaredModelInputModalities(&userOpenAiModels[i])
			applyDeclaredModelMediaReviewSupport(&userOpenAiModels[i])
			applyDeclaredModelReasoningEfforts(&userOpenAiModels[i])
			applyDeclaredModelType(&userOpenAiModels[i])
			if siteCtx.Market == service.SiteMarketGlobal {
				localizeOpenAIModelForGlobal(&userOpenAiModels[i], siteCtx.APIBase)
			}
		}
	}

	switch modelType {
	case constant.ChannelTypeAnthropic, constant.ChannelTypeClaudeWeb:
		useranthropicModels := make([]dto.AnthropicModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			useranthropicModels[i] = toAnthropicModel(model)
		}
		c.JSON(200, gin.H{
			"data": useranthropicModels,
			"first_id": func() string {
				if len(useranthropicModels) == 0 {
					return ""
				}
				return useranthropicModels[0].ID
			}(),
			"has_more": false,
			"last_id": func() string {
				if len(useranthropicModels) == 0 {
					return ""
				}
				return useranthropicModels[len(useranthropicModels)-1].ID
			}(),
		})
	case constant.ChannelTypeGemini:
		userGeminiModels := make([]dto.GeminiModel, len(userOpenAiModels))
		for i, model := range userOpenAiModels {
			userGeminiModels[i] = dto.GeminiModel{
				Name:        model.Id,
				DisplayName: model.Id,
			}
		}
		c.JSON(200, gin.H{
			"models":        userGeminiModels,
			"nextPageToken": nil,
		})
	default:
		if isEnterpriseMarket && enterpriseCatalogETag != "" {
			c.Header("Cache-Control", "private, no-cache")
			appendVaryHeaders(c, "Authorization", "Accept-Encoding")
			c.Header("ETag", enterpriseCatalogETag)
			c.Header(BeefTVCatalogETagHeader, enterpriseCatalogETag)
			c.Header(BeefTVCatalogPricingHeader, "inline")
			if writeNotModifiedIfETagMatches(c, enterpriseCatalogETag) {
				return
			}
		}
		c.JSON(200, gin.H{
			"success":        true,
			"data":           userOpenAiModels,
			"object":         "list",
			"media_protocol": service.MediaProtocol(),
		})
	}
}

// ListPublicModels 处理无 token 的 GET /v1/models 探测请求——返回 global 分组
// 当前可用（ability 启用且已在 global 价目表定价）模型的 OpenAI 标准格式响应。
//
// 用途：Hermes / OpenAI SDK / 各种第三方客户端在保存配置前，常常用 base_url +
// /v1/models（不带 Authorization 头）做一次"端点是否合法"的快速探测。OpenAI
// 协议本身要求 /v1/models 鉴权，所以走 TokenAuth 路径会 401，客户端只能
// 显示 warning 提醒用户"无法验证"。这条公开 fallback 让裸探测拿到合法的
// JSON 模型列表，UX 友好且不破坏鉴权场景（带 token 时仍走精确分组 ListModels）。
//
// 只返回 global 分组而不是全平台并集：匿名探测的调用方就是 global key 用户，
// 若把其它分组独有的模型也列出来，客户端会让用户选到 global 下根本没有渠道
// 的模型，请求时再报 503。不返回 token 分组、不返回价格、不返回 channel 拓扑。
func ListPublicModels(c *gin.Context) {
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketEnterprise {
		c.JSON(200, gin.H{"object": "list", "data": enterprisePublicOpenAIModels(c), "media_protocol": service.MediaProtocol()})
		return
	}
	names := model.GetGroupEnabledModels(ratio_setting.GlobalUSDPricebookGroup)
	resolveEndpoints := model.ResolveSupportEndpointTypesForGroups([]string{ratio_setting.GlobalUSDPricebookGroup})
	out := make([]dto.OpenAIModels, 0, len(names))
	defaultOwnedBy := "beefapi"
	if service.IsDedicatedBeefTVServer() || service.ResolveSiteContext(c.Request.Host).Brand == "beeftv" {
		defaultOwnedBy = "beeftv"
	}
	created := int64(1626777600) // 与 ListModels 默认 OwnedBy=custom 路径一致
	for _, name := range names {
		if isRetiredCatalogModel(name) {
			continue
		}
		if !modelHasConfiguredPriceForGroup(name, ratio_setting.GlobalUSDPricebookGroup, operation_setting.SelfUseModeEnabled) {
			continue
		}
		entry := dto.OpenAIModels{
			Id:                     name,
			Object:                 "model",
			Created:                int(created),
			OwnedBy:                defaultOwnedBy,
			SupportedEndpointTypes: resolveEndpoints(name),
		}
		if oai, ok := openAIModelsMap[name]; ok {
			entry.OwnedBy = oai.OwnedBy
			if oai.Created > 0 {
				entry.Created = oai.Created
			}
		}
		siteCtx := middleware.GetSiteContext(c)
		applyVideoModelCapabilities(&entry, ratio_setting.GlobalUSDPricebookGroup)
		applyImageModelCapabilities(c, &entry, []string{ratio_setting.GlobalUSDPricebookGroup})
		applyDeclaredModelContextWindow(&entry)
		applyDeclaredModelInputModalities(&entry)
		applyDeclaredModelMediaReviewSupport(&entry)
		applyDeclaredModelReasoningEfforts(&entry)
		applyDeclaredModelType(&entry)
		if siteCtx.Market == service.SiteMarketGlobal || service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketGlobal {
			apiBase := siteCtx.APIBase
			if apiBase == "" {
				apiBase = service.ResolveSiteContext(c.Request.Host).APIBase
			}
			localizeOpenAIModelForGlobal(&entry, apiBase)
		}
		out = append(out, entry)
	}
	c.JSON(http.StatusOK, gin.H{
		"object":         "list",
		"media_protocol": service.MediaProtocol(),
		"data":           out,
	})
}

const (
	grokFullContextWindow     = 500000
	grokResidualContextWindow = 256000
)

func isGrokResidualGroup(group string) bool {
	group = strings.TrimSpace(group)
	if group == "" {
		return false
	}
	if strings.Contains(group, "残血") {
		return true
	}
	// grok特惠 is the public residual SKU: 256k and no native X search.
	if strings.Contains(group, "grok") && strings.Contains(group, "特惠") {
		return true
	}
	switch strings.ToLower(group) {
	case "grok-lite", "grok_lite", "grok-residual", "grok_residual":
		return true
	default:
		return false
	}
}

const (
	cursorKimiK3ContextWindow      = 1000000
	cursorKimiK27ContextWindow     = 240000
	cursorGLM52ContextWindow       = 1000000
	cursorComposer25ContextWindow  = 200000
	cursorLunaContextWindow        = 1000000
	cursorGemini31ContextWindow    = 1000000
	tokenHubMiniMaxM4ContextWindow = 1024000
	qwen38OmniFlashContextWindow   = 1000000
	coze22TurboContextWindow       = 1000000
	kimiK32FlashContextWindow      = 1048576
)

func declaredModelContextWindow(modelName string) int {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "kimi-k3":
		return cursorKimiK3ContextWindow
	case "kimi-k2.7-code":
		return cursorKimiK27ContextWindow
	case "glm-5.2":
		return cursorGLM52ContextWindow
	case "composer-2.5", "composer-2.5-fast":
		return cursorComposer25ContextWindow
	case "gpt-5.6-luna":
		return cursorLunaContextWindow
	case "gemini-3.1-pro":
		return cursorGemini31ContextWindow
	case "minimax-m4":
		return tokenHubMiniMaxM4ContextWindow
	case "qwen3.8-omni-flash":
		return qwen38OmniFlashContextWindow
	case "coze-2-2-turbo", "coze-2-2-turbo-261215":
		return coze22TurboContextWindow
	case "kimi-k3.2-flash", "kimi-k3-2-flash-261221":
		return kimiK32FlashContextWindow
	default:
		return 0
	}
}

func declaredModelInputModalities(modelName string) []string {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "deepseek-v4-pro":
		return []string{"text"}
	case "deepseek-v4.1-flash",
		"wand-vega-vl-1.0-lite":
		return []string{"text", "image"}
	case "glm-5.3-flash",
		"glm-5.4",
		"kimi-k3.1-pro",
		"kimi-k3.2-flash",
		"kimi-k3-2-flash-261221",
		"minimax-m4":
		return []string{"text", "image", "video"}
	case "qwen3.8-omni-flash",
		"coze-2-2-turbo",
		"coze-2-2-turbo-261215",
		"wand-vega-vl-1.0-flash",
		"wand-vega-vl-1.0-pro",
		"gemini-3.1-pro",
		"gemini-3.8-flash":
		return []string{"text", "image", "audio", "video"}
	default:
		return nil
	}
}

func applyDeclaredModelContextWindow(entry *dto.OpenAIModels) {
	if entry == nil {
		return
	}
	window := declaredModelContextWindow(entry.Id)
	if window <= 0 {
		return
	}
	entry.ContextWindow = window
}

func applyDeclaredModelInputModalities(entry *dto.OpenAIModels) {
	if entry == nil || len(entry.InputModalities) > 0 {
		return
	}
	modalities := declaredModelInputModalities(entry.Id)
	if len(modalities) == 0 {
		return
	}
	entry.InputModalities = append([]string(nil), modalities...)
}

// declaredModelSupportsMediaReview explicitly excludes multimodal models that
// are usable for inline base64 assistant inspection but unsuitable for BeefTV's
// URL-staged standalone media_review pipeline (e.g. Volcengine Ark rejects
// https:// image/video URLs on kimi-k3.2-flash and lacks audio comprehension).
func declaredModelSupportsMediaReview(modelName string) *bool {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "kimi-k3.2-flash",
		"kimi-k3-2-flash-261221":
		disabled := false
		return &disabled
	default:
		return nil
	}
}

func applyDeclaredModelMediaReviewSupport(entry *dto.OpenAIModels) {
	if entry == nil || entry.SupportsMediaReview != nil {
		return
	}
	entry.SupportsMediaReview = declaredModelSupportsMediaReview(entry.Id)
}

var (
	fullReasoningEffortOptions = []dto.ReasoningEffortOption{
		{ID: "none", Value: "none", Label: "关闭", Default: false},
		{ID: "minimal", Value: "minimal", Label: "极简", Default: false},
		{ID: "low", Value: "low", Label: "轻量", Default: true},
		{ID: "medium", Value: "medium", Label: "标准", Default: false},
		{ID: "high", Value: "high", Label: "深度", Default: false},
	}
	alwaysOnReasoningEffortOptions = []dto.ReasoningEffortOption{
		{ID: "minimal", Value: "minimal", Label: "极简", Default: false},
		{ID: "low", Value: "low", Label: "轻量", Default: true},
		{ID: "medium", Value: "medium", Label: "标准", Default: false},
		{ID: "high", Value: "high", Label: "深度", Default: false},
	}
)

func declaredModelReasoningEfforts(modelName string) (string, []dto.ReasoningEffortOption) {
	switch strings.ToLower(strings.TrimSpace(modelName)) {
	case "deepseek-v4.1-flash",
		"deepseek-v4-pro",
		"qwen3.8-omni-flash",
		"coze-2-2-turbo",
		"coze-2-2-turbo-261215",
		"kimi-k3.2-flash",
		"kimi-k3-2-flash-261221":
		return "low", fullReasoningEffortOptions
	case "glm-5.3-flash":
		return "low", alwaysOnReasoningEffortOptions
	default:
		return "", nil
	}
}

func applyDeclaredModelReasoningEfforts(entry *dto.OpenAIModels) {
	if entry == nil || len(entry.ReasoningEfforts) > 0 {
		return
	}
	defaultEffort, efforts := declaredModelReasoningEfforts(entry.Id)
	if len(efforts) == 0 {
		return
	}
	entry.SupportsReasoningEffort = true
	if strings.TrimSpace(entry.ReasoningEffort) == "" {
		entry.ReasoningEffort = defaultEffort
	}
	entry.ReasoningEfforts = append([]dto.ReasoningEffortOption(nil), efforts...)
}

func toAnthropicModel(m dto.OpenAIModels) dto.AnthropicModel {
	out := dto.AnthropicModel{
		ID:          m.Id,
		CreatedAt:   time.Unix(int64(m.Created), 0).UTC().Format(time.RFC3339),
		DisplayName: m.Id,
		Type:        "model",
	}
	if m.ContextWindow > 0 {
		out.MaxInputTokens = m.ContextWindow
	}
	return out
}

func toGeminiModel(m dto.OpenAIModels) dto.GeminiModel {
	return dto.GeminiModel{
		Name:        m.Id,
		DisplayName: m.Id,
	}
}

func ChannelListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    openAIModels,
	})
}

// ChannelListPricing supports an explicit global inventory for the overseas
// editor while preserving the all-channel view for existing admin callers.
func ChannelListPricing(c *gin.Context) {
	pricing := model.GetPricing()
	if c.Query("group") == ratio_setting.GlobalUSDPricebookGroup {
		names, err := model.GetGroupEnabledModelsWithError(ratio_setting.GlobalUSDPricebookGroup)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		pricing = globalAdminPricingInventory(pricing, names)
	}
	c.JSON(http.StatusOK, gin.H{
		"success":                          true,
		"data":                             pricing,
		"official_model_prices":            model.FilterOfficialModelPricesByPricing(model.OfficialPricesForDisplay(), pricing),
		"official_usd_model_prices":        model.OfficialUSDPriceReferences(),
		"official_usd_reference_version":   "2026-09-05",
		"official_usd_reference_overrides": model.OfficialUSDReferenceOverrideNames(),
	})
}

// Include newly enabled, unpriced models so an administrator can price them.
// Membership comes only from the live ability rows, never historical prices.
func globalAdminPricingInventory(pricing []model.Pricing, names []string) []model.Pricing {
	byName := make(map[string]model.Pricing, len(pricing))
	for _, item := range pricing {
		byName[item.ModelName] = item
	}
	result := make([]model.Pricing, 0, len(names))
	for _, name := range names {
		item, ok := byName[name]
		if !ok {
			item = model.Pricing{ModelName: name}
			if _, usePrice := ratio_setting.GetModelPrice(name, false); usePrice {
				item.QuotaType = 1
			}
		}
		item.EnableGroup = []string{ratio_setting.GlobalUSDPricebookGroup}
		result = append(result, item)
	}
	return result
}

func DashboardListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    channelId2Models,
	})
}

func EnabledListModels(c *gin.Context) {
	c.JSON(200, gin.H{
		"success": true,
		"data":    model.GetEnabledModels(),
	})
}

func RetrieveModel(c *gin.Context, modelType int) {
	modelId := c.Param("model")
	if isRetiredCatalogModel(modelId) {
		c.JSON(http.StatusNotFound, gin.H{
			"error": types.OpenAIError{
				Message: fmt.Sprintf("The model '%s' does not exist", modelId),
				Type:    "invalid_request_error",
				Param:   "model",
				Code:    "model_not_found",
			},
		})
		return
	}
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketEnterprise {
		for _, aiModel := range enterpriseOpenAIModels(c) {
			if aiModel.Id != modelId {
				continue
			}
			switch modelType {
			case constant.ChannelTypeAnthropic, constant.ChannelTypeClaudeWeb:
				c.JSON(http.StatusOK, toAnthropicModel(aiModel))
			case constant.ChannelTypeGemini:
				c.JSON(http.StatusOK, toGeminiModel(aiModel))
			default:
				c.JSON(http.StatusOK, aiModel)
			}
			return
		}
		c.JSON(http.StatusNotFound, gin.H{
			"error": types.OpenAIError{
				Message: fmt.Sprintf("The model '%s' does not exist", modelId),
				Type:    "invalid_request_error",
				Param:   "model",
				Code:    "model_not_found",
			},
		})
		return
	}
	if aiModel, ok := openAIModelsMap[modelId]; ok {
		catalogGroup := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyTokenGroup))
		if catalogGroup == "" && c.GetInt("id") > 0 {
			catalogGroup, _ = model.GetUserGroup(c.GetInt("id"), false)
		}
		if service.IsExternalAPIKeyContext(c) {
			policyGroups := []string{catalogGroup}
			if catalogGroup == "auto" && c.GetInt("id") > 0 {
				userGroup, _ := model.GetUserGroup(c.GetInt("id"), false)
				policyGroups = service.GetUserAutoGroup(userGroup)
			}
			if operation_setting.IsExternalAPIDisabled() || service.ModelBlockedByExternalAPIPolicyForGroups(policyGroups, modelId) {
				c.JSON(http.StatusNotFound, gin.H{
					"error": types.OpenAIError{
						Message: fmt.Sprintf("The model '%s' does not exist", modelId),
						Type:    "invalid_request_error",
						Param:   "model",
						Code:    "model_not_found",
					},
				})
				return
			}
		}
		applyDeclaredModelContextWindow(&aiModel)
		applyDeclaredModelInputModalities(&aiModel)
		applyDeclaredModelMediaReviewSupport(&aiModel)
		applyDeclaredModelReasoningEfforts(&aiModel)
		if siteCtx := middleware.GetSiteContext(c); siteCtx.Market == service.SiteMarketGlobal {
			localizeOpenAIModelForGlobal(&aiModel, siteCtx.APIBase)
		}
		switch modelType {
		case constant.ChannelTypeAnthropic, constant.ChannelTypeClaudeWeb:
			c.JSON(200, toAnthropicModel(aiModel))
		case constant.ChannelTypeGemini:
			c.JSON(200, toGeminiModel(aiModel))
		default:
			c.JSON(200, aiModel)
		}
	} else {
		openAIError := types.OpenAIError{
			Message: fmt.Sprintf("The model '%s' does not exist", modelId),
			Type:    "invalid_request_error",
			Param:   "model",
			Code:    "model_not_found",
		}
		c.JSON(http.StatusNotFound, gin.H{
			"error": openAIError,
		})
	}
}

func enterpriseOpenAIModels(c *gin.Context) []dto.OpenAIModels {
	return getEnterpriseCatalogSnapshot(c).Models
}

// enterprisePublicOpenAIModels strips inline pricing and operator notes for the
// unauthenticated /v1/models fallback so anonymous probes never receive pricing.
func enterprisePublicOpenAIModels(c *gin.Context) []dto.OpenAIModels {
	src := enterpriseOpenAIModels(c)
	out := make([]dto.OpenAIModels, len(src))
	for i, item := range src {
		item.Pricing = nil
		out[i] = item
	}
	return out
}
