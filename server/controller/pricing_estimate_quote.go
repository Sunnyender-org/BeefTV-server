package controller

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

type pricingQuoteTable struct {
	Mode                string
	Kind                string
	Unit                string
	PerRequest          *float64
	PerSecond           map[string]float64
	VideoInputPerSecond map[string]float64
	HDRPerSecond        map[string]float64
	ReferenceImage      *float64
	FreeReferenceImages int
	Image               *pricingImageTable
	VideoSeconds        []pricingVideoSecondRate
	VideoTokens         []pricingVideoTokenRate
	InputPerMillion     *float64
	Invoice             *pricingInvoice
	ReferenceInvoice    *ratio_setting.FalReferencePricing
	VideoMode           string
	MinReferenceSeconds int
}

type pricingImageTable struct {
	Output              map[string]map[string]float64
	Reference           *float64
	FreeReferenceImages *int
	LowTierMaxPixels    int64
	TierMode            string
	DefaultQuality      string
	DefaultSize         string
	AutoQuality         string
}

type pricingVideoSecondRate struct {
	Resolution string
	Output     float64
	Input      float64
}

type pricingVideoTokenRate struct {
	Resolution string
	Output     float64
	Input      float64
}

type pricingInvoice struct {
	Reservation float64
}

func pricingTableFromEnterpriseRow(row enterpriseModelPrice) (*pricingQuoteTable, bool) {
	mode := strings.TrimSpace(row.Mode)
	if mode != "per_request" && mode != "video_tokens" && mode != "tokens" {
		return nil, false
	}
	if !pricingValidPrice(row.PerRequest) || !pricingValidPrice(row.ReferenceImageCNY) || !pricingValidPrice(row.Input) || row.FreeReferenceImages < 0 {
		return nil, false
	}
	perSecond, ok := normalizeResolutionPrices(row.PerSecond)
	if !ok {
		return nil, false
	}
	videoInputPerSecond, ok := normalizeResolutionPrices(row.VideoInputPerSecond)
	if !ok {
		return nil, false
	}
	hdrPerSecond, ok := normalizeResolutionPrices(row.HDRPerSecond)
	if !ok {
		return nil, false
	}

	videoSeconds := make([]pricingVideoSecondRate, 0, len(row.VideoOfficial))
	for _, fact := range row.VideoOfficial {
		res := normalizeVideoResolution(fact.Resolution)
		if res == "" || fact.OutputPerSecondCNY == nil || !pricingPositive(*fact.OutputPerSecondCNY) {
			continue
		}
		inputRate := 0.0
		if fact.InputPerSecondCNY != nil {
			if !pricingFinite(*fact.InputPerSecondCNY) || *fact.InputPerSecondCNY < 0 {
				return nil, false
			}
			inputRate = *fact.InputPerSecondCNY
		}
		videoSeconds = append(videoSeconds, pricingVideoSecondRate{
			Resolution: res,
			Output:     *fact.OutputPerSecondCNY,
			Input:      inputRate,
		})
	}

	videoTokens := make([]pricingVideoTokenRate, 0, len(row.VideoTokenRates))
	for _, rate := range row.VideoTokenRates {
		res := normalizeVideoResolution(rate.Resolution)
		if res == "" || !pricingPositive(rate.OutputCNY) || !pricingFinite(rate.InputCNY) || rate.InputCNY < 0 {
			return nil, false
		}
		videoTokens = append(videoTokens, pricingVideoTokenRate{
			Resolution: res,
			Output:     rate.OutputCNY,
			Input:      rate.InputCNY,
		})
	}

	var image *pricingImageTable
	if row.ImagePriceTable != nil {
		normalized, valid := normalizePricingImageTable(row.ImagePriceTable)
		if !valid {
			return nil, false
		}
		image = normalized
	}

	var invoice *pricingInvoice
	if row.InvoiceBilling != nil {
		if row.InvoiceBilling.ReservationCNY == nil || !pricingPositive(*row.InvoiceBilling.ReservationCNY) {
			return nil, false
		}
		invoice = &pricingInvoice{Reservation: *row.InvoiceBilling.ReservationCNY}
	} else if row.ReserveCNY != nil {
		if !pricingPositive(*row.ReserveCNY) {
			return nil, false
		}
		invoice = &pricingInvoice{Reservation: *row.ReserveCNY}
	}

	var refInvoice *ratio_setting.FalReferencePricing
	if row.ReferenceInvoice != nil {
		if !pricingPositive(row.ReferenceInvoice.USDCNY) || !pricingPositive(row.ReferenceInvoice.ReserveUSD) {
			return nil, false
		}
		copied := *row.ReferenceInvoice
		refInvoice = &copied
	}

	if row.PerRequest == nil && len(perSecond) == 0 && len(videoSeconds) == 0 && len(videoTokens) == 0 &&
		image == nil && row.Input == nil && invoice == nil {
		return nil, false
	}

	return &pricingQuoteTable{
		Mode:                mode,
		Kind:                strings.TrimSpace(row.DisplayKind),
		Unit:                strings.ToLower(strings.TrimSpace(row.Unit)),
		PerRequest:          row.PerRequest,
		PerSecond:           perSecond,
		VideoInputPerSecond: videoInputPerSecond,
		HDRPerSecond:        hdrPerSecond,
		ReferenceImage:      row.ReferenceImageCNY,
		FreeReferenceImages: row.FreeReferenceImages,
		Image:               image,
		VideoSeconds:        videoSeconds,
		VideoTokens:         videoTokens,
		InputPerMillion:     row.Input,
		Invoice:             invoice,
		ReferenceInvoice:    refInvoice,
		VideoMode:           strings.ToLower(strings.TrimSpace(row.videoPricingMode)),
		MinReferenceSeconds: row.minReferenceSeconds,
	}, true
}

