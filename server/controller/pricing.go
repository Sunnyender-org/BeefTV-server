package controller

import (
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const PricingAPIVersion = "a42d372ccf0b5dd13ecf71203521f9d2"

type GlobalUSDPublicPriceRow struct {
	ImagePriceTable        *types.ImagePriceTable `json:"image_price_table,omitempty"`
	PricingNote            string                 `json:"pricing_note,omitempty"`
	ModelName              string                 `json:"model_name"`
	CacheReadUSD           *float64               `json:"cache_read_usd,omitempty"`
	CacheWriteUSD          *float64               `json:"cache_write_usd,omitempty"`
	OfficialPriceRatios    map[string]float64     `json:"official_price_ratios,omitempty"`
	OfficialComparisonNote string                 `json:"official_comparison_note,omitempty"`
	OfficialSource         string                 `json:"official_source,omitempty"`
	InputUSD               float64                `json:"input_usd,omitempty"`
	OutputUSD              float64                `json:"output_usd,omitempty"`
	PerRequestUSD          float64                `json:"per_request_usd,omitempty"`
	// Video models charge PerRequestUSD per billable 480p second; the table
	// below is what a customer actually pays at each resolution.
	PerSecondUSD           map[string]float64         `json:"per_second_usd,omitempty"`
	VideoInputPerSecondUSD map[string]float64         `json:"video_input_per_second_usd,omitempty"`
	HDRPerSecondUSD        map[string]float64         `json:"hdr_per_second_usd,omitempty"`
	VideoPricingMode       string                     `json:"video_pricing_mode,omitempty"`
	MinReferenceSeconds    int                        `json:"min_reference_seconds,omitempty"`
	VideoTokenRates        []GlobalUSDVideoTokenRate  `json:"video_token_rates,omitempty"`
	RenderUSDPerMin        *float64                   `json:"render_usd_per_min,omitempty"`
	CreditPriceUSD         *float64                   `json:"credit_price_usd,omitempty"`
	ReferenceImageUSD      *float64                   `json:"reference_image_usd,omitempty"`
	// Unit names what one PerRequestUSD buys: "image", "second" (480p video),
	// "minute", "credit", "token", or "request" when fixed-price.
	Unit string `json:"unit,omitempty"`
	Mode string `json:"mode"`
}

type GlobalUSDVideoTokenRate struct {
	Resolution string  `json:"resolution"`
	OutputUSD  float64 `json:"output_usd"`
	InputUSD   float64 `json:"input_usd"`
}

const (
	publicPriceUnitImage   = "image"
	publicPriceUnitSecond  = "second"
	publicPriceUnitRequest = "request"
)

type GlobalUSDPublicPricebook struct {
	ID      string                    `json:"pricebook_id"`
	Version string                    `json:"pricing_version"`
	Rows    []GlobalUSDPublicPriceRow `json:"models"`
}

func BuildGlobalUSDPublicPricebook() GlobalUSDPublicPricebook {
	available := make(map[string]struct{})
	for _, item := range globalUSDPricebookPricing(model.GetPricing()) {
		available[item.ModelName] = struct{}{}
	}
	rows := make([]GlobalUSDPublicPriceRow, 0, len(available))
	for modelName := range available {
		price, _ := ratio_setting.GetGlobalUSDModelPrice(modelName)
		rows = append(rows, buildGlobalUSDPublicPriceRow(modelName, price))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ModelName < rows[j].ModelName })
	return GlobalUSDPublicPricebook{
		ID:      ratio_setting.GlobalUSDPricebookID,
		Version: ratio_setting.GlobalUSDPricebookVersion(),
		Rows:    rows,
	}
}

