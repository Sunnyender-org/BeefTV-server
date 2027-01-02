package controller

import (
	"crypto/sha256"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	taskhiggsfield "github.com/QuantumNous/new-api/relay/channel/task/higgsfield"
	taskklingv4 "github.com/QuantumNous/new-api/relay/channel/task/klingv4"
	tasksandai "github.com/QuantumNous/new-api/relay/channel/task/sandai"
	"github.com/QuantumNous/new-api/relay/channel/task/tokenhub"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func projectHy3DModelCapabilities(entry *dto.OpenAIModels) bool {
	return projectHy3DModelCapabilitiesForGroup(entry, ratio_setting.EnterpriseBillingGroup)
}

func projectHy3DModelCapabilitiesForGroup(entry *dto.OpenAIModels, group string) bool {
	if seed3dSpec, ok := ratio_setting.ArkSeed3DForModel(entry.Id); ok {
		isGlobal := group == ratio_setting.GlobalUSDPricebookGroup
		currency := "CNY"
		mode := "token_cny"
		pricePerK := seed3dSpec.PricePerKCNY
		if isGlobal {
			priceUSD, priced := ratio_setting.ArkSeed3DTokenPricePerKForMarket(seed3dSpec.ID, model.WalletMarketGlobal)
			if !priced {
				return false
			}
			currency = "USD"
			mode = "token_usd"
			pricePerK = priceUSD
		}
		entry.DisplayName = seed3dSpec.Label
		vp := map[string]any{
			"currency": currency,
			"mode":     mode,
		}
		capMap := map[string]any{
			"endpoint":           "/v1/3d/tasks",
			"operations":         []string{"image_to_3d", "multi_view_to_3d"},
			"formats":            seed3dSpec.FileFormats,
			"generateTypes":      []string{"Normal", "Geometry"},
			"geometryQualities":  seed3dSpec.GeometryQualities,
			"defaultGeometry":    "low",
			"enablePbr":          map[string]any{"supported": true, "default": true},
			"textureResolutions": seed3dSpec.TextureResolutions,
			"texRes":             seed3dSpec.TextureResolutions,
			"multiViewImages":    map[string]any{"supported": true, "maxViews": seed3dSpec.MaxImages, "viewTypes": []string{"front", "back", "left", "right", "top", "bottom"}},
		}
		if isGlobal {
			vp["token_price_per_k_usd"] = pricePerK
			vp["token_price_per_m_usd"] = math.Round(pricePerK*1000*10000) / 10000
			capMap["tokenPricePerKUsd"] = pricePerK
		} else {
			vp["token_price_per_k_cny"] = pricePerK
			vp["token_price_per_m_cny"] = seed3dSpec.PricePerMCNY
			capMap["tokenPricePerKCny"] = pricePerK
		}
		entry.VideoPricing = vp
		setVideoModelCapabilities(entry, capMap)
		return true
	}
	hy3dSpec, ok := ratio_setting.Hy3DForModel(entry.Id)
	if !ok {
		return false
	}
	isGlobal := group == ratio_setting.GlobalUSDPricebookGroup
	currency := "CNY"
	mode := "credit_cny"
	creditPrice := ratio_setting.Hy3DCreditPriceCNY
	reserve := hy3dSpec.ReserveCNY
	if isGlobal {
		priceUSD, priced := ratio_setting.Hy3DCreditPriceForMarket(hy3dSpec.ID, model.WalletMarketGlobal)
		if !priced {
			return false
		}
		currency = "USD"
		mode = "credit_usd"
		creditPrice = priceUSD
		reserve = math.Round(float64(hy3dSpec.MaxCredits)*priceUSD*10000) / 10000
	}
	entry.DisplayName = hy3dSpec.Label
	vp := map[string]any{
		"currency":    currency,
		"mode":        mode,
		"min_credits": hy3dSpec.MinCredits,
		"max_credits": hy3dSpec.MaxCredits,
	}
	capMap := map[string]any{
		"endpoint":        "/v1/3d/tasks",
		"operations":      []string{"text_to_3d", "image_to_3d", "multi_view_to_3d"},
		"formats":         []string{"glb", "obj", "fbx", "stl", "usdz", "preview"},
		"generateTypes":   []string{"Normal", "Geometry"},
		"enablePbr":       map[string]any{"supported": true, "default": false},
		"texRes":          []string{"2k", "4k", "8k"},
		"faceCount":       map[string]any{"min": 1000, "max": 2000000},
		"faceStrictMode":  map[string]any{"supported": true, "default": false},
		"polygonTypes":    []string{"triangle", "quadrilateral"},
		"multiViewImages": map[string]any{"supported": true, "maxViews": 8, "viewTypes": []string{"front", "left", "right", "back", "top", "bottom", "left_back", "right_back"}},
	}
	if isGlobal {
		vp["credit_price_usd"] = creditPrice
		vp["reserve_usd"] = reserve
		capMap["creditPriceUsd"] = creditPrice
	} else {
		vp["credit_price_cny"] = creditPrice
		vp["reserve_cny"] = reserve
		capMap["creditPriceCny"] = creditPrice
	}
	entry.VideoPricing = vp
	setVideoModelCapabilities(entry, capMap)
	return true
}

// Project the same capability catalog used by submit validation, without prices
// or channel credentials. Clients may cache the projection by its own hash.
func applyVideoModelCapabilities(entry *dto.OpenAIModels, group string) {
	entry.VideoCapabilities, entry.VideoCapabilitiesVersion = nil, ""
	entry.VideoPricing = nil
	if (group == ratio_setting.EnterpriseBillingGroup || group == ratio_setting.GlobalUSDPricebookGroup) && projectHy3DModelCapabilitiesForGroup(entry, group) {
		return
	}
	if projectWanVideoCapabilities(entry, group) {
		return
	}
	spec, ok := ratio_setting.ResolveVideoCapability(entry.Id, group)
	if !ok && group == ratio_setting.GlobalUSDPricebookGroup {
		spec, ok = ratio_setting.ResolveGlobalUSDVideoModel(entry.Id)
	}
	if !ok {
		if _, isPrevis := ratio_setting.TokenHubPrevisPricingFor(entry.Id); isPrevis {
			if group == ratio_setting.EnterpriseBillingGroup {
				spec = ratio_setting.WandVegaPrevisTemplate(entry.Id)
				ok = true
			} else if group == ratio_setting.GlobalUSDPricebookGroup {
				if _, priced := ratio_setting.TokenHubPrevisPricingForMarket(entry.Id, model.WalletMarketGlobal); priced {
					spec = ratio_setting.WandVegaPrevisTemplate(entry.Id)
					ok = true
				}
			}
		}
	}
	if !ok {
		return
	}
	projectVideoModelCapabilitiesForGroup(entry, spec, group)
}

func applyEnterpriseVideoModelCapabilities(entry *dto.OpenAIModels) {
	entry.VideoCapabilities, entry.VideoCapabilitiesVersion = nil, ""
	entry.VideoPricing = nil
	if projectHy3DModelCapabilities(entry) {
		return
	}
	if _, isPrevis := ratio_setting.TokenHubPrevisPricingFor(entry.Id); isPrevis {
		spec := ratio_setting.WandVegaPrevisTemplate(entry.Id)
		group, _ := ratio_setting.EnterprisePricedModelSourceGroup(entry.Id)
		projectVideoModelCapabilitiesForGroup(entry, spec, group)
		return
	}
	if ratio_setting.IsAliOmniVideoModel(entry.Id) {
		wanGroup := ratio_setting.EnterpriseBillingGroup
		if !ratio_setting.EnterpriseCNYPricebookEnabled() {
			wanGroup, _ = ratio_setting.EnterpriseModelSourceGroup(entry.Id)
		}
		projectWanVideoCapabilities(entry, wanGroup)
		return
	}
	if !ratio_setting.EnterpriseCNYPricebookEnabled() {
		group, _ := ratio_setting.EnterpriseModelSourceGroup(entry.Id)
		applyVideoModelCapabilities(entry, group)
		return
	}
	spec, ok := ratio_setting.ResolveEnterpriseVideoModel(entry.Id)
	if ok {
		group, _ := ratio_setting.EnterprisePricedModelSourceGroup(entry.Id)
		projectVideoModelCapabilitiesForGroup(entry, spec, group)
	}
}

// projectVideoModelCapabilities keeps the transport-neutral projection used
// when the caller has no group to resolve a route from.
func projectVideoModelCapabilities(entry *dto.OpenAIModels, spec ratio_setting.VideoModelSpec) {
	projectVideoModelCapabilitiesForGroup(entry, spec, "")
}

func projectVideoModelCapabilitiesForGroup(entry *dto.OpenAIModels, spec ratio_setting.VideoModelSpec, group string) {
	if spec.Payload == ratio_setting.PayloadTokenHubKling && spec.Seconds != nil {
		// An operator may narrow a route, but cannot expand the native protocol.
		maxImages := min(spec.Images.Max, 1)
		minSeconds, maxSeconds := max(spec.Seconds.Min, tokenhub.MinDurationSeconds), min(spec.Seconds.Max, tokenhub.MaxDurationSeconds)
		resolutions := []string{}
		for _, resolution := range spec.Resolutions {
			if common.StringsContains(tokenhub.SupportedResolutions, resolution) {
				resolutions = append(resolutions, resolution)
			}
		}
		if minSeconds > maxSeconds || spec.Images.Min > maxImages || len(resolutions) == 0 {
			return
		}
		operations := []string{}
		if spec.Images.Min == 0 {
			operations = append(operations, "text_to_video")
		}
		if maxImages > 0 {
			operations = append(operations, "image_to_video")
		}
		defaultRatio := ""
		if len(spec.Ratios) > 0 {
			defaultRatio = spec.Ratios[0]
		}
		setVideoModelCapabilities(entry, map[string]any{
			"references": map[string]any{"promptMaxChars": 0, "promptMaxUtf16Units": 0,
				"minImages": spec.Images.Min, "maxImages": maxImages, "maxImageBytes": spec.Images.MaxBytes,
				"maxVideos": 0, "maxVideoBytes": 0, "maxVideoDurationSeconds": 0,
				"maxAudios": 0, "maxAudioBytes": 0, "maxAudioDurationSeconds": 0},
			"duration": map[string]any{"selection": "range", "min": minSeconds, "max": maxSeconds, "step": 1, "default": min(max(spec.Seconds.Default, minSeconds), maxSeconds)},
			"ratios":   spec.Ratios, "defaultRatio": defaultRatio,
			"resolutions": resolutions, "defaultResolution": resolutions[0],
			"generateAudio": map[string]any{"supported": spec.Audio, "default": spec.Audio},
			"watermark":     map[string]any{"supported": false, "default": false},
			"operations":    operations, "defaultOperation": operations[0], "taskTypeConstraints": false,
			"frameRatioAdaptive": true,
		})
		return
	}
	if spec.Payload == ratio_setting.PayloadTokenHubPrevis {
		isGlobal := group == ratio_setting.GlobalUSDPricebookGroup
		market := ""
		currency := "CNY"
		sym := "¥"
		if isGlobal {
			market = model.WalletMarketGlobal
			currency = "USD"
			sym = "$"
		}
		previsPricing, _ := ratio_setting.TokenHubPrevisPricingForMarket(spec.ID, market)
		operations := []string{"text_to_video", "image_to_video", "reference_to_video", "edit"}
		defaultRatio := "16:9"
		if len(spec.Ratios) > 0 && !common.StringsContains(spec.Ratios, defaultRatio) {
			defaultRatio = spec.Ratios[0]
		}
		maxImages := spec.Images.Max
		if maxImages <= 0 {
			maxImages = 30
		}
		entry.DisplayName = spec.Label
		displayLines := []string{
			fmt.Sprintf("规划推理：输入 %s%s / 缓存写 %s%s / 缓存命中 %s%s / 输出 %s%s（每百万 tokens）",
				sym, trimFloat4(previsPricing.InputCNYPerM), sym, trimFloat4(previsPricing.CacheWritePerM),
				sym, trimFloat4(previsPricing.CacheHitPerM), sym, trimFloat4(previsPricing.OutputCNYPerM)),
			fmt.Sprintf("云端白模渲染：%s%s / 分钟（不足 1 分钟按秒折算）", sym, trimFloat4(previsPricing.RenderCNYPerMin)),
		}
		if isGlobal {
			displayLines = []string{
				fmt.Sprintf("Planning inference: input %s%s / cache write %s%s / cache hit %s%s / output %s%s per 1M tokens",
					sym, trimFloat4(previsPricing.InputCNYPerM), sym, trimFloat4(previsPricing.CacheWritePerM),
					sym, trimFloat4(previsPricing.CacheHitPerM), sym, trimFloat4(previsPricing.OutputCNYPerM)),
				fmt.Sprintf("Cloud previs render: %s%s/min (prorated per second)", sym, trimFloat4(previsPricing.RenderCNYPerMin)),
			}
		}
		entry.VideoPricing = map[string]any{
			"currency":      currency,
			"mode":          "previs_tokens_and_render",
			"display_lines": displayLines,
		}
		if previsPricing.ReserveCNY > 0 {
			if isGlobal {
				entry.VideoPricing["reserve_usd"] = previsPricing.ReserveCNY
			} else {
				entry.VideoPricing["reserve_cny"] = previsPricing.ReserveCNY
			}
		}
		setVideoModelCapabilities(entry, map[string]any{
			"references": map[string]any{
				"promptMaxChars": 100000, "minImages": 0, "maxImages": maxImages, "maxImageBytes": spec.Images.MaxBytes,
				"maxVideos": 0, "maxAudios": 0,
			},
			"duration": map[string]any{"selection": "range", "min": 4, "max": 15, "step": 1, "default": 8},
			"ratios":   spec.Ratios, "defaultRatio": defaultRatio,
			"resolutions": []string{"720p"}, "defaultResolution": "720p",
			"generateAudio": map[string]any{"supported": false, "default": false},
			"watermark":     map[string]any{"supported": false, "default": false},
			"operations":    operations, "defaultOperation": "text_to_video",
			"frameRatioAdaptive": false,
			"previs": map[string]any{
				"blenderUrl":     true,
				"outputsBlender": previsPricing.OutputsBlender,
				"previousTaskId": true,
				"promptMaxChars": 100000,
			},
		})
		return
	}
	if spec.Payload == ratio_setting.PayloadFalH3 && spec.Seconds != nil {
		entry.DisplayName = spec.Label
		currency := videoPricingCurrencyForGroup(group)
		h3Pricing := spec.Pricing
		if h3Pricing.Mode == "" {
			h3Pricing.Mode = "seconds"
		}
		entry.VideoPricing = map[string]any{
			"currency":      currency,
			"mode":          "seconds",
			"rates":         spec.Pricing.Rates,
			"display_lines": formatVideoPricingDisplayLinesForCurrency(h3Pricing, currency),
		}
		if spec.Pricing.FalReference != nil {
			entry.VideoPricing["reference_invoice"] = spec.Pricing.FalReference
		}
		if spec.Pricing.ReferenceImage > 0 {
			entry.VideoPricing["reference_image"] = spec.Pricing.ReferenceImage
			entry.VideoPricing["free_reference_images"] = spec.Pricing.FreeReferenceImages
		}
		h3Style, isStyle := ratio_setting.FalH3StyleForModel(spec.ID)
		hasReferenceOp := !isStyle && (ratio_setting.IsFalH3BaseModel(spec.ID) || spec.Pricing.FalReference != nil)
		operations := []string{"text_to_video", "image_to_video", "audio_to_video"}
		if hasReferenceOp {
			operations = append(operations, "reference_to_video")
		}
		operationReferences := map[string]any{
			"image_to_video": map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 1},
		}
		if spec.ID == ratio_setting.FalH3BeefTVModel {
			operations = append(operations, "inpaint", "replace_element")
			operationReferences["inpaint"] = map[string]any{"maxImages": 0, "maxVideos": 1, "maxAudios": 0}
			operationReferences["replace_element"] = map[string]any{"maxImages": 0, "maxVideos": 1, "maxAudios": 0}
		}
		controls := map[string]any{"seed": true}
		if isStyle {
			operations = []string{"text_to_video", "image_to_video"}
			operationReferences = map[string]any{
				"image_to_video": map[string]any{"maxImages": 1, "maxVideos": 0, "maxAudios": 0},
			}
			if h3Style.Slug == "vhs" {
				controls["damageLevels"] = []string{"light", "medium", "heavy"}
			}
		} else if ratio_setting.IsFalH3BaseModel(spec.ID) {
			controls["promptExpansionModes"] = []string{"disabled", "fast", "balanced", "quality"}
		} else {
			controls["promptExpansionModes"] = []string{"disabled", "balanced", "quality"}
		}
		minSeconds := spec.Seconds.Min
		defaultSeconds := spec.Seconds.Default
		if ratio_setting.IsFalH3BaseModel(spec.ID) {
			minSeconds = max(minSeconds, 5)
			defaultSeconds = max(defaultSeconds, minSeconds)
		}
		var minimum any = minSeconds
		var step any = 1
		// Keep legacy min/step integer-compatible for already installed clients.
		if spec.Seconds.Step > 0 && spec.Seconds.FractionalMin == 0 {
			step = spec.Seconds.Step
		}
		h3Refs := map[string]any{"promptMaxChars": 0, "minImages": 0, "maxImages": spec.Images.Max, "maxImageBytes": spec.Images.MaxBytes,
			"maxVideos": spec.Videos.Max, "maxVideoBytes": spec.Videos.MaxBytes, "minVideoDurationSeconds": 2, "maxVideoDurationSeconds": spec.Videos.MaxTotalSeconds, "maxVideoTotalDurationSeconds": spec.Videos.MaxTotalSeconds,
			"maxAudios": spec.Audios.Max, "maxAudioBytes": spec.Audios.MaxBytes, "minAudioDurationSeconds": 2, "maxAudioDurationSeconds": spec.Audios.MaxTotalSeconds, "maxAudioTotalDurationSeconds": spec.Audios.MaxTotalSeconds}
		applyVideoImageDimensionCapabilities(h3Refs, spec)
		capability := map[string]any{
			"references": h3Refs,
			"duration":   map[string]any{"selection": "range", "min": minimum, "max": spec.Seconds.Max, "step": step, "default": defaultSeconds, "continuous": spec.Seconds.FractionalMin > 0},
			"ratios":     spec.Ratios, "defaultRatio": spec.Ratios[0], "resolutions": spec.Resolutions, "defaultResolution": spec.DefaultResolution(),
			"generateAudio": map[string]any{"supported": h3MuteSupported(spec.ID, group), "default": true}, "watermark": map[string]any{"supported": false, "default": false},
			"operations": operations, "defaultOperation": "text_to_video",
			"frameRatioAdaptive":  spec.ID != ratio_setting.FalH3BeefTVModel,
			"middleFrame":         spec.ID == ratio_setting.FalH3MaxModel && hasReferenceOp,
			"referenceOrder":      (spec.ID == ratio_setting.FalH3MaxModel || spec.ID == ratio_setting.FalH3Model) && hasReferenceOp,
			"operationReferences": operationReferences,
			"preferReferenceMode": ratio_setting.IsFalH3BaseModel(spec.ID),
			"controls":            controls,
		}
		if spec.Seconds.FractionalMin > 0 {
			capability["duration"].(map[string]any)["fractionalMin"] = spec.Seconds.FractionalMin
		}
		if spec.ID == ratio_setting.FalH3BeefTVModel {
			capability["scenePresets"] = ratio_setting.FalH3BeefTVScenePresets()
			controls["videoEdit"] = map[string]any{
				"durationMinSeconds":    1,
				"durationMaxSeconds":    min(15, spec.Seconds.Max),
				"followsSourceDuration": true,
				"preserveAudio":         true,
				"editModes":             []string{"auto", "remove", "look", "replace", "move"},
				"supportsTargetQuery":   true,
				"supportsEditBox":       true,
				"supportsEditPoint":     true,
				"supportsEditMove":      true,
				"supportsTargetRGB":     true,
			}
		}
		setVideoModelCapabilities(entry, capability)
		return
	}
	if ratio_setting.IsMagi2Payload(spec.Payload) && spec.Seconds != nil {
		entry.DisplayName = spec.Label
		currency := videoPricingCurrencyForGroup(group)
		magiPricing := spec.Pricing
		if magiPricing.Mode == "" {
			magiPricing.Mode = "seconds"
		}
		if len(magiPricing.Rates) > 0 {
			entry.VideoPricing = map[string]any{
				"currency":      currency,
				"mode":          "seconds",
				"rates":         magiPricing.Rates,
				"display_lines": formatVideoPricingDisplayLinesForCurrency(magiPricing, currency),
			}
		}
		operations := []string{"text_to_video"}
		operationReferences := map[string]any{}
		if magi2ImageToVideoSupported(spec, group) {
			operations = append(operations, "image_to_video")
			operationReferences["image_to_video"] = map[string]any{
				"maxImages": min(spec.Images.Max, 2),
				"maxVideos": 0,
				"maxAudios": 0,
			}
		}
		if spec.Images.Max > 0 || spec.Videos.Max > 0 || spec.Audios.Max > 0 {
			operations = append(operations, "reference_to_video")
			operationReferences["reference_to_video"] = map[string]any{
				"maxImages": spec.Images.Max,
				"maxVideos": spec.Videos.Max,
				"maxAudios": spec.Audios.Max,
			}
		}
		if spec.AudioOnly && spec.Audios.Max > 0 {
			operations = append(operations, "audio_to_video")
			operationReferences["audio_to_video"] = map[string]any{
				"maxImages": 0,
				"maxVideos": 0,
				"maxAudios": spec.Audios.Max,
			}
		}
		defaultRatio := "16:9"
		if len(spec.Ratios) > 0 {
			defaultRatio = spec.Ratios[0]
		}
		promptMaxChars := taskhiggsfield.MaxPromptChars
		minMediaSec := int(taskhiggsfield.MinMediaDurationSeconds)
		maxMediaSec := int(taskhiggsfield.MaxMediaDurationSeconds)
		maxMediaTotalSec := int(taskhiggsfield.MaxMediaTotalDurationSeconds)
		if spec.Payload == ratio_setting.PayloadSandAIMagi2 {
			promptMaxChars = tasksandai.MaxPromptChars
			minMediaSec = int(tasksandai.MinMediaDurationSeconds)
			maxMediaSec = int(tasksandai.MaxMediaDurationSeconds)
			maxMediaTotalSec = int(tasksandai.MaxMediaTotalDurationSeconds)
		}
		videoTotalMax := int(spec.Videos.MaxTotalSeconds)
		if videoTotalMax <= 0 {
			videoTotalMax = maxMediaTotalSec
		}
		audioTotalMax := int(spec.Audios.MaxTotalSeconds)
		if audioTotalMax <= 0 {
			audioTotalMax = maxMediaTotalSec
		}
		refs := map[string]any{
			"promptMaxChars":               promptMaxChars,
			"minImages":                    spec.Images.Min,
			"maxImages":                    spec.Images.Max,
			"maxImageBytes":                spec.Images.MaxBytes,
			"maxVideos":                    spec.Videos.Max,
			"maxVideoBytes":                spec.Videos.MaxBytes,
			"minVideoDurationSeconds":      minMediaSec,
			"maxVideoDurationSeconds":      min(maxMediaSec, videoTotalMax),
			"maxVideoTotalDurationSeconds": videoTotalMax,
			"maxAudios":                    spec.Audios.Max,
			"maxAudioBytes":                spec.Audios.MaxBytes,
			"minAudioDurationSeconds":      minMediaSec,
			"maxAudioDurationSeconds":      min(maxMediaSec, audioTotalMax),
			"maxAudioTotalDurationSeconds": audioTotalMax,
		}
		if spec.Payload == ratio_setting.PayloadSandAIMagi2 {
			refs["maxImagePixels"] = tasksandai.MaxImagePixels
		}
		applyVideoImageDimensionCapabilities(refs, spec)
		watermarkSupported := magi2WatermarkSupported(spec, group)
		capability := map[string]any{
			"references":          refs,
			"duration":            map[string]any{"selection": "range", "min": spec.Seconds.Min, "max": spec.Seconds.Max, "step": 1, "default": spec.Seconds.Default},
			"ratios":              spec.Ratios,
			"defaultRatio":        defaultRatio,
			"resolutions":         spec.Resolutions,
			"defaultResolution":   spec.DefaultResolution(),
			"generateAudio":       map[string]any{"supported": spec.Audio, "default": spec.Audio},
			"watermark":           map[string]any{"supported": watermarkSupported, "default": false},
			"operations":          operations,
			"defaultOperation":    "text_to_video",
			"frameRatioAdaptive":  false,
			"operationReferences": operationReferences,
			"controls":            map[string]any{"seed": true},
		}
		if spec.Payload == ratio_setting.PayloadSandAIMagi2 {
			capability["referenceOrder"] = true
		}
		setVideoModelCapabilities(entry, capability)
		return
	}
	if ratio_setting.IsKlingV4Payload(spec.Payload) && spec.Seconds != nil {
		entry.DisplayName = spec.Label
		currency := videoPricingCurrencyForGroup(group)
		klingPricing := spec.Pricing
		if klingPricing.Mode == "" {
			klingPricing.Mode = "kling_v4_seconds"
		}
		if len(klingPricing.Rates) > 0 {
			entry.VideoPricing = map[string]any{
				"currency":      currency,
				"mode":          klingPricing.Mode,
				"rates":         klingPricing.Rates,
				"display_lines": formatVideoPricingDisplayLinesForCurrency(klingPricing, currency),
			}
		}
		isFlash := ratio_setting.IsKlingV4FlashModel(spec.ID)
		isV45 := ratio_setting.IsKlingV45PreviewModel(spec.ID)
		if isV45 {
			hasDirect, hasVOD, hasAny := service.KlingV4EnabledRouteTypes(group, spec.ID)
			vodOnly := !hasDirect && hasVOD
			conservativeAuto := !hasDirect && !hasVOD && hasAny

			resolutions := make([]string, 0, len(spec.Resolutions))
			for _, res := range spec.Resolutions {
				norm := strings.ToLower(strings.TrimSpace(res))
				if (norm == "1080p" || norm == "480p") && !common.StringsContains(resolutions, norm) {
					resolutions = append(resolutions, norm)
				}
			}
			if len(resolutions) == 0 {
				resolutions = []string{"1080p", "480p"}
			}
			defaultResolution := spec.DefaultResolution()
			if !common.StringsContains(resolutions, defaultResolution) {
				defaultResolution = resolutions[0]
			}
			supportsDraft := common.StringsContains(resolutions, "480p") && common.StringsContains(resolutions, "1080p")
			operations := []string{"text_to_video", "image_to_video"}
			if supportsDraft {
				operations = append(operations, "draft_to_final")
			}
			operationReferences := map[string]any{
				"image_to_video": map[string]any{
					"maxImages": min(spec.Images.Max, taskklingv4.MaxV45Images),
					"maxVideos": 0,
					"maxAudios": 0,
				},
			}
			ratios := make([]string, 0, len(spec.Ratios))
			for _, r := range spec.Ratios {
				if (vodOnly || conservativeAuto) && strings.EqualFold(strings.TrimSpace(r), "adaptive") {
					continue
				}
				ratios = append(ratios, r)
			}
			defaultRatio := "16:9"
			if len(ratios) > 0 && !common.StringsContains(ratios, defaultRatio) {
				defaultRatio = ratios[0]
			}
			minSec := max(spec.Seconds.Min, taskklingv4.MinDurationSeconds)
			maxSec := spec.Seconds.Max
			if maxSec <= 0 || maxSec > taskklingv4.MaxV45DurationSeconds {
				maxSec = taskklingv4.MaxV45DurationSeconds
			}
			defSec := spec.Seconds.Default
			if defSec < minSec || defSec > maxSec {
				defSec = taskklingv4.DefaultDurationSeconds
			}
			var duration map[string]any
			if hasDirect && spec.Seconds.Auto {
				values := make([]int, 0, maxSec-minSec+2)
				values = append(values, -1)
				for sec := minSec; sec <= maxSec; sec++ {
					values = append(values, sec)
				}
				duration = map[string]any{"selection": "enum", "values": values, "default": defSec}
			} else {
				duration = map[string]any{"selection": "range", "min": minSec, "max": maxSec, "step": 1, "default": defSec}
			}
			refs := map[string]any{
				"promptMaxChars":               taskklingv4.MaxV45PromptWeightedChar,
				"minImages":                    spec.Images.Min,
				"maxImages":                    min(spec.Images.Max, taskklingv4.MaxV45Images),
				"maxImageBytes":                spec.Images.MaxBytes,
				"maxVideos":                    0,
				"maxVideoBytes":                0,
				"minVideoDurationSeconds":      0,
				"maxVideoDurationSeconds":      0,
				"maxVideoTotalDurationSeconds": 0,
				"maxAudios":                    0,
				"maxAudioBytes":                0,
				"minAudioDurationSeconds":      0,
				"maxAudioDurationSeconds":      0,
				"maxAudioTotalDurationSeconds": 0,
			}
			applyVideoImageDimensionCapabilities(refs, spec)
			capability := map[string]any{
				"references":          refs,
				"duration":            duration,
				"ratios":              ratios,
				"defaultRatio":        defaultRatio,
				"resolutions":         resolutions,
				"defaultResolution":   defaultResolution,
				"generateAudio":       map[string]any{"supported": false, "default": true},
				"watermark":           map[string]any{"supported": hasDirect, "default": false},
				"draft":               map[string]any{"supported": supportsDraft, "default": false},
				"operations":          operations,
				"defaultOperation":    "text_to_video",
				"frameRatioAdaptive":  true,
				"middleFrame":         false,
				"referenceOrder":      false,
				"operationReferences": operationReferences,
			}
			setVideoModelCapabilities(entry, capability)
			return
		}
		// Capability projection policy:
		//   - Both Direct and VOD Kling 4.0 always output native audio (generateAudio: {supported: false, default: true}).
		//   - VOD-only: expose VOD-native options (2k, -1/3..30s, 4.0 lastFrameOnly,
		//     flash maxImages=2 & watermark) and withhold Direct-only controls (HDR/omni/elements/voices).
		//   - Direct-only & mixed (Direct+VOD): advertise Direct-routed capabilities (the channel gate
		//     redirects Direct-only requests to Direct) and stay conservative on VOD-only options so no
		//     impossible cross-route combination (e.g. HDR + 2k) is advertised.
		hasDirect, hasVOD, hasAny := service.KlingV4EnabledRouteTypes(group, spec.ID)
		vodOnly := !hasDirect && hasVOD
		conservativeAuto := !hasDirect && !hasVOD && hasAny

		operations := []string{"text_to_video", "image_to_video"}
		maxI2VImages := 10
		if isFlash {
			if vodOnly {
				maxI2VImages = 2
			} else {
				maxI2VImages = 1
			}
		}
		operationReferences := map[string]any{
			"image_to_video": map[string]any{
				"maxImages": min(spec.Images.Max, maxI2VImages),
				"maxVideos": 0,
				"maxAudios": 0,
			},
		}
		if hasDirect {
			operations = append(operations, "reference_to_video")
			operationReferences["reference_to_video"] = map[string]any{
				"maxImages": spec.Images.Max,
				"maxVideos": spec.Videos.Max,
				"maxAudios": 0,
			}
		}
		defaultRatio := "16:9"
		if len(spec.Ratios) > 0 {
			defaultRatio = spec.Ratios[0]
		}
		maxImages := spec.Images.Max
		maxVideos := spec.Videos.Max
		maxVideoBytes := spec.Videos.MaxBytes
		minVideoSec := int(taskklingv4.MinVideoDurationSeconds)
		videoTotalMax := int(spec.Videos.MaxTotalSeconds)
		if videoTotalMax <= 0 {
			videoTotalMax = int(taskklingv4.MaxVideoDurationSeconds)
		}
		maxVideoDur := min(int(taskklingv4.MaxVideoDurationSeconds), videoTotalMax)
		if !hasDirect {
			maxImages = min(spec.Images.Max, maxI2VImages)
			maxVideos = 0
			maxVideoBytes = 0
			minVideoSec = 0
			maxVideoDur = 0
			videoTotalMax = 0
		}
		refs := map[string]any{
			"promptMaxChars":               taskklingv4.MaxPromptWeightedChars,
			"minImages":                    spec.Images.Min,
			"maxImages":                    maxImages,
			"maxImageBytes":                spec.Images.MaxBytes,
			"maxVideos":                    maxVideos,
			"maxVideoBytes":                maxVideoBytes,
			"minVideoDurationSeconds":      minVideoSec,
			"maxVideoDurationSeconds":      maxVideoDur,
			"maxVideoTotalDurationSeconds": videoTotalMax,
			"maxAudios":                    0,
			"maxAudioBytes":                0,
			"minAudioDurationSeconds":      0,
			"maxAudioDurationSeconds":      0,
			"maxAudioTotalDurationSeconds": 0,
		}
		applyVideoImageDimensionCapabilities(refs, spec)

		resolutions := make([]string, 0, len(spec.Resolutions))
		for _, res := range spec.Resolutions {
			norm := strings.ToLower(strings.TrimSpace(res))
			if vodOnly {
				if norm == "720p" || norm == "1080p" || norm == "2k" || norm == "4k" {
					resolutions = append(resolutions, norm)
				}
			} else if isFlash {
				if norm == "720p" {
					resolutions = append(resolutions, norm)
				}
			} else if norm == "720p" || norm == "1080p" || norm == "4k" {
				resolutions = append(resolutions, norm)
			}
		}
		if len(resolutions) == 0 {
			resolutions = append(resolutions, spec.Resolutions...)
		}
		defaultResolution := spec.DefaultResolution()
		if len(resolutions) > 0 && !common.StringsContains(resolutions, defaultResolution) {
			defaultResolution = resolutions[0]
		}

		var duration map[string]any
		if vodOnly {
			const vodMinSec, vodMaxSec = 3, 30
			defSec := spec.Seconds.Default
			if defSec < vodMinSec || defSec > vodMaxSec {
				defSec = taskklingv4.DefaultDurationSeconds
			}
			values := make([]int, 0, vodMaxSec-vodMinSec+2)
			values = append(values, -1)
			for sec := vodMinSec; sec <= vodMaxSec; sec++ {
				values = append(values, sec)
			}
			duration = map[string]any{"selection": "enum", "values": values, "default": defSec}
		} else {
			minSec := max(spec.Seconds.Min, taskklingv4.MinDurationSeconds)
			maxSec := spec.Seconds.Max
			if isFlash && maxSec > taskklingv4.MaxFlashDurationSeconds {
				maxSec = taskklingv4.MaxFlashDurationSeconds
			} else if !isFlash && maxSec > taskklingv4.MaxDurationSeconds {
				maxSec = taskklingv4.MaxDurationSeconds
			}
			defSec := min(max(spec.Seconds.Default, minSec), maxSec)
			duration = map[string]any{"selection": "range", "min": minSec, "max": maxSec, "step": 1, "default": defSec}
		}

		watermarkSupported := hasDirect || (vodOnly && isFlash)
		if conservativeAuto {
			watermarkSupported = false
		}

		capability := map[string]any{
			"references":          refs,
			"duration":            duration,
			"ratios":              spec.Ratios,
			"defaultRatio":        defaultRatio,
			"resolutions":         resolutions,
			"defaultResolution":   defaultResolution,
			"generateAudio":       map[string]any{"supported": false, "default": true},
			"watermark":           map[string]any{"supported": watermarkSupported, "default": false},
			"operations":          operations,
			"defaultOperation":    "text_to_video",
			"frameRatioAdaptive":  false,
			"middleFrame":         !isFlash,
			"referenceOrder":      hasDirect,
			"operationReferences": operationReferences,
		}
		if vodOnly && !isFlash {
			capability["lastFrameOnly"] = true
		}
		if hasDirect {
			controls := map[string]any{
				"audio":       []string{"native", "original"},
				"maxElements": taskklingv4.MaxElements,
			}
			if !isFlash {
				controls["maxVoices"] = taskklingv4.MaxVoices
			}
			if !isFlash && hasConfiguredKlingV4HDRRate(spec, klingPricing) {
				controls["dynamicRange"] = []string{"sdr", "hdr"}
				if hdrRes := klingV4HDRResolutions(spec, klingPricing); len(hdrRes) > 0 {
					controls["dynamicRangeResolutions"] = hdrRes
				}
			}
			capability["controls"] = controls
		}
		setVideoModelCapabilities(entry, capability)
		return
	}
	if spec.Payload == ratio_setting.PayloadVODPixVerse && spec.Seconds != nil {
		entry.DisplayName = spec.Label
		currency := videoPricingCurrencyForGroup(group)
		pixPricing := spec.Pricing
		if pixPricing.Mode == "" {
			pixPricing.Mode = "seconds"
		}
		if len(pixPricing.Rates) > 0 {
			entry.VideoPricing = map[string]any{
				"currency":      currency,
				"mode":          "seconds",
				"rates":         pixPricing.Rates,
				"display_lines": formatPixVerseV7PricingDisplayLinesForCurrency(pixPricing, currency),
			}
		}
		ratios := make([]string, 0, len(spec.Ratios))
		for _, r := range spec.Ratios {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				ratios = append(ratios, trimmed)
			}
		}
		defaultRatio := "16:9"
		if len(ratios) > 0 && !common.StringsContains(ratios, defaultRatio) {
			defaultRatio = ratios[0]
		}
		resolutions := make([]string, 0, len(spec.Resolutions))
		for _, res := range spec.Resolutions {
			if norm := strings.ToLower(strings.TrimSpace(res)); norm == "480p" || norm == "720p" || norm == "1080p" || norm == "2k" {
				if !common.StringsContains(resolutions, norm) {
					resolutions = append(resolutions, norm)
				}
			}
		}
		if len(resolutions) == 0 {
			resolutions = []string{"1080p", "720p", "480p", "2k"}
		}
		defaultResolution := spec.DefaultResolution()
		if !common.StringsContains(resolutions, defaultResolution) {
			defaultResolution = resolutions[0]
		}
		minSec, maxSec := max(spec.Seconds.Min, 3), spec.Seconds.Max
		if maxSec > 60 || maxSec < minSec {
			maxSec = 60
		}
		defSec := spec.Seconds.Default
		if defSec < minSec || defSec > maxSec {
			defSec = 5
		}
		refs := map[string]any{
			"promptMaxChars":               20000,
			"minImages":                    spec.Images.Min,
			"maxImages":                    spec.Images.Max,
			"maxImageBytes":                spec.Images.MaxBytes,
			"maxVideos":                    spec.Videos.Max,
			"maxVideoBytes":                spec.Videos.MaxBytes,
			"minVideoDurationSeconds":      3,
			"maxVideoDurationSeconds":      30,
			"maxVideoTotalDurationSeconds": 30,
			"maxAudios":                    spec.Audios.Max,
			"maxAudioBytes":                spec.Audios.MaxBytes,
			"minAudioDurationSeconds":      3,
			"maxAudioDurationSeconds":      30,
			"maxAudioTotalDurationSeconds": 30,
		}
		applyVideoImageDimensionCapabilities(refs, spec)
		setVideoModelCapabilities(entry, map[string]any{
			"references":         refs,
			"duration":           map[string]any{"selection": "range", "min": minSec, "max": maxSec, "step": 1, "default": defSec},
			"ratios":             ratios,
			"defaultRatio":       defaultRatio,
			"resolutions":        resolutions,
			"defaultResolution":  defaultResolution,
			"generateAudio":      map[string]any{"supported": spec.Audio, "default": spec.Audio},
			"watermark":          map[string]any{"supported": false, "default": false},
			"operations":         []string{"text_to_video", "image_to_video", "reference_to_video"},
			"defaultOperation":   "text_to_video",
			"frameRatioAdaptive": true,
			"middleFrame":        false,
			"referenceOrder":     true,
			"operationReferences": map[string]any{
				"image_to_video":     map[string]any{"maxImages": 1, "maxVideos": 0, "maxAudios": 0},
				"reference_to_video": map[string]any{"maxImages": spec.Images.Max, "maxVideos": spec.Videos.Max, "maxAudios": spec.Audios.Max},
			},
			"taskTypeConstraints": false,
		})
		return
	}
	if spec.Payload == ratio_setting.PayloadVODVegaLite && spec.Seconds != nil {
		entry.DisplayName = spec.Label
		currency := videoPricingCurrencyForGroup(group)
		vegaPricing := spec.Pricing
		if vegaPricing.Mode == "" {
			vegaPricing.Mode = "seconds"
		}
		if len(vegaPricing.Rates) > 0 {
			entry.VideoPricing = map[string]any{
				"currency":      currency,
				"mode":          "seconds",
				"rates":         vegaPricing.Rates,
				"display_lines": formatPixVerseV7PricingDisplayLinesForCurrency(vegaPricing, currency),
			}
		}
		ratios := make([]string, 0, len(spec.Ratios))
		for _, r := range spec.Ratios {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				ratios = append(ratios, trimmed)
			}
		}
		defaultRatio := "adaptive"
		if len(ratios) > 0 && !common.StringsContains(ratios, defaultRatio) {
			defaultRatio = ratios[0]
		}
		resolutions := make([]string, 0, len(spec.Resolutions))
		for _, res := range spec.Resolutions {
			if norm := strings.ToLower(strings.TrimSpace(res)); norm == "480p" || norm == "720p" || norm == "1080p" || norm == "2k" || norm == "4k" {
				if !common.StringsContains(resolutions, norm) {
					resolutions = append(resolutions, norm)
				}
			}
		}
		if len(resolutions) == 0 {
			resolutions = []string{"1080p", "720p", "480p", "2k", "4k"}
		}
		defaultResolution := spec.DefaultResolution()
		if !common.StringsContains(resolutions, defaultResolution) {
			defaultResolution = resolutions[0]
		}
		vegaLimits, _ := relaycommon.WandSeedanceLimitsForVersion("1.5-lite")
		minSec, maxSec := max(spec.Seconds.Min, vegaLimits.MinSeconds), spec.Seconds.Max
		if maxSec > vegaLimits.MaxSeconds || maxSec < minSec {
			maxSec = vegaLimits.MaxSeconds
		}
		defSec := spec.Seconds.Default
		if defSec < minSec || defSec > maxSec {
			defSec = vegaLimits.DefaultDuration
		}
		refs := map[string]any{
			"promptMaxChars":               20000,
			"minImages":                    spec.Images.Min,
			"maxImages":                    spec.Images.Max,
			"maxImageBytes":                spec.Images.MaxBytes,
			"maxVideos":                    spec.Videos.Max,
			"maxVideoBytes":                spec.Videos.MaxBytes,
			"minVideoDurationSeconds":      vegaLimits.MinSeconds,
			"maxVideoDurationSeconds":      vegaLimits.MaxInputVideoSeconds,
			"maxVideoTotalDurationSeconds": vegaLimits.MaxInputVideoSeconds,
			"maxAudios":                    spec.Audios.Max,
			"maxAudioBytes":                spec.Audios.MaxBytes,
			"minAudioDurationSeconds":      vegaLimits.MinSeconds,
			"maxAudioDurationSeconds":      vegaLimits.MaxInputVideoSeconds,
			"maxAudioTotalDurationSeconds": vegaLimits.MaxInputVideoSeconds,
		}
		applyVideoImageDimensionCapabilities(refs, spec)
		setVideoModelCapabilities(entry, map[string]any{
			"references":         refs,
			"duration":           map[string]any{"selection": "range", "min": minSec, "max": maxSec, "step": 1, "default": defSec, "auto": spec.Seconds.Auto},
			"ratios":             ratios,
			"defaultRatio":       defaultRatio,
			"resolutions":        resolutions,
			"defaultResolution":  defaultResolution,
			"generateAudio":      map[string]any{"supported": spec.Audio, "default": spec.Audio},
			"watermark":          map[string]any{"supported": false, "default": false},
			"operations":         []string{"text_to_video", "image_to_video", "reference_to_video", "edit", "extend"},
			"defaultOperation":   "text_to_video",
			"frameRatioAdaptive": true,
			"middleFrame":        false,
			"referenceOrder":     true,
			"operationReferences": map[string]any{
				"image_to_video":     map[string]any{"maxImages": 2, "maxVideos": 0, "maxAudios": 0},
				"reference_to_video": map[string]any{"maxImages": spec.Images.Max, "maxVideos": spec.Videos.Max, "maxAudios": spec.Audios.Max},
				"edit":               map[string]any{"maxImages": spec.Images.Max, "maxVideos": spec.Videos.Max, "maxAudios": spec.Audios.Max},
				"extend":             map[string]any{"maxImages": spec.Images.Max, "maxVideos": spec.Videos.Max, "maxAudios": spec.Audios.Max},
			},
			"taskTypeConstraints": false,
		})
		return
	}
	if spec.Payload != "seedance" || spec.Seconds == nil {
		return
	}
	seedanceNamed := ratio_setting.SeedancePortraitBase(entry.Id) != "" || entry.Id == "seedance-2.0" || entry.Id == "seedance-2.5" || entry.Id == "seedance-2.5-flash" || entry.Id == "seedance-2.0-fast" || entry.Id == "seedance-2.0-mini"
	if seedanceNamed || len(spec.Pricing.Rates) > 0 {
		if spec.Label != "" {
			entry.DisplayName = spec.Label
		}
	}
	if spec.Pricing.Mode != "" && len(spec.Pricing.Rates) > 0 {
		currency := videoPricingCurrencyForGroup(group)
		entry.VideoPricing = map[string]any{
			"currency":      currency,
			"mode":          spec.Pricing.Mode,
			"rates":         spec.Pricing.Rates,
			"display_lines": formatVideoPricingDisplayLinesForCurrency(spec.Pricing, currency),
		}
		if spec.Pricing.MinReferenceSeconds > 0 {
			entry.VideoPricing["min_reference_seconds"] = spec.Pricing.MinReferenceSeconds
		}
	}
	minVideoPixels, maxVideoPixels := relaycommon.SeedanceReferenceVideoPixelBounds(spec.ID, "", true)
	refs := map[string]any{
		// The Seedance catalog and submit validator do not impose a character
		// ceiling. Do not advertise an invented client-side rejection threshold.
		"promptMaxChars": 0,
		"minImages":      spec.Images.Min, "maxImages": spec.Images.Max, "maxImageBytes": spec.Images.MaxBytes,
		"maxVideos": spec.Videos.Max, "maxVideoBytes": spec.Videos.MaxBytes,
		"maxAudios": spec.Audios.Max, "maxAudioBytes": spec.Audios.MaxBytes,
		"minVideoDurationSeconds": 2, "maxVideoDurationSeconds": spec.Videos.MaxTotalSeconds,
		"maxVideoTotalDurationSeconds": spec.Videos.MaxTotalSeconds,
		"minAudioDurationSeconds":      2, "maxAudioDurationSeconds": spec.Audios.MaxTotalSeconds,
		"maxAudioTotalDurationSeconds": spec.Audios.MaxTotalSeconds,
		"minVideoWidth":                300, "maxVideoWidth": 6000, "minVideoHeight": 300, "maxVideoHeight": 6000,
		"minVideoAspect": 0.4, "maxVideoAspect": 2.5,
		"minVideoPixels": minVideoPixels, "maxVideoPixels": maxVideoPixels,
	}
	applyVideoImageDimensionCapabilities(refs, spec)
	operations := []string{"text_to_video"}
	if spec.Images.Max > 0 {
		operations = append(operations, "image_to_video", "reference_to_video")
	}
	if spec.AudioOnly {
		operations = append(operations, "audio_to_video")
	}
	for _, task := range spec.TaskTypes {
		if task == "extend" {
			operations = append(operations, "extend")
		}
		if task == "edit" {
			operations = append(operations, "inpaint", "replace_element", "style_transfer")
		}
	}
	if spec.SupportsDraft480p() {
		operations = append(operations, "draft_to_final")
	}
	watermark := true
	for _, field := range spec.Unsupported {
		if field == "watermark" {
			watermark = false
		}
	}
	defaultRatio := "16:9"
	if len(spec.Ratios) > 0 {
		defaultRatio = spec.Ratios[0]
	}
	duration := map[string]any{"selection": "range", "min": spec.Seconds.Min, "max": spec.Seconds.Max, "step": 1, "default": spec.Seconds.Default}
	if spec.Seconds.Auto {
		values := []int{-1}
		for seconds := spec.Seconds.Min; seconds <= spec.Seconds.Max; seconds++ {
			values = append(values, seconds)
		}
		duration = map[string]any{"selection": "enum", "values": values, "default": spec.Seconds.Default}
	}
	returnLastFrame := !common.StringsContains(spec.Unsupported, "return_last_frame")
	capability := map[string]any{
		"references": refs,
		"duration":   duration,
		"ratios":     spec.Ratios, "defaultRatio": defaultRatio,
		"resolutions": spec.Resolutions, "defaultResolution": spec.DefaultResolution(),
		"generateAudio":   map[string]any{"supported": spec.Audio, "default": false},
		"watermark":       map[string]any{"supported": watermark, "default": false},
		"draft":           map[string]any{"supported": spec.SupportsDraft480p(), "default": false},
		"returnLastFrame": map[string]any{"supported": returnLastFrame, "default": false},
		"webSearch":       map[string]any{"supported": spec.WebSearch, "default": false},
		"operations":      operations, "defaultOperation": "text_to_video",
		"frameRatioAdaptive":  spec.FrameRatioAdaptive,
		"taskTypeConstraints": common.StringsContains(spec.TaskTypes, "edit") || common.StringsContains(spec.TaskTypes, "extend"),
	}
	if videoDirectDeliverySupported(entry.Id, group) {
		capability["directDelivery"] = map[string]any{"supported": true}
	}
	setVideoModelCapabilities(entry, capability)
}

