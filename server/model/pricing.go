package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

type Pricing struct {
	GroupImagePrices       map[string]*types.ImagePriceTable           `json:"group_image_prices,omitempty"`
	VideoSecondMultipliers map[string]float64                          `json:"video_second_multipliers,omitempty"`
	ModelName              string                                      `json:"model_name"`
	Description            string                                      `json:"description,omitempty"`
	Icon                   string                                      `json:"icon,omitempty"`
	Tags                   string                                      `json:"tags,omitempty"`
	VendorID               int                                         `json:"vendor_id,omitempty"`
	QuotaType              int                                         `json:"quota_type"`
	ModelRatio             float64                                     `json:"model_ratio"`
	ModelPrice             float64                                     `json:"model_price"`
	ImageCountPerRequest   uint                                        `json:"image_count_per_request,omitempty"`
	OwnerBy                string                                      `json:"owner_by"`
	CompletionRatio        float64                                     `json:"completion_ratio"`
	CacheRatio             *float64                                    `json:"cache_ratio,omitempty"`
	CreateCacheRatio       *float64                                    `json:"create_cache_ratio,omitempty"`
	ImageRatio             *float64                                    `json:"image_ratio,omitempty"`
	AudioRatio             *float64                                    `json:"audio_ratio,omitempty"`
	AudioCompletionRatio   *float64                                    `json:"audio_completion_ratio,omitempty"`
	EnableGroup            []string                                    `json:"enable_groups"`
	BeefTVEnableGroups     []string                                    `json:"-"`
	SupportedEndpointTypes []constant.EndpointType                     `json:"supported_endpoint_types"`
	PricingVersion         string                                      `json:"pricing_version,omitempty"`
	GroupVideoTokenPrices  map[string][]ratio_setting.VideoTokenRate   `json:"group_video_token_prices,omitempty"`
	VideoTokenPriceTiers   []ratio_setting.SeedancePriceTier           `json:"video_token_price_tiers,omitempty"`
	GroupVideoSecondPrices map[string]ratio_setting.TokenBoxVideoPrice `json:"group_video_second_prices,omitempty"`
	LongContextTier        *ratio_setting.LongContextPriceTier         `json:"long_context_tier,omitempty"`
}

type PricingVendor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

var (
	pricingMap           []Pricing
	vendorsList          []PricingVendor
	supportedEndpointMap map[string]common.EndpointInfo
	lastGetPricingTime   time.Time
	updatePricingLock    sync.Mutex

	// 缓存映射：模型名 -> 启用分组 / 计费类型
	modelEnableGroups     = make(map[string][]string)
	modelQuotaTypeMap     = make(map[string]int)
	modelEnableGroupsLock = sync.RWMutex{}
)

var (
	modelSupportEndpointTypes      = make(map[string][]constant.EndpointType)
	modelExplicitEndpointOverrides = make(map[string][]constant.EndpointType)
	modelSupportEndpointsLock      = sync.RWMutex{}
)

func GetPricing() []Pricing {
	if time.Since(lastGetPricingTime) > time.Minute*1 || len(pricingMap) == 0 {
		updatePricingLock.Lock()
		defer updatePricingLock.Unlock()
		// Double check after acquiring the lock
		if time.Since(lastGetPricingTime) > time.Minute*1 || len(pricingMap) == 0 {
			modelSupportEndpointsLock.Lock()
			defer modelSupportEndpointsLock.Unlock()
			updatePricing()
		}
	}
	return pricingMap
}

// GetVendors 返回当前定价接口使用到的供应商信息
func GetVendors() []PricingVendor {
	if time.Since(lastGetPricingTime) > time.Minute*1 || len(pricingMap) == 0 {
		// 保证先刷新一次
		GetPricing()
	}
	return vendorsList
}

func GetModelSupportEndpointTypes(model string) []constant.EndpointType {
	if model == "" {
		return make([]constant.EndpointType, 0)
	}
	modelSupportEndpointsLock.RLock()
	defer modelSupportEndpointsLock.RUnlock()
	if endpoints, ok := modelSupportEndpointTypes[model]; ok {
		return endpoints
	}
	return make([]constant.EndpointType, 0)
}