func normalizePricingImageTable(src *types.ImagePriceTable) (*pricingImageTable, bool) {
	if !pricingValidPrice(src.Reference) || (src.FreeReferenceImages != nil && *src.FreeReferenceImages < 0) || src.LowTierMaxPixels < 0 {
		return nil, false
	}
	output := map[string]map[string]float64{}
	for quality, tiers := range src.Output {
		quality = strings.ToLower(strings.TrimSpace(quality))
		if quality == "" {
			return nil, false
		}
		prices := map[string]float64{}
		for tier, price := range tiers {
			tier = strings.ToUpper(strings.TrimSpace(tier))
			if tier == "" || !pricingPositive(price) {
				return nil, false
			}
			prices[tier] = price
		}
		if len(prices) > 0 {
			output[quality] = prices
		}
	}
	if len(output) == 0 {
		return nil, false
	}
	return &pricingImageTable{
		Output:              output,
		Reference:           src.Reference,
		FreeReferenceImages: src.FreeReferenceImages,
		LowTierMaxPixels:    src.LowTierMaxPixels,
		TierMode:            strings.ToLower(strings.TrimSpace(src.TierMode)),
		DefaultQuality:      strings.ToLower(strings.TrimSpace(src.DefaultQuality)),
		DefaultSize:         strings.TrimSpace(src.DefaultSize),
		AutoQuality:         strings.ToLower(strings.TrimSpace(src.AutoQuality)),
	}, true
}

func normalizeResolutionPrices(values map[string]float64) (map[string]float64, bool) {
	if len(values) == 0 {
		return nil, true
	}
	result := make(map[string]float64, len(values))
	for resolution, price := range values {
		key := normalizeVideoResolution(resolution)
		if key == "" || !pricingFinite(price) || price < 0 {
			return nil, false
		}
		result[key] = price
	}
	return result, true
}

func quotePricingTarget(table *pricingQuoteTable, target PricingEstimateTarget) PricingEstimateItem {
	if table == nil {
		return pricingUnknown("暂无价格")
	}
	count := max(target.Count, 1)
	if table.Invoice != nil {
		reserve := pricingRound(table.Invoice.Reservation * float64(count))
		if !pricingFinite(reserve) {
			return pricingUnknown("参数超出范围，暂无价格")
		}
		return pricingReserved(reserve, fmt.Sprintf("先扣 %s，账单核对后按实际结算", pricingTotal(reserve)))
	}
	if table.Unit == "minute" && table.PerRequest != nil && *table.PerRequest > 0 {
		return quotePricingPerMinute(table, target, count)
	}
	switch target.Kind {
	case "image":
		return quotePricingImage(table, target, count)
	case "video":
		return quotePricingVideo(table, target, count)
	case "audio":
		return quotePricingAudio(table, target, count)
	}
	return pricingUnknown("暂无价格")
}