func hasConfiguredKlingV4HDRRate(spec ratio_setting.VideoModelSpec, pricing ratio_setting.VideoPricing) bool {
	if ratio_setting.IsKlingV4FlashModel(spec.ID) || ratio_setting.IsKlingV45PreviewModel(spec.ID) {
		return false
	}
	foundHDRCapable := false
	for _, res := range spec.Resolutions {
		normalized := strings.ToLower(strings.TrimSpace(res))
		if normalized != "1080p" && normalized != "4k" {
			continue
		}
		foundHDRCapable = true
		rate, ok := pricing.Rates[normalized]
		if !ok || rate.HDR <= 0 {
			return false
		}
	}
	return foundHDRCapable
}

func klingV4HDRResolutions(spec ratio_setting.VideoModelSpec, pricing ratio_setting.VideoPricing) []string {
	if ratio_setting.IsKlingV4FlashModel(spec.ID) || ratio_setting.IsKlingV45PreviewModel(spec.ID) {
		return nil
	}
	out := make([]string, 0, 2)
	for _, res := range spec.Resolutions {
		normalized := strings.ToLower(strings.TrimSpace(res))
		if normalized != "1080p" && normalized != "4k" {
			continue
		}
		if rate, ok := pricing.Rates[normalized]; ok && rate.HDR > 0 {
			out = append(out, normalized)
		}
	}
	return out
}