func buildGlobalUSDPublicPriceRow(name string, price ratio_setting.GlobalUSDModelPrice) GlobalUSDPublicPriceRow {
	row := GlobalUSDPublicPriceRow{ModelName: name, Mode: price.Mode, InputUSD: price.InputUSD, OutputUSD: price.OutputUSD, PerRequestUSD: price.PerRequestUSD, CacheReadUSD: price.CacheReadUSD, CacheWriteUSD: price.CacheWriteUSD, RenderUSDPerMin: price.RenderUSDPerMin}
	if price.Mode == ratio_setting.GlobalUSDPriceModeVideo && price.VideoPricing != nil {
		row.VideoPricingMode = price.VideoPricing.Mode
		row.MinReferenceSeconds = price.VideoPricing.MinReferenceSeconds
		if price.VideoPricing.ReferenceImage > 0 {
			refImg := price.VideoPricing.ReferenceImage
			row.ReferenceImageUSD = &refImg
		}
		switch price.VideoPricing.Mode {
		case "tokens":
			row.Unit = "token"
			rates := make([]GlobalUSDVideoTokenRate, 0, len(price.VideoPricing.Rates))
			for res, r := range price.VideoPricing.Rates {
				rates = append(rates, GlobalUSDVideoTokenRate{
					Resolution: res,
					OutputUSD:  r.Output,
					InputUSD:   r.Input,
				})
			}
			sort.Slice(rates, func(i, j int) bool { return rates[i].Resolution < rates[j].Resolution })
			row.VideoTokenRates = rates
		default:
			row.Unit = publicPriceUnitSecond
			row.PerSecondUSD = make(map[string]float64, len(price.VideoPricing.Rates))
			hasVideoInput := false
			hasHDR := false
			for res, r := range price.VideoPricing.Rates {
				row.PerSecondUSD[res] = r.Output
				if r.Input > 0 {
					hasVideoInput = true
				}
				if r.HDR > 0 {
					hasHDR = true
				}
			}
			if hasVideoInput {
				row.VideoInputPerSecondUSD = make(map[string]float64, len(price.VideoPricing.Rates))
				for res, r := range price.VideoPricing.Rates {
					row.VideoInputPerSecondUSD[res] = r.Input
				}
			}
			if hasHDR {
				row.HDRPerSecondUSD = make(map[string]float64, len(price.VideoPricing.Rates))
				for res, r := range price.VideoPricing.Rates {
					if r.HDR > 0 {
						row.HDRPerSecondUSD[res] = r.HDR
					}
				}
			}
			for _, preferred := range []string{"480p", "720p", "1080p", "2k", "4k"} {
				if v, ok := row.PerSecondUSD[preferred]; ok && v > 0 {
					row.PerRequestUSD = v
					break
				}
			}
			if row.PerRequestUSD == 0 && len(row.PerSecondUSD) > 0 {
				for _, v := range row.PerSecondUSD {
					if v > 0 {
						row.PerRequestUSD = v
						break
					}
				}
			}
		}
		return row
	}
	if table := ratio_setting.ImagePrices(name, ratio_setting.GlobalUSDPricebookID); table != nil {
		row.ImagePriceTable = table
		quality := table.DefaultQuality
		if quality == "auto" {
			quality = table.AutoQuality
		}
		if amount, ok := table.Output[quality][table.DefaultSize]; ok {
			row.PerRequestUSD = amount
		}
		row.PricingNote = "Default: " + table.DefaultQuality + " / " + table.DefaultSize + ". Reference inputs are charged separately."
	}
	reference, hasReference := model.OfficialUSDPriceReferences()[name]
	if price.Mode == ratio_setting.GlobalUSDPriceModeRequest {
		row.Unit = publicPriceUnitRequest
		if ratio_setting.IsAliOmniVideoModel(name) {
			row.Unit = publicPriceUnitSecond
			inputRatio := ratio_setting.AliOmniInputVideoRatio(name)
			if inputRatio > 0 && math.Abs(inputRatio-1.0) > 1e-9 {
				row.VideoPricingMode = "seconds"
			} else {
				row.VideoPricingMode = "combined_seconds"
			}
			if shape, ok := ratio_setting.ResolveVideoUSDShape(name); ok && price.PerRequestUSD > 0 && len(shape.ResolutionMultipliers) > 0 {
				row.PerSecondUSD = make(map[string]float64, len(shape.ResolutionMultipliers))
				if shape.InputVideoSecondRatio > 0 && math.Abs(shape.InputVideoSecondRatio-1.0) > 1e-9 {
					row.VideoInputPerSecondUSD = make(map[string]float64, len(shape.ResolutionMultipliers))
				}
				for res, mul := range shape.ResolutionMultipliers {
					outUSD := price.PerRequestUSD * mul
					row.PerSecondUSD[res] = outUSD
					if row.VideoInputPerSecondUSD != nil {
						row.VideoInputPerSecondUSD[res] = outUSD * shape.InputVideoSecondRatio
					}
				}
				if len(shape.HDRMultipliers) > 0 {
					row.HDRPerSecondUSD = make(map[string]float64, len(shape.HDRMultipliers))
					for res, mul := range shape.HDRMultipliers {
						if mul > 0 {
							row.HDRPerSecondUSD[res] = price.PerRequestUSD * mul
						}
					}
				}
			}
			switch name {
			case ratio_setting.Wan3VideoPrimeModel:
				row.PricingNote = "Billed on generated and reference video seconds; degraded tasks bill at standard wan3.0-video rates."
			case ratio_setting.HappyWanVideoPrimeModel:
				row.PricingNote = "Billed on generated video seconds plus reference video seconds at 60% of the SDR output rate; 4K HDR adds an output-only HDR surcharge."
			default:
				row.PricingNote = "Billed on generated and reference video seconds."
			}
		} else if _, isHy3D := ratio_setting.Hy3DForModel(name); isHy3D {
			row.Unit = "credit"
			v := row.PerRequestUSD
			row.CreditPriceUSD = &v
		} else if _, isSeed3D := ratio_setting.ArkSeed3DForModel(name); isSeed3D {
			row.Unit = "million_tokens"
		} else if _, isSeedAudio := ratio_setting.SeedAudioForModel(name); isSeedAudio {
			row.Unit = "minute"
		} else if _, isMPSUpscale := ratio_setting.MPSUpscaleForModel(name); isMPSUpscale || ratio_setting.IsMPSSubtitleEraseModel(name) {
			row.Unit = "minute"
		} else if _, isDepth := ratio_setting.VideoDepthForModel(name); isDepth {
			row.Unit = publicPriceUnitSecond
		} else if hasReference && reference.Unit == model.OfficialPriceUnitSecond {
			row.Unit = publicPriceUnitSecond
		} else if (hasReference && reference.Unit == model.OfficialPriceUnitImage) || looksLikeImageModel(name) {
			row.Unit = publicPriceUnitImage
		}
		if name == constant.MidjourneyV82Model {
			if row.ImagePriceTable != nil && row.ImagePriceTable.Output["standard"]["2K"] > 0 {
				row.PricingNote = "Each request generates and bills four images (1K standard or 2K --hd). Reference image is free."
			} else if row.ImagePriceTable != nil {
				row.PricingNote = "Each request generates and bills four images (1K standard). Reference image is free."
			} else {
				row.PricingNote = "Each request generates and bills four images."
			}
		}
		if hasReference && reference.PerRequest != nil && *reference.PerRequest > 0 && row.PerRequestUSD > 0 {
			row.OfficialSource = reference.Source
			label := "Per image"
			if row.Unit == publicPriceUnitSecond {
				label = "Per second"
			}
			row.OfficialPriceRatios = map[string]float64{label: row.PerRequestUSD / *reference.PerRequest}
		}
		return row
	}
	if price.Mode == "token" && ratio_setting.IsAudioTokenModel(name) {
		row.Unit = "audio_tokens"
	}
	if !hasReference || price.Mode != "token" {
		return row
	}
	row.OfficialSource = reference.Source
	row.OfficialPriceRatios = make(map[string]float64)
	for label, pair := range map[string][2]*float64{
		"Input": {&price.InputUSD, &reference.Input}, "Output": {&price.OutputUSD, &reference.Output},
		"Cache read": {price.CacheReadUSD, reference.CacheRead}, "Cache write": {price.CacheWriteUSD, reference.CacheWrite},
	} {
		if pair[0] == nil || pair[1] == nil {
			row.OfficialComparisonNote = "Some cache prices are unavailable"
			continue
		}
		if *pair[1] > 0 {
			row.OfficialPriceRatios[label] = *pair[0] / *pair[1]
		} else if *pair[0] > 0 {
			row.OfficialComparisonNote = "Includes a charge without an equivalent official token price"
		}
	}
	return row
}