func summarizePricingEstimates(items []PricingEstimateItem) PricingEstimateSummary {
	var summary PricingEstimateSummary
	variableCount := 0
	for _, item := range items {
		if item.Amount == nil {
			summary.Unknown++
			if item.Variable {
				variableCount++
			}
			continue
		}
		summary.Priced++
		summary.Amount += *item.Amount
		summary.Approx = summary.Approx || item.Approx
	}
	summary.Amount = pricingRound(summary.Amount)
	label := ""
	if summary.Approx {
		label = "约 "
	}
	trulyUnknown := summary.Unknown - variableCount
	switch {
	case summary.Priced == 0 && variableCount > 0 && trulyUnknown == 0:
		summary.Text = "预计费用：按实际用量结算（详见各项单价说明）"
	case summary.Priced == 0 && variableCount > 0:
		summary.Text = fmt.Sprintf("预计费用：%d 项按实际用量结算，另有 %d 项暂无价格", variableCount, trulyUnknown)
	case summary.Priced == 0:
		summary.Text = "预计费用：暂无价格，按所选渠道实际计费"
	case summary.Unknown == 0:
		summary.Text = "预计费用：" + label + pricingTotal(summary.Amount)
	case trulyUnknown == 0:
		summary.Text = fmt.Sprintf("预计费用：已知部分%s%s，另有 %d 项按实际用量结算", label, pricingTotal(summary.Amount), summary.Unknown)
	case variableCount > 0:
		summary.Text = fmt.Sprintf("预计费用：已知部分%s%s，另有 %d 项按实际用量结算、%d 项暂无价格", label, pricingTotal(summary.Amount), variableCount, trulyUnknown)
	default:
		summary.Text = fmt.Sprintf("预计费用：已知部分%s%s，另有 %d 项暂无价格", label, pricingTotal(summary.Amount), summary.Unknown)
	}
	return summary
}

func quotePricingImage(table *pricingQuoteTable, target PricingEstimateTarget, count int) PricingEstimateItem {
	if strings.TrimSpace(target.Model) == constant.MidjourneyV82Model {
		mjCount := target.Count
		if mjCount == 0 {
			mjCount = 4
		}
		if mjCount < 0 || mjCount%4 != 0 {
			return pricingUnknown("Midjourney 每次固定生成 4 张，请按 4 的倍数估算")
		}
		selection, err := dto.NormalizeMidjourneyV82("estimate", target.Size, target.Quality)
		if err != nil {
			return pricingUnknown("不支持的分辨率或质量参数")
		}
		if image := table.Image; image != nil {
			price, ok := image.Output["standard"][selection.Tier]
			if !ok {
				return pricingUnknown(selection.Tier + " 暂无价格")
			}
			basis := fmt.Sprintf("%s %s/张 × %d 张", selection.Tier, pricingYuan(price), mjCount)
			return pricingKnown(price*float64(mjCount), false, basis)
		}
		if selection.Tier == "2K" {
			return pricingUnknown("2K 暂无价格")
		}
		if table.PerRequest != nil && *table.PerRequest > 0 {
			return pricingKnown(*table.PerRequest*float64(mjCount), false, fmt.Sprintf("%s/张 × %d 张", pricingYuan(*table.PerRequest), mjCount))
		}
		return pricingUnknown("暂无价格")
	}
	if image := table.Image; image != nil {
		seedream := pricingImageIsSeedream(image)
		tier := pricingImageTier(image, target.Model, target.Size, target.Quality, seedream)
		freeRefs := 0
		if image.FreeReferenceImages != nil {
			freeRefs = *image.FreeReferenceImages
		} else if seedream {
			freeRefs = 1
		}
		refs := max(target.ReferenceImages-freeRefs, 0)
		refPrice := 0.0
		if image.Reference != nil {
			refPrice = *image.Reference
		}
		if target.Layers {
			if price, ok := image.Output["layers"][tier]; ok {
				basis := fmt.Sprintf("图层拆分按实际拆出的图层数计费，每层 %s", pricingYuan(price))
				if refs > 0 && refPrice > 0 {
					basis += fmt.Sprintf(" + 参考图 %d 张 × %s", refs, pricingYuan(refPrice))
				}
				return pricingVariableUnknown("每层 "+pricingYuan(price), basis)
			}
			return pricingUnknown("图层拆分暂无价格")
		}
		quality := pricingImageQuality(image, target.Quality)
		price, ok := image.Output[quality][tier]
		if !ok {
			return pricingUnknown(strings.TrimSpace(tier+" "+pricingQualityLabel(quality)) + " 暂无价格")
		}
		outputCount := count
		isNanoBanana3SVG := constant.IsNanoBanana3Model(target.Model) && strings.EqualFold(strings.TrimSpace(target.OutputFormat), "svg")
		if isNanoBanana3SVG {
			outputCount = count * 2
		}
		basis := fmt.Sprintf("%s %s/张 × %d 张", strings.TrimSpace(tier+" "+pricingQualityLabel(quality)), pricingYuan(price), outputCount)
		if isNanoBanana3SVG {
			basis += "（分层 SVG 含预览图）"
		}
		if refs > 0 && refPrice > 0 {
			basis += fmt.Sprintf(" + 参考图 %d 张 × %s", refs, pricingYuan(refPrice))
		}
		return pricingKnown(price*float64(outputCount)+refPrice*float64(refs), false, basis)
	}
	if table.PerRequest != nil && *table.PerRequest > 0 {
		return pricingKnown(*table.PerRequest*float64(count), false, fmt.Sprintf("%s/张 × %d 张", pricingYuan(*table.PerRequest), count))
	}
	return pricingUnknown("暂无价格")
}