func applyVideoImageDimensionCapabilities(refs map[string]any, spec ratio_setting.VideoModelSpec) {
	minW, maxW, minH, maxH, minAspect, maxAspect, ok := spec.EffectiveImageDimensionBounds()
	if !ok {
		return
	}
	if minW > 0 {
		refs["minImageWidth"] = minW
	}
	if maxW > 0 {
		refs["maxImageWidth"] = maxW
	}
	if minH > 0 {
		refs["minImageHeight"] = minH
	}
	if maxH > 0 {
		refs["maxImageHeight"] = maxH
	}
	if minAspect > 0 {
		refs["minImageAspect"] = minAspect
	}
	if maxAspect > 0 {
		refs["maxImageAspect"] = maxAspect
	}
}

// h3MuteSupported reports the mute capability of the route that actually
// serves the model. fal always generates audio; the Tencent VOD route turns it
// off on request. A mixed or unknown pool stays conservative.
func h3MuteSupported(modelName, group string) bool {
	if group == "" {
		return false
	}
	channelType, ok := service.ExclusiveTopRouteChannelType(group, modelName)
	return ok && channelType == constant.ChannelTypeTencent
}

func magi2WatermarkSupported(spec ratio_setting.VideoModelSpec, group string) bool {
	if spec.Payload != ratio_setting.PayloadSandAIMagi2 || group == "" || group == "auto" {
		return false
	}
	return service.Magi2RouteSupportsDomesticWatermark(group, spec.ID)
}