// GetModelExplicitEndpointTypes returns admin-configured models.endpoints overrides
// from the in-memory pricing cache without hitting the database on the hot path.
func GetModelExplicitEndpointTypes(modelName string) ([]constant.EndpointType, bool) {
	if modelName == "" {
		return nil, false
	}
	modelSupportEndpointsLock.RLock()
	defer modelSupportEndpointsLock.RUnlock()
	if endpoints, ok := modelExplicitEndpointOverrides[modelName]; ok && len(endpoints) > 0 {
		return slices.Clone(endpoints), true
	}
	return nil, false
}

func updatePricing() {
	//modelRatios := common.GetModelRatios()
	enableAbilities, err := GetAllEnableAbilityWithChannels()
	if err != nil {
		common.SysLog(fmt.Sprintf("GetAllEnableAbilityWithChannels error: %v", err))
		return
	}
	// 预加载模型元数据与供应商一次，避免循环查询
	var allMeta []Model
	_ = DB.Find(&allMeta).Error
	metaMap := make(map[string]*Model)
	prefixList := make([]*Model, 0)
	suffixList := make([]*Model, 0)
	containsList := make([]*Model, 0)
	for i := range allMeta {
		m := &allMeta[i]
		if m.NameRule == NameRuleExact {
			metaMap[m.ModelName] = m
		} else {
			switch m.NameRule {
			case NameRulePrefix:
				prefixList = append(prefixList, m)
			case NameRuleSuffix:
				suffixList = append(suffixList, m)
			case NameRuleContains:
				containsList = append(containsList, m)
			}
		}
	}

	// 将非精确规则模型匹配到 metaMap
	for _, m := range prefixList {
		for _, pricingModel := range enableAbilities {
			if strings.HasPrefix(pricingModel.Model, m.ModelName) {
				if _, exists := metaMap[pricingModel.Model]; !exists {
					metaMap[pricingModel.Model] = m
				}
			}
		}
	}
	for _, m := range suffixList {
		for _, pricingModel := range enableAbilities {
			if strings.HasSuffix(pricingModel.Model, m.ModelName) {
				if _, exists := metaMap[pricingModel.Model]; !exists {
					metaMap[pricingModel.Model] = m
				}
			}
		}
	}
	for _, m := range containsList {
		for _, pricingModel := range enableAbilities {
			if strings.Contains(pricingModel.Model, m.ModelName) {
				if _, exists := metaMap[pricingModel.Model]; !exists {
					metaMap[pricingModel.Model] = m
				}
			}
		}
	}

	// 预加载供应商
	var vendors []Vendor
	_ = DB.Find(&vendors).Error
	vendorMap := make(map[int]*Vendor)
	for i := range vendors {
		vendorMap[vendors[i].Id] = &vendors[i]
	}

	// 初始化默认供应商映射
	initDefaultVendorMapping(metaMap, vendorMap, enableAbilities)

	// 构建对前端友好的供应商列表
	vendorsList = make([]PricingVendor, 0, len(vendorMap))
	for _, v := range vendorMap {
		vendorsList = append(vendorsList, PricingVendor{
			ID:          v.Id,
			Name:        v.Name,
			Description: v.Description,
			Icon:        v.Icon,
		})
	}

	modelGroupsMap := make(map[string]*types.Set[string])
	modelBeefTVGroupsMap := make(map[string]*types.Set[string])

	dedicatedBeefTV := common.IsDedicatedBeefTVServer()
	var optInSettings map[int]string
	if !dedicatedBeefTV {
		optInChannelSet := make(map[int]struct{})
		for _, ability := range enableAbilities {
			if ability.ChannelType == constant.ChannelTypeOpenAI || ability.ChannelType == constant.ChannelTypeAli {
				optInChannelSet[ability.ChannelId] = struct{}{}
			}
		}
		optInChannelIDs := make([]int, 0, len(optInChannelSet))
		for id := range optInChannelSet {
			optInChannelIDs = append(optInChannelIDs, id)
		}
		var settingsErr error
		optInSettings, settingsErr = GetCatalogOptInChannelSettings(optInChannelIDs)
		if settingsErr != nil {
			common.SysLog(fmt.Sprintf("GetCatalogOptInChannelSettings error: %v", settingsErr))
		}
	}

	for _, ability := range enableAbilities {
		groups, ok := modelGroupsMap[ability.Model]
		if !ok {
			groups = types.NewSet[string]()
			modelGroupsMap[ability.Model] = groups
		}
		groups.Add(ability.Group)
		if dedicatedBeefTV || IsBeefTVCatalogChannelWithSetting(ability.ChannelType, ability.ChannelBaseURL, optInSettings[ability.ChannelId]) {
			beeftvGroups, ok := modelBeefTVGroupsMap[ability.Model]
			if !ok {
				beeftvGroups = types.NewSet[string]()
				modelBeefTVGroupsMap[ability.Model] = beeftvGroups
			}
			beeftvGroups.Add(ability.Group)
		}
	}

	//这里使用切片而不是Set，因为一个模型可能支持多个端点类型，并且第一个端点是优先使用端点
	modelSupportEndpointsStr := make(map[string][]string)

	// 先根据已有能力填充原生端点
	for _, ability := range enableAbilities {
		endpoints := modelSupportEndpointsStr[ability.Model]
		channelTypes := common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
		for _, channelType := range channelTypes {
			if !common.StringsContains(endpoints, string(channelType)) {
				endpoints = append(endpoints, string(channelType))
			}
		}
		modelSupportEndpointsStr[ability.Model] = endpoints
	}

	// 再补充模型自定义端点：若配置有效则替换默认端点，不做合并
	explicitEndpointOverrides := make(map[string][]constant.EndpointType)
	for modelName, meta := range metaMap {
		if meta.Status != 1 || strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]interface{}
		if err := json.Unmarshal([]byte(meta.Endpoints), &raw); err == nil {
			endpoints := make([]string, 0, len(raw))
			for k, v := range raw {
				switch v.(type) {
				case string, map[string]interface{}:
					if !common.StringsContains(endpoints, k) {
						endpoints = append(endpoints, k)
					}
				}
			}
			if len(endpoints) > 0 {
				sort.Strings(endpoints)
				modelSupportEndpointsStr[modelName] = endpoints
				typed := make([]constant.EndpointType, 0, len(endpoints))
				for _, ep := range endpoints {
					typed = append(typed, constant.EndpointType(ep))
				}
				explicitEndpointOverrides[modelName] = typed
			}
		}
	}

	modelSupportEndpointTypes = make(map[string][]constant.EndpointType)
	for model, endpoints := range modelSupportEndpointsStr {
		supportedEndpoints := make([]constant.EndpointType, 0)
		for _, endpointStr := range endpoints {
			endpointType := constant.EndpointType(endpointStr)
			supportedEndpoints = append(supportedEndpoints, endpointType)
		}
		modelSupportEndpointTypes[model] = supportedEndpoints
	}
	modelExplicitEndpointOverrides = explicitEndpointOverrides

	// 构建全局 supportedEndpointMap（默认 + 自定义覆盖）
	supportedEndpointMap = make(map[string]common.EndpointInfo)
	// 1. 默认端点
	for _, endpoints := range modelSupportEndpointTypes {
		for _, et := range endpoints {
			if info, ok := common.GetDefaultEndpointInfo(et); ok {
				if _, exists := supportedEndpointMap[string(et)]; !exists {
					supportedEndpointMap[string(et)] = info
				}
			}
		}
	}
	// 2. 自定义端点（models 表）覆盖默认
	for _, meta := range metaMap {
		if strings.TrimSpace(meta.Endpoints) == "" {
			continue
		}
		var raw map[string]interface{}
		if err := json.Unmarshal([]byte(meta.Endpoints), &raw); err == nil {
			for k, v := range raw {
				switch val := v.(type) {
				case string:
					supportedEndpointMap[k] = common.EndpointInfo{Path: val, Method: "POST"}
				case map[string]interface{}:
					ep := common.EndpointInfo{Method: "POST"}
					if p, ok := val["path"].(string); ok {
						ep.Path = p
					}
					if m, ok := val["method"].(string); ok {
						ep.Method = strings.ToUpper(m)
					}
					supportedEndpointMap[k] = ep
				default:
					// ignore unsupported types
				}
			}
		}
	}

	pricingMap = make([]Pricing, 0)
	for model, groups := range modelGroupsMap {
		pricing := Pricing{
			ModelName:              model,
			EnableGroup:            groups.Items(),
			SupportedEndpointTypes: modelSupportEndpointTypes[model],
		}
		if beeftvGroups, ok := modelBeefTVGroupsMap[model]; ok {
			pricing.BeefTVEnableGroups = beeftvGroups.Items()
		}

		// 补充模型元数据（描述、标签、供应商、状态）
		if meta, ok := metaMap[model]; ok {
			// 若模型被禁用(status!=1)，则直接跳过，不返回给前端
			if meta.Status != 1 {
				continue
			}
			pricing.Description = meta.Description
			pricing.Icon = meta.Icon
			pricing.Tags = meta.Tags
			pricing.VendorID = meta.VendorID
		}
		modelPrice, findPrice := ratio_setting.GetModelPrice(model, false)
		if ratio_setting.IsAliOmniVideoModel(model) {
			shape, _ := ratio_setting.ResolveVideoUSDShape(model)
			pricing.VideoSecondMultipliers = shape.ResolutionMultipliers
		}
		for _, group := range pricing.EnableGroup {
			book := ratio_setting.PricebookIDForGroup(group)
			if table := ratio_setting.ImagePrices(model, book); table != nil {
				if book == "" {
					ratio := ratio_setting.GetGroupRatio(group)
					for _, sizes := range table.Output {
						for size, amount := range sizes {
							sizes[size] = amount * ratio
						}
					}
					if table.Reference != nil {
						amount := *table.Reference * ratio
						table.Reference = &amount
					}
				}
				if pricing.GroupImagePrices == nil {
					pricing.GroupImagePrices = map[string]*types.ImagePriceTable{}
				}
				pricing.GroupImagePrices[group] = table
			}
			if rates := ratio_setting.ConfiguredVideoTokenPrices(model, group); len(rates) > 0 {
				if pricing.GroupVideoTokenPrices == nil {
					pricing.GroupVideoTokenPrices = map[string][]ratio_setting.VideoTokenRate{}
				}
				pricing.GroupVideoTokenPrices[group] = rates
			}
			if price, ok := ratio_setting.ResolveTokenBoxVideoPrice(model, group); ok {
				if pricing.GroupVideoSecondPrices == nil {
					pricing.GroupVideoSecondPrices = map[string]ratio_setting.TokenBoxVideoPrice{}
				}
				pricing.GroupVideoSecondPrices[group] = price
			}
		}
		if findPrice {
			pricing.ModelPrice = modelPrice
			pricing.QuotaType = 1
		} else {
			modelRatio, _, _ := ratio_setting.GetModelRatio(model)
			pricing.ModelRatio = modelRatio
			pricing.VideoTokenPriceTiers = ratio_setting.SeedancePriceTiersForDisplay(model)
			pricing.CompletionRatio = ratio_setting.GetCompletionRatio(model)
			pricing.QuotaType = 0
			if tier, ok := ratio_setting.ResolveLongContextPriceTier(model); ok {
				pricing.LongContextTier = &tier
			}
		}
		if cacheRatio, ok := ratio_setting.GetCacheRatio(model); ok {
			pricing.CacheRatio = &cacheRatio
		}
		if createCacheRatio, ok := ratio_setting.GetCreateCacheRatio(model); ok {
			pricing.CreateCacheRatio = &createCacheRatio
		}
		if imageRatio, ok := ratio_setting.GetImageRatio(model); ok {
			pricing.ImageRatio = &imageRatio
		}
		if ratio_setting.ContainsAudioRatio(model) {
			audioRatio := ratio_setting.GetAudioRatio(model)
			pricing.AudioRatio = &audioRatio
		}
		if ratio_setting.ContainsAudioCompletionRatio(model) {
			audioCompletionRatio := ratio_setting.GetAudioCompletionRatio(model)
			pricing.AudioCompletionRatio = &audioCompletionRatio
		}
		pricingMap = append(pricingMap, pricing)
	}

	// 防止大更新后数据不通用
	if len(pricingMap) > 0 {
		pricingMap[0].PricingVersion = "5a90f2b86c08bd983a9a2e6d66c255f4eaef9c4bc934386d2b6ae84ef0ff1f1f"
	}

	// 刷新缓存映射，供高并发快速查询
	modelEnableGroupsLock.Lock()
	modelEnableGroups = make(map[string][]string)
	modelQuotaTypeMap = make(map[string]int)
	for _, p := range pricingMap {
		modelEnableGroups[p.ModelName] = p.EnableGroup
		modelQuotaTypeMap[p.ModelName] = p.QuotaType
	}
	modelEnableGroupsLock.Unlock()

	lastGetPricingTime = time.Now()
}

// GetSupportedEndpointMap 返回全局端点到路径的映射
func GetSupportedEndpointMap() map[string]common.EndpointInfo {
	return supportedEndpointMap
}