func pricingVideoSeconds(target PricingEstimateTarget) (float64, bool) {
	if target.Seconds > 0 {
		return target.Seconds, false
	}
	if target.SourceDurationSeconds > 0 {
		return target.SourceDurationSeconds, true
	}
	return 0, false
}

func quotePricingVideo(table *pricingQuoteTable, target PricingEstimateTarget, count int) PricingEstimateItem {
	isHDR := strings.EqualFold(strings.TrimSpace(target.DynamicRange), "hdr")
	if table.Unit == "second" && table.PerRequest != nil && *table.PerRequest > 0 {
		if isHDR {
			return pricingUnknown("当前模型不支持 HDR")
		}
		rate := *table.PerRequest
		isDepth := ratio_setting.IsSelfHostedVideoDepthModel(target.Model)
		seconds, fromSource := pricingVideoSeconds(target)
		if !(seconds > 0) {
			if isDepth {
				return pricingVariableUnknown("按秒结算", fmt.Sprintf("按输入视频时长结算（%s/秒，单次最低 %s，最长 %d 秒）", pricingYuan(rate), pricingYuan(ratio_setting.VideoDepthMinChargeCNY), int(ratio_setting.VideoDepthMaxSeconds)))
			}
			return pricingVariableUnknown("按秒结算", fmt.Sprintf("按输入视频时长结算（%s/秒）", pricingYuan(rate)))
		}
		if isDepth && seconds > ratio_setting.VideoDepthMaxSeconds+ratio_setting.VideoDepthMaxDurationTolerance {
			return pricingUnknown(fmt.Sprintf("视频最长支持 %d 秒", int(ratio_setting.VideoDepthMaxSeconds)))
		}
		unitAmount := pricingRound(rate * seconds)
		basis := fmt.Sprintf("%s/秒 × %s 秒", pricingYuan(rate), pricingNumber(seconds))
		if fromSource {
			basis += "（生成时长随原视频估算）"
		}
		if isDepth && unitAmount < ratio_setting.VideoDepthMinChargeCNY {
			unitAmount = ratio_setting.VideoDepthMinChargeCNY
			basis += fmt.Sprintf("（最低 %s）", pricingYuan(ratio_setting.VideoDepthMinChargeCNY))
		}
		return pricingKnown(unitAmount*float64(count), fromSource, pricingWithCount(basis, count))
	}
	resolution := normalizeVideoResolution(target.Resolution)
	if resolution == "" {
		return pricingUnknown("分辨率未定，暂无价格")
	}
	if rate, ok := table.PerSecond[resolution]; ok {
		hdrSurcharge := 0.0
		if isHDR {
			hdrSurcharge = table.HDRPerSecond[resolution]
			if hdrSurcharge <= 0 {
				return pricingUnknown(resolution + " 不支持 HDR")
			}
		}
		seconds, fromSource := pricingVideoSeconds(target)
		if !(seconds > 0) {
			return pricingVariableUnknown("按量结算", "时长由模型决定，按实际时长结算")
		}
		effectiveRate := rate + hdrSurcharge
		resLabel := resolution
		if isHDR {
			resLabel = resolution + " HDR"
		}
		approximate := fromSource
		outputCost := effectiveRate * seconds
		refCost := 0.0
		refBasis := ""
		if target.ReferenceVideos > 0 {
			input, declared := table.VideoInputPerSecond[resolution]
			if table.VideoMode == "combined_seconds" && (!declared || input <= 0) {
				input, declared = rate, true
			}
			if !declared || input > 0 {
				if !declared || target.ReferenceVideoSeconds <= 0 {
					if declared && input > 0 && math.Abs(input-effectiveRate) > 1e-9 {
						return pricingVariableUnknown("按量结算", fmt.Sprintf("含参考视频，按生成（%s %s/秒）和参考视频（%s/秒）的实际秒数结算", resLabel, pricingYuan(effectiveRate), pricingYuan(input)))
					}
					return pricingVariableUnknown("按量结算", fmt.Sprintf("含参考视频，按生成和参考视频的实际秒数结算（%s %s/秒）", resLabel, pricingYuan(effectiveRate)))
				}
				refSeconds := target.ReferenceVideoSeconds
				approximate = true
				switch table.VideoMode {
				case "combined_seconds":
					billedRef := refSeconds
					if table.MinReferenceSeconds > 0 && billedRef < float64(table.MinReferenceSeconds) {
						billedRef = float64(table.MinReferenceSeconds)
					}
					outputCost = input*seconds + hdrSurcharge*seconds
					refCost = input * billedRef
					refBasis = fmt.Sprintf("%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）", resLabel, pricingYuan(input), pricingNumber(pricingRound(seconds+billedRef)), pricingNumber(seconds), pricingNumber(billedRef))
					if hdrSurcharge > 0 {
						refBasis += fmt.Sprintf(" + HDR %s/秒 × %s 秒", pricingYuan(hdrSurcharge), pricingNumber(seconds))
					}
				case "kling_v4_seconds":
					totalSeconds := math.Max(seconds*2, seconds+refSeconds)
					outputCost = input*totalSeconds + hdrSurcharge*seconds
					refCost = 0
					refBasis = fmt.Sprintf("%s 含视频输入 %s/秒：max(生成 %s 秒 × 2, 生成 %s 秒 + 参考视频 %s 秒) = %s 秒",
						resLabel, pricingYuan(input), pricingNumber(seconds), pricingNumber(seconds), pricingNumber(refSeconds), pricingNumber(totalSeconds))
					if hdrSurcharge > 0 {
						refBasis += fmt.Sprintf(" + HDR %s/秒 × %s 秒", pricingYuan(hdrSurcharge), pricingNumber(seconds))
					}
				default:
					refCost = input * refSeconds
					if math.Abs(input-effectiveRate) <= 1e-9 {
						refBasis = fmt.Sprintf("%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）",
							resLabel, pricingYuan(effectiveRate), pricingNumber(pricingRound(seconds+refSeconds)), pricingNumber(seconds), pricingNumber(refSeconds))
					} else {
						refBasis = fmt.Sprintf("%s 生成 %s/秒 × %s 秒 + 参考视频 %s 秒 × %s/秒",
							resLabel, pricingYuan(effectiveRate), pricingNumber(seconds), pricingNumber(refSeconds), pricingYuan(input))
					}
				}
			}
		}
		if invoice := table.ReferenceInvoice; invoice != nil && (target.ReferenceImages > 0 || target.ReferenceVideos > 0) {
			reserve := pricingRound(invoice.ReserveUSD * invoice.USDCNY * 1.5 * float64(count))
			if !pricingFinite(reserve) {
				return pricingUnknown("参数超出范围，暂无价格")
			}
			return pricingReserved(reserve, fmt.Sprintf("参考生成先扣 %s，出账后按实际美元账单 × %s × 1.5 结算", pricingTotal(reserve), pricingNumber(invoice.USDCNY)))
		}
		paid, refPrice := 0, 0.0
		if table.ReferenceImage != nil && *table.ReferenceImage > 0 {
			paid, refPrice = max(target.ReferenceImages-table.FreeReferenceImages, 0), *table.ReferenceImage
		}
		basis := fmt.Sprintf("%s %s/秒 × %s 秒", resLabel, pricingYuan(effectiveRate), pricingNumber(seconds))
		if refBasis != "" {
			basis = refBasis
		}
		if fromSource {
			basis += "（生成时长随原视频估算）"
		}
		if paid > 0 {
			basis += fmt.Sprintf(" + 参考图 %d 张 × %s", paid, pricingYuan(refPrice))
		}
		return pricingKnown((outputCost+refCost+refPrice*float64(paid))*float64(count), approximate, pricingWithCount(basis, count))
	}
	if isHDR {
		return pricingUnknown(resolution + " 不支持 HDR")
	}
	seconds, fromSource := pricingVideoSeconds(target)
	if !(seconds > 0) {
		return pricingVariableUnknown("按量结算", "时长由模型决定，按实际时长结算")
	}
	tokens := pricingTokenRate(table, resolution)
	if target.ReferenceVideos > 0 {
		if target.ReferenceVideoSeconds > 0 {
			if rate := pricingSecondRate(table, resolution); rate != nil && rate.Input > 0 {
				// Upstream Ark/BytePlus Seedance enforces an anti-arbitrage minimum token floor
				// (~output * 5/3) on short reference videos so total cost never undercuts
				// no-reference generation; match that floor in pre-submit estimates.
				unitCost := rate.Input * (seconds + target.ReferenceVideoSeconds)
				floored := false
				if rate.Output > 0 {
					if noRef := rate.Output * seconds; noRef > unitCost {
						unitCost = noRef
						floored = true
					}
				}
				basis := pricingWithCount(fmt.Sprintf("%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）",
					resolution, pricingYuan(rate.Input),
					pricingNumber(pricingRound(seconds+target.ReferenceVideoSeconds)),
					pricingNumber(seconds), pricingNumber(target.ReferenceVideoSeconds)), count) + "，按 Token 折算"
				if floored {
					basis += "（不低于无参考视频保底）"
				}
				if fromSource {
					basis += "（生成时长随原视频估算）"
				}
				return pricingKnown(unitCost*float64(count), true, basis)
			}
		}
		if tokens != nil {
			return pricingVariableUnknown("按量结算", fmt.Sprintf("含参考视频，生成与参考视频合并按实际视频 Token 结算（%s %s/百万 Token）；参考视频较短时按最低时长保底，总价不低于无参考视频", resolution, pricingYuan(tokens.Input)))
		}
		return pricingVariableUnknown("按量结算", "含参考视频，生成与参考视频合并按实际视频 Token 结算；参考视频较短时按最低时长保底，总价不低于无参考视频")
	}
	if rate := pricingSecondRate(table, resolution); rate != nil {
		basis := pricingWithCount(fmt.Sprintf("%s %s/秒 × %s 秒", resolution, pricingYuan(rate.Output), pricingNumber(seconds)), count) + "，按 Token 折算"
		if fromSource {
			basis += "（生成时长随原视频估算）"
		}
		return pricingKnown(rate.Output*seconds*float64(count), true, basis)
	}
	if tokens != nil {
		return pricingVariableUnknown("按量结算", fmt.Sprintf("%s 按实际视频 Token 结算（%s/百万 Token）", resolution, pricingYuan(tokens.Output)))
	}
	return pricingUnknown(resolution + " 暂无价格")
}