func magi2ImageToVideoSupported(spec ratio_setting.VideoModelSpec, group string) bool {
	if spec.Images.Max <= 0 {
		return false
	}
	if spec.Payload != ratio_setting.PayloadSandAIMagi2 || group == "" {
		return true
	}
	if group == "auto" {
		return false
	}
	if model.DB == nil {
		return true
	}
	return service.HasActiveVideoRouteChannelType(group, spec.ID, constant.ChannelTypeSandAI)
}

// videoDirectDeliverySupported reports whether the model's top-priority route
// exclusively serves an approved direct-delivery Seedance model over an
// official Volcengine/BytePlus Ark channel.
func videoDirectDeliverySupported(modelName, group string) bool {
	if group == "" {
		return false
	}
	return service.ExclusiveTopRouteDirectVideoSupported(group, modelName)
}

func setVideoModelCapabilities(entry *dto.OpenAIModels, capability map[string]any) {
	raw, err := common.Marshal(capability)
	if err != nil {
		return
	}
	entry.VideoCapabilities = capability
	entry.VideoCapabilitiesVersion = fmt.Sprintf("%x", sha256.Sum256(raw))
	entry.SupportedEndpointTypes = []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
}

var videoResolutionDisplayOrder = map[string]int{
	"480p":  1,
	"720p":  2,
	"768p":  3,
	"1080p": 4,
	"2k":    5,
	"4k":    6,
}