// looksLikeImageModel covers fixed-price image generators that have no
// official reference yet, so the public page can still label them per image.
func looksLikeImageModel(name string) bool {
	lower := strings.ToLower(name)
	for _, marker := range []string{"image", "banana", "dall-e", "imagen", "flux", "seedream", "midjourney"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func globalUSDPricebookPricing(pricing []model.Pricing) []model.Pricing {
	result := make([]model.Pricing, 0, len(pricing))
	version := ratio_setting.GlobalUSDPricebookVersion()
	dedicated := common.IsDedicatedBeefTVServer()
	for _, item := range pricing {
		allowed := common.StringsContains(item.EnableGroup, ratio_setting.GlobalUSDPricebookGroup) ||
			common.StringsContains(item.EnableGroup, "all") ||
			(dedicated && common.StringsContains(item.EnableGroup, ratio_setting.EnterpriseBillingGroup))
		if !allowed {
			continue
		}
		price, ok := ratio_setting.GetGlobalUSDModelPrice(item.ModelName)
		if !ok {
			continue
		}
		resolved, _ := ratio_setting.ResolveGlobalUSDModelPrice(item.ModelName)
		item.EnableGroup = []string{ratio_setting.GlobalUSDPricebookGroup}
		item.GroupImagePrices = nil
		item.GroupVideoTokenPrices = nil
		item.Description = localizeModelDescriptionForGlobal(item.Description)
		if table := ratio_setting.ImagePrices(item.ModelName, ratio_setting.GlobalUSDPricebookID); table != nil {
			item.GroupImagePrices = map[string]*types.ImagePriceTable{ratio_setting.GlobalUSDPricebookGroup: table}
		}
		item.PricingVersion = version
		item.ModelPrice = resolved.ModelPrice
		item.ModelRatio = resolved.ModelRatio
		item.CompletionRatio = resolved.CompletionRatio
		item.CacheRatio = nil
		item.CreateCacheRatio = nil
		item.ImageRatio = nil
		item.AudioRatio = nil
		item.AudioCompletionRatio = nil
		if price.Mode == ratio_setting.GlobalUSDPriceModeVideo {
			if price.VideoPricing != nil && price.VideoPricing.Mode == "tokens" {
				item.QuotaType = 0
				item.ModelPrice = 0
			} else {
				item.QuotaType = 1
				item.ModelPrice = buildGlobalUSDPublicPriceRow(item.ModelName, price).PerRequestUSD
			}
			item.LongContextTier = nil
		} else if price.Mode == ratio_setting.GlobalUSDPriceModeRequest {
			item.QuotaType = 1
			item.LongContextTier = nil
		} else {
			item.QuotaType = 0
			if price.CacheReadUSD != nil {
				value := resolved.CacheRatio
				item.CacheRatio = &value
			}
			if price.CacheWriteUSD != nil {
				value := resolved.CacheCreationRatio
				item.CreateCacheRatio = &value
			}
			if price.ImageInputUSD != nil {
				value := resolved.ImageRatio
				item.ImageRatio = &value
			}
			if price.AudioInputUSD != nil {
				value := resolved.AudioRatio
				item.AudioRatio = &value
			}
			if price.AudioOutputUSD != nil && resolved.AudioCompletionRatio > 0 {
				value := resolved.AudioCompletionRatio
				item.AudioCompletionRatio = &value
			}
		}
		result = append(result, item)
	}
	return result
}

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		if count := dto.DefaultImageCount(item.ModelName); count > 1 {
			item.ImageCountPerRequest = count
		}
		if common.StringsContains(item.EnableGroup, "all") {
			item.EnableGroup = []string{"all"}
			filtered = append(filtered, item)
			continue
		}
		visibleGroups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok {
				visibleGroups = append(visibleGroups, group)
			}
		}
		if len(visibleGroups) == 0 {
			continue
		}
		item.EnableGroup = visibleGroups
		filtered = append(filtered, item)
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	pricing := model.GetPricing()
	userId, exists := c.Get("id")
	usableGroup := map[string]string{}
	groupRatio := map[string]float64{}
	for s, f := range ratio_setting.GetGroupRatioCopy() {
		groupRatio[s] = f
	}
	var group string
	if exists {
		user, err := model.GetUserCache(userId.(int))
		if err == nil {
			group = user.Group
			for g := range groupRatio {
				ratio, ok := ratio_setting.GetGroupGroupRatio(group, g)
				if ok {
					groupRatio[g] = ratio
				}
			}
		}
	}
	isGlobalPricebook := group == ratio_setting.GlobalUSDPricebookGroup
	if !exists && service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketGlobal {
		isGlobalPricebook = true
		group = ratio_setting.GlobalUSDPricebookGroup
	}
	if isGlobalPricebook {
		pricing = globalUSDPricebookPricing(pricing)
		groupRatio = map[string]float64{ratio_setting.GlobalUSDPricebookGroup: 1}
	}

	usableGroup = service.GetUserUsableGroups(group)
	if isGlobalPricebook {
		groupLabel := "BeefAPI"
		if service.IsDedicatedBeefTVServer() || service.ResolveSiteContext(c.Request.Host).Brand == "beeftv" {
			groupLabel = "BeefTV"
		}
		usableGroup = map[string]string{ratio_setting.GlobalUSDPricebookGroup: groupLabel}
	}
	pricing = filterPricingByUsableGroups(pricing, usableGroup)
	// check groupRatio contains usableGroup
	for group := range ratio_setting.GetGroupRatioCopy() {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
		}
	}

	vendors := model.GetVendors()
	autoGroups := service.GetUserAutoGroup(group)
	videoPriceLadders := any(ratio_setting.GetVideoPriceLadderCopy())
	if isGlobalPricebook {
		vendors = localizeVendorsForGlobal(vendors)
		autoGroups = []string{ratio_setting.GlobalUSDPricebookGroup}
		videoPriceLadders = map[string]any{}
	}

	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            vendors,
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        autoGroups,
		"official_model_prices": model.FilterOfficialModelPricesByPricing(
			model.OfficialPricesForDisplay(),
			pricing,
		),
		"video_price_ladders": videoPriceLadders,
		"pricing_version": func() string {
			if isGlobalPricebook {
				return ratio_setting.GlobalUSDPricebookVersion()
			}
			return PricingAPIVersion + ":" + ratio_setting.VideoPriceLadderVersion()
		}(),
		"pricebook_id": func() string {
			if isGlobalPricebook {
				return ratio_setting.GlobalUSDPricebookID
			}
			return ""
		}(),
	})
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		c.JSON(200, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "重置模型倍率成功",
	})
}