func quotePricingAudio(table *pricingQuoteTable, target PricingEstimateTarget, count int) PricingEstimateItem {
	if table.Mode == "tokens" && table.InputPerMillion != nil && *table.InputPerMillion > 0 {
		per := *table.InputPerMillion
		if table.Unit == "audio_tokens" {
			item := pricingVariableUnknown(
				fmt.Sprintf("%s/百万 Token", pricingYuan(per)),
				fmt.Sprintf("按实际音频 Token 结算（%s/百万 Token）", pricingYuan(per)),
			)
			if strings.EqualFold(strings.TrimSpace(target.Model), ratio_setting.MurekaMusicV95Model) {
				reserve := pricingRound((per / 1e6) * ratio_setting.MurekaMusicV95ReserveTokens * float64(count))
				if pricingFinite(reserve) && reserve > 0 {
					item.Reserve = &reserve
					item.Label = fmt.Sprintf("先扣 %s · 多退", pricingTotal(reserve))
					reserveNote := fmt.Sprintf(
						"提交时先扣 %s（需余额 ≥ %s），完成后按实际用量自动退差（按 %s/百万音频 Token）",
						pricingTotal(reserve),
						pricingTotal(reserve),
						pricingYuan(per),
					)
					item.Basis = reserveNote
					item.Text = reserveNote
				}
			}
			return item
		}
		isMiniMaxSpeech := strings.HasPrefix(strings.ToLower(strings.TrimSpace(target.Model)), "minimax-speech")
		billedChars := target.Characters
		if isMiniMaxSpeech && target.WeightedCharacters > billedChars {
			billedChars = target.WeightedCharacters
		}
		if billedChars <= 0 {
			return pricingUnknown("台词为空，暂无价格")
		}
		if isMiniMaxSpeech && target.WeightedCharacters > target.Characters {
			basis := pricingWithCount(fmt.Sprintf("%d 计费字符（中文按 2 字符计）× %s/百万字符", billedChars, pricingYuan(per)), count)
			return pricingKnown(per/1e6*float64(billedChars)*float64(count), true, basis)
		}
		basis := pricingWithCount(fmt.Sprintf("%d 字 × %s/百万字", billedChars, pricingYuan(per)), count)
		return pricingKnown(per/1e6*float64(billedChars)*float64(count), true, basis)
	}
	if table.PerRequest != nil && *table.PerRequest > 0 {
		return pricingKnown(*table.PerRequest*float64(count), false, fmt.Sprintf("%s/次 × %d 次", pricingYuan(*table.PerRequest), count))
	}
	return pricingUnknown("暂无价格")
}