func videoPricingCurrencyForGroup(group string) string {
	if group == ratio_setting.GlobalUSDPricebookGroup {
		return "USD"
	}
	return "CNY"
}

func currencySymbol(currency string) string {
	if strings.EqualFold(currency, "USD") {
		return "$"
	}
	return "¥"
}

func formatVideoPricingDisplayLines(pricing ratio_setting.VideoPricing) []string {
	return formatVideoPricingDisplayLinesForCurrency(pricing, "CNY")
}

func formatVideoPricingDisplayLinesForCurrency(pricing ratio_setting.VideoPricing, currency string) []string {
	isUSD := strings.EqualFold(strings.TrimSpace(currency), "USD")
	sym := currencySymbol(currency)
	lines := make([]string, 0, len(pricing.Rates)+2)
	resolutions := sortedVideoPricingResolutions(pricing.Rates)
	switch pricing.Mode {
	case "seconds":
		for _, res := range resolutions {
			rate := pricing.Rates[res]
			if isUSD {
				if pricing.FalReference != nil {
					lines = append(lines, fmt.Sprintf("%s: standard %s%s/s", res, sym, trimFloat4(rate.Output)))
				} else {
					lines = append(lines, fmt.Sprintf("%s: %s%s/s", res, sym, trimFloat4(rate.Output)))
				}
			} else if pricing.FalReference != nil {
				lines = append(lines, fmt.Sprintf("%s：普通生成 %s%s / 秒", res, sym, trimFloat4(rate.Output)))
			} else {
				lines = append(lines, fmt.Sprintf("%s：%s%s / 秒", res, sym, trimFloat4(rate.Output)))
			}
		}
		if pricing.ReferenceImage > 0 {
			if isUSD {
				lines = append(lines, fmt.Sprintf("First %d reference images free, then %s%s/image", pricing.FreeReferenceImages, sym, trimFloat4(pricing.ReferenceImage)))
			} else {
				lines = append(lines, fmt.Sprintf("前 %d 张参考图免费，之后 %s%s / 张", pricing.FreeReferenceImages, sym, trimFloat4(pricing.ReferenceImage)))
			}
		}
		if inv := pricing.FalReference; inv != nil {
			if isUSD {
				lines = append(lines, fmt.Sprintf("Reference generation: actual USD bill × 1.5 (reserve $%s, settled on completion)", trimFloat4(inv.ReserveUSD*1.5)))
			} else {
				lines = append(lines, fmt.Sprintf("参考生成：实际美元账单 × %s × 1.5；预留 ¥%s，出账后结算", trimFloat4(inv.USDCNY), trimFloat4(inv.ReserveUSD*inv.USDCNY*1.5)))
			}
		}
	case "combined_seconds":
		sameRate := true
		for _, res := range resolutions {
			rate := pricing.Rates[res]
			referenceRate := rate.Input
			if referenceRate <= 0 {
				referenceRate = rate.Output
			}
			if math.Abs(referenceRate-rate.Output) > 1e-9 {
				sameRate = false
				if isUSD {
					lines = append(lines, fmt.Sprintf("%s: %s%s/s, with reference video %s%s/s combined", res, sym, trimFloat4(rate.Output), sym, trimFloat4(referenceRate)))
				} else {
					lines = append(lines, fmt.Sprintf("%s：%s%s / 秒，含参考视频按合计秒数 %s%s / 秒", res, sym, trimFloat4(rate.Output), sym, trimFloat4(referenceRate)))
				}
			} else {
				if isUSD {
					lines = append(lines, fmt.Sprintf("%s: %s%s/s", res, sym, trimFloat4(rate.Output)))
				} else {
					lines = append(lines, fmt.Sprintf("%s：%s%s / 秒", res, sym, trimFloat4(rate.Output)))
				}
			}
		}
		if sameRate && len(resolutions) > 0 {
			if isUSD {
				lines = append(lines, "Reference video input is billed at the output rate (combined seconds)")
			} else {
				lines = append(lines, "参考视频输入与输出同价，按合计秒数结算")
			}
		}
		if pricing.MinReferenceSeconds > 0 {
			if isUSD {
				lines = append(lines, fmt.Sprintf("Reference video shorter than %ds is billed as %ds", pricing.MinReferenceSeconds, pricing.MinReferenceSeconds))
			} else {
				lines = append(lines, fmt.Sprintf("参考视频不足 %d 秒按 %d 秒计费", pricing.MinReferenceSeconds, pricing.MinReferenceSeconds))
			}
		}
	case "kling_v4_seconds":
		for _, res := range resolutions {
			rate := pricing.Rates[res]
			if isUSD {
				line := fmt.Sprintf("%s: no video input %s%s/s", res, sym, trimFloat4(rate.Output))
				if rate.Input > 0 {
					line += fmt.Sprintf(", with video input %s%s/s (billed as max(out×2, in+out))", sym, trimFloat4(rate.Input))
				}
				if rate.HDR > 0 {
					line += fmt.Sprintf(", HDR +%s%s/s", sym, trimFloat4(rate.HDR))
				}
				lines = append(lines, line)
			} else {
				line := fmt.Sprintf("%s：无视频输入 %s%s / 秒", res, sym, trimFloat4(rate.Output))
				if rate.Input > 0 {
					line += fmt.Sprintf("，含视频输入 %s%s / 秒（按 max(输出×2, 输入+输出)）", sym, trimFloat4(rate.Input))
				}
				if rate.HDR > 0 {
					line += fmt.Sprintf("，HDR +%s%s / 秒", sym, trimFloat4(rate.HDR))
				}
				lines = append(lines, line)
			}
		}
	case "tokens":
		for _, res := range resolutions {
			rate := pricing.Rates[res]
			if isUSD {
				lines = append(lines, fmt.Sprintf("%s: no video input %s%s, with video input %s%s per 1M video tokens", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Input)))
			} else {
				lines = append(lines, fmt.Sprintf("%s：无视频输入 %s%s，含视频输入 %s%s / 百万视频 Token", res, sym, trimFloat4(rate.Output), sym, trimFloat4(rate.Input)))
			}
		}
	}
	return lines
}