func quotePricingPerMinute(table *pricingQuoteTable, target PricingEstimateTarget, count int) PricingEstimateItem {
	rate := *table.PerRequest
	modelName := strings.TrimSpace(target.Model)
	spec, isSeedAudio := ratio_setting.SeedAudioForModel(modelName)
	attachSeedAudioReserve := func(item PricingEstimateItem) PricingEstimateItem {
		if !isSeedAudio {
			return item
		}
		reservePerCall, err := ratio_setting.EstimateSeedAudioReserveCNYForInput(spec.ID, rate, ratio_setting.SeedAudioReserveInput{
			MediaDurationSeconds: target.Seconds,
		})
		if err != nil || reservePerCall <= 0 {
			return item
		}
		reserve := pricingRound(reservePerCall * float64(count))
		if !pricingFinite(reserve) || reserve <= 0 {
			return item
		}
		item.Reserve = &reserve
		reserveNote := fmt.Sprintf("提交时预冻结上限 %s（按实际时长结算，多退少不补）", pricingTotal(reserve))
		if item.Basis != "" {
			item.Basis += "；" + reserveNote
		}
		if item.Text != "" {
			item.Text += "；" + reserveNote
		}
		return item
	}
	if isSeedAudio && spec.ID == ratio_setting.SeedAudio15StemSeparation {
		label := fmt.Sprintf("%s/分钟", pricingTotal(rate))
		if target.Seconds > 0 {
			perTrack := pricingRound(rate * (target.Seconds / 60.0))
			if !pricingFinite(perTrack) {
				return pricingUnknown("参数超出范围，暂无价格")
			}
			reason := fmt.Sprintf("按实际输出全部分轨总时长结算（%s/分钟；当前素材 %s 秒，每条音轨约 %s）", pricingYuan(rate), pricingNumber(pricingRound(target.Seconds)), pricingTotal(perTrack))
			return attachSeedAudioReserve(pricingVariableUnknown(label, reason))
		}
		return attachSeedAudioReserve(pricingVariableUnknown(label, fmt.Sprintf("按实际输出全部分轨总时长结算（%s/分钟）", pricingYuan(rate))))
	}
	if target.Seconds > 0 {
		amount := rate * (target.Seconds / 60.0) * float64(count)
		basis := pricingWithCount(fmt.Sprintf("%s/分钟 × %s 秒，按实际输出时长结算", pricingYuan(rate), pricingNumber(pricingRound(target.Seconds))), count)
		return attachSeedAudioReserve(pricingKnown(amount, true, basis))
	}
	label := fmt.Sprintf("%s/分钟", pricingTotal(rate))
	return attachSeedAudioReserve(pricingVariableUnknown(label, fmt.Sprintf("按实际输出时长结算（%s/分钟）", pricingYuan(rate))))
}

func pricingImageQuality(image *pricingImageTable, quality string) string {
	quality = strings.ToLower(strings.TrimSpace(quality))
	if quality == "" || quality == "auto" || quality == "any" {
		if image.AutoQuality != "" {
			return image.AutoQuality
		}
		quality = image.DefaultQuality
	}
	if image.Output[quality] == nil && len(image.Output) == 1 {
		for only := range image.Output {
			return only
		}
	}
	return quality
}

func pricingImageIsSeedream(image *pricingImageTable) bool {
	if image == nil {
		return false
	}
	if image.TierMode == "seedream" {
		return true
	}
	if image.TierMode != "" {
		return false
	}
	standard := image.Output["standard"]
	if standard == nil || standard["4K"] > 0 || standard["8K"] > 0 {
		return false
	}
	return image.Output["layers"] != nil || image.LowTierMaxPixels > 0 || (strings.EqualFold(image.DefaultSize, "2K") && standard["1K"] > 0 && standard["2K"] > 0)
}

func pricingImageTier(image *pricingImageTable, modelName, rawSize, rawQuality string, seedream bool) string {
	trimmedModel := strings.TrimSpace(modelName)
	if constant.IsNanoBanana3Model(trimmedModel) {
		return dto.NanoBanana3TierForRequest(rawSize, rawQuality)
	}
	if image.TierMode == "area_1k_2k" {
		return dto.AliAsyncImageTierForRequest(rawSize, rawQuality)
	}
	size := strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(rawSize, "×", "x")))
	if size == "" || size == "AUTO" {
		size = strings.ToUpper(image.DefaultSize)
	}
	width, height, pixels := pricingImagePixels(size)
	if seedream {
		lowTierMaxPixels := image.LowTierMaxPixels
		if lowTierMaxPixels <= 0 {
			lowTierMaxPixels = 2610000
		}
		switch {
		case size == "1K" || size == "1.5K":
			return "1K"
		case size == "2K" || size == "3K" || size == "4K":
			return "2K"
		case pixels && int64(width)*int64(height) <= lowTierMaxPixels:
			return "1K"
		case pixels:
			return "2K"
		}
		return ""
	}
	if constant.IsKlingLongImageModel(trimmedModel) {
		switch size {
		case "1K", "2K":
			return size
		}
		return ""
	}
	if constant.IsKlingV4ImageModel(trimmedModel) {
		switch {
		case size == "2K" || size == "4K" || size == "8K":
			return size
		case pixels && max(width, height) <= 3072 && int64(width)*int64(height) <= 4_800_000:
			return "2K"
		case pixels && max(width, height) <= 6144 && int64(width)*int64(height) <= 18_500_000:
			return "4K"
		case pixels:
			return "8K"
		}
		return ""
	}
	switch {
	case size == "1K" || size == "2K" || size == "4K" || size == "8K":
		return size
	case pixels && (dto.TencentImageFamily(trimmedModel) != "" || constant.TencentImageFallbackModel(trimmedModel) != ""):
		return dto.TencentImagePixelTier(width, height)
	case pixels && min(width, height) <= 1024:
		return "1K"
	case pixels && min(width, height) <= 2048:
		return "2K"
	case pixels:
		return "4K"
	}
	return ""
}