func formatPixVerseV7PricingDisplayLines(pricing ratio_setting.VideoPricing) []string {
	return formatPixVerseV7PricingDisplayLinesForCurrency(pricing, "CNY")
}

func formatPixVerseV7PricingDisplayLinesForCurrency(pricing ratio_setting.VideoPricing, currency string) []string {
	isUSD := strings.EqualFold(strings.TrimSpace(currency), "USD")
	sym := currencySymbol(currency)
	resolutions := sortedVideoPricingResolutions(pricing.Rates)
	lines := make([]string, 0, len(resolutions))
	for _, res := range resolutions {
		rate := pricing.Rates[res]
		if isUSD {
			line := fmt.Sprintf("%s: %s%s/s", res, sym, trimFloat4(rate.Output))
			if rate.Input > 0 && math.Abs(rate.Input-rate.Output) > 1e-9 {
				line += fmt.Sprintf("; reference video input %s%s/s", sym, trimFloat4(rate.Input))
			}
			lines = append(lines, line)
		} else {
			line := fmt.Sprintf("%s：%s%s / 秒", res, sym, trimFloat4(rate.Output))
			if rate.Input > 0 && math.Abs(rate.Input-rate.Output) > 1e-9 {
				line += fmt.Sprintf("；参考视频输入 %s%s / 秒", sym, trimFloat4(rate.Input))
			}
			lines = append(lines, line)
		}
	}
	return lines
}

func sortedVideoPricingResolutions(rates map[string]ratio_setting.VideoRate) []string {
	keys := make([]string, 0, len(rates))
	for res := range rates {
		keys = append(keys, res)
	}
	sort.Slice(keys, func(i, j int) bool {
		ri, oki := videoResolutionDisplayOrder[strings.ToLower(strings.TrimSpace(keys[i]))]
		rj, okj := videoResolutionDisplayOrder[strings.ToLower(strings.TrimSpace(keys[j]))]
		if oki && okj && ri != rj {
			return ri < rj
		}
		if oki != okj {
			return oki
		}
		return keys[i] < keys[j]
	})
	return keys
}

func trimFloat4(v float64) string {
	rounded := math.Round(v*10000) / 10000
	if rounded == 0 {
		rounded = 0
	}
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", rounded), "0"), ".")
}