const maxPricingImageDimension = 1_000_000

func pricingImagePixels(size string) (int, int, bool) {
	parts := strings.Split(size, "X")
	if len(parts) != 2 {
		return 0, 0, false
	}
	width, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	height, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || width <= 0 || height <= 0 || width > maxPricingImageDimension || height > maxPricingImageDimension {
		return 0, 0, false
	}
	return width, height, true
}

func pricingQualityLabel(quality string) string {
	switch quality {
	case "low":
		return "低质量"
	case "medium":
		return "中质量"
	case "high":
		return "高质量"
	case "xhigh":
		return "超高质量"
	case "max":
		return "最高质量"
	case "webpage":
		return "网页设计"
	case "ecommerce_short":
		return "电商·短"
	case "ecommerce_medium":
		return "电商·中"
	case "ecommerce_long":
		return "电商·长"
	case "standard", "":
		return ""
	}
	return quality
}

func normalizeVideoResolution(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	if strings.Trim(value, "0123456789") == "" {
		return value + "p"
	}
	return value
}

func pricingSecondRate(table *pricingQuoteTable, resolution string) *pricingVideoSecondRate {
	for i := range table.VideoSeconds {
		if table.VideoSeconds[i].Resolution == resolution {
			return &table.VideoSeconds[i]
		}
	}
	return nil
}

func pricingTokenRate(table *pricingQuoteTable, resolution string) *pricingVideoTokenRate {
	for i := range table.VideoTokens {
		if table.VideoTokens[i].Resolution == resolution {
			return &table.VideoTokens[i]
		}
	}
	return nil
}

func pricingUnknown(reason string) PricingEstimateItem {
	return PricingEstimateItem{Basis: reason, Text: reason}
}

func pricingVariableUnknown(label, reason string) PricingEstimateItem {
	return PricingEstimateItem{Label: label, Variable: true, Basis: reason, Text: reason}
}

func pricingKnown(amount float64, approx bool, basis string) PricingEstimateItem {
	if !pricingFinite(amount) {
		return pricingUnknown("参数超出范围，暂无价格")
	}
	amount = pricingRound(amount)
	if !pricingFinite(amount) {
		return pricingUnknown("参数超出范围，暂无价格")
	}
	prefix := "预计 "
	if approx {
		prefix = "约 "
	}
	label := prefix + pricingTotal(amount)
	return PricingEstimateItem{
		Amount: &amount,
		Approx: approx,
		Label:  label,
		Basis:  basis,
		Text:   fmt.Sprintf("%s（%s）", label, basis),
	}
}

func pricingReserved(reserve float64, basis string) PricingEstimateItem {
	if !pricingFinite(reserve) {
		return pricingUnknown("参数超出范围，暂无价格")
	}
	return PricingEstimateItem{
		Reserve: &reserve,
		Label:   "先扣 " + pricingTotal(reserve),
		Basis:   basis,
		Text:    basis,
	}
}

func pricingWithCount(basis string, count int) string {
	if count <= 1 {
		return basis
	}
	return fmt.Sprintf("每个 %s，共 %d 个", basis, count)
}

func pricingRound(value float64) float64 {
	rounded := math.Round(value*10000) / 10000
	if rounded == 0 {
		return 0
	}
	return rounded
}

func pricingYuan(value float64) string {
	return "¥" + pricingNumber(pricingRound(value))
}

func pricingTotal(value float64) string {
	if value < 1 {
		return pricingYuan(value)
	}
	rounded := math.Round(value*100) / 100
	if rounded == 0 {
		rounded = 0
	}
	return "¥" + pricingNumber(rounded)
}

func pricingNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func pricingValidPrice(value *float64) bool {
	return value == nil || (pricingFinite(*value) && *value >= 0)
}

func pricingPositive(value float64) bool {
	return pricingFinite(value) && value > 0
}

func pricingFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
