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
	return quotePricingTargetForCurrency(table, target, false)
}

func quotePricingTargetForCurrency(table *pricingQuoteTable, target PricingEstimateTarget, usd bool) PricingEstimateItem {
	if table == nil {
		return pricingUnknown(ptext(usd, "暂无价格", "Pricing unavailable"))
	}
	count := max(target.Count, 1)
	if table.Invoice != nil {
		reserve := pricingRound(table.Invoice.Reservation * float64(count))
		if !pricingFinite(reserve) {
			return pricingUnknown(ptext(usd, "参数超出范围，暂无价格", "Parameters out of range; pricing unavailable"))
		}
		basis := fmt.Sprintf(ptext(usd, "先扣 %s，账单核对后按实际结算", "Reserve %s upfront, settled against actual invoice"), pricingTotalMoney(reserve, usd))
		return pricingReservedForCurrency(reserve, basis, usd)
	}
	if table.Unit == "minute" && table.PerRequest != nil && *table.PerRequest > 0 {
		return quotePricingPerMinuteForCurrency(table, target, count, usd)
	}
	switch target.Kind {
	case "image":
		return quotePricingImageForCurrency(table, target, count, usd)
	case "video":
		return quotePricingVideoForCurrency(table, target, count, usd)
	case "audio":
		return quotePricingAudioForCurrency(table, target, count, usd)
	}
	return pricingUnknown(ptext(usd, "暂无价格", "Pricing unavailable"))
}

func summarizePricingEstimates(items []PricingEstimateItem) PricingEstimateSummary {
	return summarizePricingEstimatesForCurrency(items, false)
}

func summarizePricingEstimatesForCurrency(items []PricingEstimateItem, usd bool) PricingEstimateSummary {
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
		label = ptext(usd, "约 ", "~")
	}
	trulyUnknown := summary.Unknown - variableCount
	switch {
	case summary.Priced == 0 && variableCount > 0 && trulyUnknown == 0:
		summary.Text = ptext(usd, "预计费用：按实际用量结算（详见各项单价说明）", "Est. cost: billed by actual usage (see item rates)")
	case summary.Priced == 0 && variableCount > 0:
		summary.Text = fmt.Sprintf(ptext(usd, "预计费用：%d 项按实际用量结算，另有 %d 项暂无价格", "Est. cost: %d billed by usage, %d unavailable"), variableCount, trulyUnknown)
	case summary.Priced == 0:
		summary.Text = ptext(usd, "预计费用：暂无价格，按所选渠道实际计费", "Est. cost: unavailable; billed by selected provider")
	case summary.Unknown == 0:
		summary.Text = ptext(usd, "预计费用：", "Est. cost: ") + label + pricingTotalMoney(summary.Amount, usd)
	case trulyUnknown == 0:
		summary.Text = fmt.Sprintf(ptext(usd, "预计费用：已知部分%s%s，另有 %d 项按实际用量结算", "Est. cost: %s%s known, plus %d billed by usage"), label, pricingTotalMoney(summary.Amount, usd), summary.Unknown)
	case variableCount > 0:
		summary.Text = fmt.Sprintf(ptext(usd, "预计费用：已知部分%s%s，另有 %d 项按实际用量结算、%d 项暂无价格", "Est. cost: %s%s known, plus %d billed by usage and %d unavailable"), label, pricingTotalMoney(summary.Amount, usd), variableCount, trulyUnknown)
	default:
		summary.Text = fmt.Sprintf(ptext(usd, "预计费用：已知部分%s%s，另有 %d 项暂无价格", "Est. cost: %s%s known, plus %d unavailable"), label, pricingTotalMoney(summary.Amount, usd), summary.Unknown)
	}
	return summary
}

func quotePricingImageForCurrency(table *pricingQuoteTable, target PricingEstimateTarget, count int, usd bool) PricingEstimateItem {
	if strings.TrimSpace(target.Model) == constant.MidjourneyV82Model {
		mjCount := target.Count
		if mjCount == 0 {
			mjCount = 4
		}
		if mjCount < 0 || mjCount%4 != 0 {
			return pricingUnknown(ptext(usd, "Midjourney 每次固定生成 4 张，请按 4 的倍数估算", "Midjourney generates 4 images per run; estimate in multiples of 4"))
		}
		selection, err := dto.NormalizeMidjourneyV82("estimate", target.Size, target.Quality)
		if err != nil {
			return pricingUnknown(ptext(usd, "不支持的分辨率或质量参数", "Unsupported resolution or quality"))
		}
		if image := table.Image; image != nil {
			price, ok := image.Output["standard"][selection.Tier]
			if !ok {
				return pricingUnknown(selection.Tier + ptext(usd, " 暂无价格", " pricing unavailable"))
			}
			basis := fmt.Sprintf(ptext(usd, "%s %s/张 × %d 张", "%s %s/img × %d"), selection.Tier, pricingMoney(price, usd), mjCount)
			return pricingKnownForCurrency(price*float64(mjCount), false, basis, usd)
		}
		if selection.Tier == "2K" {
			return pricingUnknown(ptext(usd, "2K 暂无价格", "2K pricing unavailable"))
		}
		if table.PerRequest != nil && *table.PerRequest > 0 {
			return pricingKnownForCurrency(*table.PerRequest*float64(mjCount), false, fmt.Sprintf(ptext(usd, "%s/张 × %d 张", "%s/img × %d"), pricingMoney(*table.PerRequest, usd), mjCount), usd)
		}
		return pricingUnknown(ptext(usd, "暂无价格", "Pricing unavailable"))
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
				basis := fmt.Sprintf(ptext(usd, "图层拆分按实际拆出的图层数计费，每层 %s", "Layer split billed per output layer at %s/layer"), pricingMoney(price, usd))
				if refs > 0 && refPrice > 0 {
					basis += fmt.Sprintf(ptext(usd, " + 参考图 %d 张 × %s", " + %d ref img × %s"), refs, pricingMoney(refPrice, usd))
				}
				return pricingVariableUnknown(fmt.Sprintf(ptext(usd, "每层 %s", "%s/layer"), pricingMoney(price, usd)), basis)
			}
			return pricingUnknown(ptext(usd, "图层拆分暂无价格", "Layer split pricing unavailable"))
		}
		quality := pricingImageQuality(image, target.Quality)
		price, ok := image.Output[quality][tier]
		if !ok {
			return pricingUnknown(strings.TrimSpace(tier+" "+pricingQualityLabelForCurrency(quality, usd)) + ptext(usd, " 暂无价格", " pricing unavailable"))
		}
		outputCount := count
		isNanoBanana3SVG := constant.IsNanoBanana3Model(target.Model) && strings.EqualFold(strings.TrimSpace(target.OutputFormat), "svg")
		if isNanoBanana3SVG {
			outputCount = count * 2
		}
		basis := fmt.Sprintf(ptext(usd, "%s %s/张 × %d 张", "%s %s/img × %d"), strings.TrimSpace(tier+" "+pricingQualityLabelForCurrency(quality, usd)), pricingMoney(price, usd), outputCount)
		if isNanoBanana3SVG {
			basis += ptext(usd, "（分层 SVG 含预览图）", " (layered SVG incl. preview)")
		}
		if refs > 0 && refPrice > 0 {
			basis += fmt.Sprintf(ptext(usd, " + 参考图 %d 张 × %s", " + %d ref img × %s"), refs, pricingMoney(refPrice, usd))
		}
		return pricingKnownForCurrency(price*float64(outputCount)+refPrice*float64(refs), false, basis, usd)
	}
	if table.PerRequest != nil && *table.PerRequest > 0 {
		return pricingKnownForCurrency(*table.PerRequest*float64(count), false, fmt.Sprintf(ptext(usd, "%s/张 × %d 张", "%s/img × %d"), pricingMoney(*table.PerRequest, usd), count), usd)
	}
	return pricingUnknown(ptext(usd, "暂无价格", "Pricing unavailable"))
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

func quotePricingVideoForCurrency(table *pricingQuoteTable, target PricingEstimateTarget, count int, usd bool) PricingEstimateItem {
	isHDR := strings.EqualFold(strings.TrimSpace(target.DynamicRange), "hdr")
	if table.Unit == "second" && table.PerRequest != nil && *table.PerRequest > 0 {
		if isHDR {
			return pricingUnknown(ptext(usd, "当前模型不支持 HDR", "HDR is not supported by this model"))
		}
		rate := *table.PerRequest
		isDepth := ratio_setting.IsSelfHostedVideoDepthModel(target.Model)
		seconds, fromSource := pricingVideoSeconds(target)
		if !(seconds > 0) {
			if isDepth {
				minCharge := ratio_setting.VideoDepthMinChargeCNY
				if usd {
					minCharge = ratio_setting.VideoDepthMinChargeUSD
				}
				return pricingVariableUnknown(ptext(usd, "按秒结算", "Per second"), fmt.Sprintf(ptext(usd, "按输入视频时长结算（%s/秒，单次最低 %s，最长 %d 秒）", "Billed by input duration (%s/s, min %s, max %ds)"), pricingMoney(rate, usd), pricingMoney(minCharge, usd), int(ratio_setting.VideoDepthMaxSeconds)))
			}
			return pricingVariableUnknown(ptext(usd, "按秒结算", "Per second"), fmt.Sprintf(ptext(usd, "按输入视频时长结算（%s/秒）", "Billed by input duration (%s/s)"), pricingMoney(rate, usd)))
		}
		if isDepth && seconds > ratio_setting.VideoDepthMaxSeconds+ratio_setting.VideoDepthMaxDurationTolerance {
			return pricingUnknown(fmt.Sprintf(ptext(usd, "视频最长支持 %d 秒", "Max video duration is %ds"), int(ratio_setting.VideoDepthMaxSeconds)))
		}
		unitAmount := pricingRound(rate * seconds)
		basis := fmt.Sprintf(ptext(usd, "%s/秒 × %s 秒", "%s/s × %ss"), pricingMoney(rate, usd), pricingNumber(seconds))
		if fromSource {
			basis += ptext(usd, "（生成时长随原视频估算）", " (estimated from source duration)")
		}
		minCharge := ratio_setting.VideoDepthMinChargeCNY
		if usd {
			minCharge = ratio_setting.VideoDepthMinChargeUSD
		}
		if isDepth && unitAmount < minCharge {
			unitAmount = minCharge
			basis += fmt.Sprintf(ptext(usd, "（最低 %s）", " (min %s)"), pricingMoney(minCharge, usd))
		}
		return pricingKnownForCurrency(unitAmount*float64(count), fromSource, pricingWithCountForCurrency(basis, count, usd), usd)
	}
	resolution := normalizeVideoResolution(target.Resolution)
	if resolution == "" {
		return pricingUnknown(ptext(usd, "分辨率未定，暂无价格", "Resolution unset; pricing unavailable"))
	}
	if rate, ok := table.PerSecond[resolution]; ok {
		hdrSurcharge := 0.0
		if isHDR {
			hdrSurcharge = table.HDRPerSecond[resolution]
			if hdrSurcharge <= 0 {
				return pricingUnknown(resolution + ptext(usd, " 不支持 HDR", " does not support HDR"))
			}
		}
		seconds, fromSource := pricingVideoSeconds(target)
		if !(seconds > 0) {
			return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), ptext(usd, "时长由模型决定，按实际时长结算", "Duration set by model; billed by actual length"))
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
						return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), fmt.Sprintf(ptext(usd, "含参考视频，按生成（%s %s/秒）和参考视频（%s/秒）的实际秒数结算", "With reference video: billed by actual output (%s %s/s) and ref (%s/s) seconds"), resLabel, pricingMoney(effectiveRate, usd), pricingMoney(input, usd)))
					}
					return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), fmt.Sprintf(ptext(usd, "含参考视频，按生成和参考视频的实际秒数结算（%s %s/秒）", "With reference video: billed by actual output + ref seconds (%s %s/s)"), resLabel, pricingMoney(effectiveRate, usd)))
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
					refBasis = fmt.Sprintf(ptext(usd, "%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）", "%s %s/s × %ss (%ss out + %ss ref)"), resLabel, pricingMoney(input, usd), pricingNumber(pricingRound(seconds+billedRef)), pricingNumber(seconds), pricingNumber(billedRef))
					if hdrSurcharge > 0 {
						refBasis += fmt.Sprintf(ptext(usd, " + HDR %s/秒 × %s 秒", " + HDR %s/s × %ss"), pricingMoney(hdrSurcharge, usd), pricingNumber(seconds))
					}
				case "kling_v4_seconds":
					totalSeconds := math.Max(seconds*2, seconds+refSeconds)
					outputCost = input*totalSeconds + hdrSurcharge*seconds
					refCost = 0
					refBasis = fmt.Sprintf(ptext(usd, "%s 含视频输入 %s/秒：max(生成 %s 秒 × 2, 生成 %s 秒 + 参考视频 %s 秒) = %s 秒", "%s w/ video input %s/s: max(%ss × 2, %ss + %ss ref) = %ss"),
						resLabel, pricingMoney(input, usd), pricingNumber(seconds), pricingNumber(seconds), pricingNumber(refSeconds), pricingNumber(totalSeconds))
					if hdrSurcharge > 0 {
						refBasis += fmt.Sprintf(ptext(usd, " + HDR %s/秒 × %s 秒", " + HDR %s/s × %ss"), pricingMoney(hdrSurcharge, usd), pricingNumber(seconds))
					}
				default:
					refCost = input * refSeconds
					if math.Abs(input-effectiveRate) <= 1e-9 {
						refBasis = fmt.Sprintf(ptext(usd, "%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）", "%s %s/s × %ss (%ss out + %ss ref)"),
							resLabel, pricingMoney(effectiveRate, usd), pricingNumber(pricingRound(seconds+refSeconds)), pricingNumber(seconds), pricingNumber(refSeconds))
					} else {
						refBasis = fmt.Sprintf(ptext(usd, "%s 生成 %s/秒 × %s 秒 + 参考视频 %s 秒 × %s/秒", "%s out %s/s × %ss + ref %ss × %s/s"),
							resLabel, pricingMoney(effectiveRate, usd), pricingNumber(seconds), pricingNumber(refSeconds), pricingMoney(input, usd))
					}
				}
			}
		}
		if invoice := table.ReferenceInvoice; invoice != nil && (target.ReferenceImages > 0 || target.ReferenceVideos > 0) {
			if usd {
				reserve := pricingRound(invoice.ReserveUSD * 1.5 * float64(count))
				if !pricingFinite(reserve) {
					return pricingUnknown("Parameters out of range; pricing unavailable")
				}
				basis := fmt.Sprintf("Reserve %s upfront, settled at actual USD invoice × 1.5", pricingTotalMoney(reserve, true))
				return pricingReservedForCurrency(reserve, basis, true)
			}
			reserve := pricingRound(invoice.ReserveUSD * invoice.USDCNY * 1.5 * float64(count))
			if !pricingFinite(reserve) {
				return pricingUnknown("参数超出范围，暂无价格")
			}
			basis := fmt.Sprintf("参考生成先扣 %s，出账后按实际美元账单 × %s × 1.5 结算", pricingTotalMoney(reserve, false), pricingNumber(invoice.USDCNY))
			return pricingReservedForCurrency(reserve, basis, false)
		}
		paid, refPrice := 0, 0.0
		if table.ReferenceImage != nil && *table.ReferenceImage > 0 {
			paid, refPrice = max(target.ReferenceImages-table.FreeReferenceImages, 0), *table.ReferenceImage
		}
		basis := fmt.Sprintf(ptext(usd, "%s %s/秒 × %s 秒", "%s %s/s × %ss"), resLabel, pricingMoney(effectiveRate, usd), pricingNumber(seconds))
		if refBasis != "" {
			basis = refBasis
		}
		if fromSource {
			basis += ptext(usd, "（生成时长随原视频估算）", " (estimated from source duration)")
		}
		if paid > 0 {
			basis += fmt.Sprintf(ptext(usd, " + 参考图 %d 张 × %s", " + %d ref img × %s"), paid, pricingMoney(refPrice, usd))
		}
		return pricingKnownForCurrency((outputCost+refCost+refPrice*float64(paid))*float64(count), approximate, pricingWithCountForCurrency(basis, count, usd), usd)
	}
	if isHDR {
		return pricingUnknown(resolution + ptext(usd, " 不支持 HDR", " does not support HDR"))
	}
	seconds, fromSource := pricingVideoSeconds(target)
	if !(seconds > 0) {
		return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), ptext(usd, "时长由模型决定，按实际时长结算", "Duration set by model; billed by actual length"))
	}
	tokens := pricingTokenRate(table, resolution)
	if target.ReferenceVideos > 0 {
		if target.ReferenceVideoSeconds > 0 {
			if rate := pricingSecondRate(table, resolution); rate != nil && rate.Input > 0 {
				unitCost := rate.Input * (seconds + target.ReferenceVideoSeconds)
				floored := false
				if rate.Output > 0 {
					if noRef := rate.Output * seconds; noRef > unitCost {
						unitCost = noRef
						floored = true
					}
				}
				basis := pricingWithCountForCurrency(fmt.Sprintf(ptext(usd, "%s %s/秒 × %s 秒（生成 %s 秒 + 参考视频 %s 秒）", "%s %s/s × %ss (%ss out + %ss ref)"),
					resolution, pricingMoney(rate.Input, usd),
					pricingNumber(pricingRound(seconds+target.ReferenceVideoSeconds)),
					pricingNumber(seconds), pricingNumber(target.ReferenceVideoSeconds)), count, usd) + ptext(usd, "，按 Token 折算", " (token-equivalent)")
				if floored {
					basis += ptext(usd, "（不低于无参考视频保底）", " (no-ref floor)")
				}
				if fromSource {
					basis += ptext(usd, "（生成时长随原视频估算）", " (estimated from source duration)")
				}
				return pricingKnownForCurrency(unitCost*float64(count), true, basis, usd)
			}
		}
		if tokens != nil {
			return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), fmt.Sprintf(ptext(usd, "含参考视频，生成与参考视频合并按实际视频 Token 结算（%s %s/百万 Token）；参考视频较短时按最低时长保底，总价不低于无参考视频", "With reference video: billed by combined actual video tokens (%s %s/1M tokens); minimum floor equals no-ref generation"), resolution, pricingMoney(tokens.Input, usd)))
		}
		return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), ptext(usd, "含参考视频，生成与参考视频合并按实际视频 Token 结算；参考视频较短时按最低时长保底，总价不低于无参考视频", "With reference video: billed by combined actual video tokens; minimum floor equals no-ref generation"))
	}
	if rate := pricingSecondRate(table, resolution); rate != nil {
		basis := pricingWithCountForCurrency(fmt.Sprintf(ptext(usd, "%s %s/秒 × %s 秒", "%s %s/s × %ss"), resolution, pricingMoney(rate.Output, usd), pricingNumber(seconds)), count, usd) + ptext(usd, "，按 Token 折算", " (token-equivalent)")
		if fromSource {
			basis += ptext(usd, "（生成时长随原视频估算）", " (estimated from source duration)")
		}
		return pricingKnownForCurrency(rate.Output*seconds*float64(count), true, basis, usd)
	}
	if tokens != nil {
		return pricingVariableUnknown(ptext(usd, "按量结算", "Usage-based"), fmt.Sprintf(ptext(usd, "%s 按实际视频 Token 结算（%s/百万 Token）", "%s billed by actual video tokens (%s/1M tokens)"), resolution, pricingMoney(tokens.Output, usd)))
	}
	return pricingUnknown(resolution + ptext(usd, " 暂无价格", " pricing unavailable"))
}

func quotePricingAudioForCurrency(table *pricingQuoteTable, target PricingEstimateTarget, count int, usd bool) PricingEstimateItem {
	if table.Mode == "tokens" && table.InputPerMillion != nil && *table.InputPerMillion > 0 {
		per := *table.InputPerMillion
		if table.Unit == "audio_tokens" {
			item := pricingVariableUnknown(
				fmt.Sprintf(ptext(usd, "%s/百万 Token", "%s/1M tokens"), pricingMoney(per, usd)),
				fmt.Sprintf(ptext(usd, "按实际音频 Token 结算（%s/百万 Token）", "Billed by actual audio tokens (%s/1M tokens)"), pricingMoney(per, usd)),
			)
			if strings.EqualFold(strings.TrimSpace(target.Model), ratio_setting.MurekaMusicV95Model) {
				reserve := pricingRound((per / 1e6) * ratio_setting.MurekaMusicV95ReserveTokens * float64(count))
				if pricingFinite(reserve) && reserve > 0 {
					item.Reserve = &reserve
					item.Label = fmt.Sprintf(ptext(usd, "先扣 %s · 多退", "Hold %s · refund excess"), pricingTotalMoney(reserve, usd))
					reserveNote := fmt.Sprintf(
						ptext(usd, "提交时先扣 %s（需余额 ≥ %s），完成后按实际用量自动退差（按 %s/百万音频 Token）", "Hold %s upfront (balance ≥ %s), excess refunded after completion (%s/1M audio tokens)"),
						pricingTotalMoney(reserve, usd),
						pricingTotalMoney(reserve, usd),
						pricingMoney(per, usd),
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
			return pricingUnknown(ptext(usd, "台词为空，暂无价格", "Script is empty; pricing unavailable"))
		}
		if isMiniMaxSpeech && target.WeightedCharacters > target.Characters {
			basis := pricingWithCountForCurrency(fmt.Sprintf(ptext(usd, "%d 计费字符（中文按 2 字符计）× %s/百万字符", "%d billed chars (CJK counts as 2) × %s/1M chars"), billedChars, pricingMoney(per, usd)), count, usd)
			return pricingKnownForCurrency(per/1e6*float64(billedChars)*float64(count), true, basis, usd)
		}
		basis := pricingWithCountForCurrency(fmt.Sprintf(ptext(usd, "%d 字 × %s/百万字", "%d chars × %s/1M chars"), billedChars, pricingMoney(per, usd)), count, usd)
		return pricingKnownForCurrency(per/1e6*float64(billedChars)*float64(count), true, basis, usd)
	}
	if table.PerRequest != nil && *table.PerRequest > 0 {
		return pricingKnownForCurrency(*table.PerRequest*float64(count), false, fmt.Sprintf(ptext(usd, "%s/次 × %d 次", "%s/run × %d"), pricingMoney(*table.PerRequest, usd), count), usd)
	}
	return pricingUnknown(ptext(usd, "暂无价格", "Pricing unavailable"))
}

func quotePricingPerMinuteForCurrency(table *pricingQuoteTable, target PricingEstimateTarget, count int, usd bool) PricingEstimateItem {
	rate := *table.PerRequest
	modelName := strings.TrimSpace(target.Model)
	spec, isSeedAudio := ratio_setting.SeedAudioForModel(modelName)
	attachSeedAudioReserve := func(item PricingEstimateItem) PricingEstimateItem {
		if !isSeedAudio {
			return item
		}
		market := "enterprise"
		if usd {
			market = "global"
		}
		reservePerCall, err := ratio_setting.EstimateSeedAudioReserveForMarket(spec.ID, market, rate, ratio_setting.SeedAudioReserveInput{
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
		reserveNote := fmt.Sprintf(ptext(usd, "提交时预冻结上限 %s（按实际时长结算，多退少不补）", "Hold up to %s upfront (settled by actual duration; excess refunded)"), pricingTotalMoney(reserve, usd))
		if item.Basis != "" {
			item.Basis += ptext(usd, "；", "; ") + reserveNote
		}
		if item.Text != "" {
			item.Text += ptext(usd, "；", "; ") + reserveNote
		}
		return item
	}
	if isSeedAudio && spec.ID == ratio_setting.SeedAudio15StemSeparation {
		label := fmt.Sprintf(ptext(usd, "%s/分钟", "%s/min"), pricingTotalMoney(rate, usd))
		if target.Seconds > 0 {
			perTrack := pricingRound(rate * (target.Seconds / 60.0))
			if !pricingFinite(perTrack) {
				return pricingUnknown(ptext(usd, "参数超出范围，暂无价格", "Parameters out of range; pricing unavailable"))
			}
			reason := fmt.Sprintf(ptext(usd, "按实际输出全部分轨总时长结算（%s/分钟；当前素材 %s 秒，每条音轨约 %s）", "Billed by total output stem duration (%s/min; %ss source, ~%s per stem)"), pricingMoney(rate, usd), pricingNumber(pricingRound(target.Seconds)), pricingTotalMoney(perTrack, usd))
			return attachSeedAudioReserve(pricingVariableUnknown(label, reason))
		}
		return attachSeedAudioReserve(pricingVariableUnknown(label, fmt.Sprintf(ptext(usd, "按实际输出全部分轨总时长结算（%s/分钟）", "Billed by total output stem duration (%s/min)"), pricingMoney(rate, usd))))
	}
	if target.Seconds > 0 {
		amount := rate * (target.Seconds / 60.0) * float64(count)
		basis := pricingWithCountForCurrency(fmt.Sprintf(ptext(usd, "%s/分钟 × %s 秒，按实际输出时长结算", "%s/min × %ss, billed by actual output"), pricingMoney(rate, usd), pricingNumber(pricingRound(target.Seconds))), count, usd)
		return attachSeedAudioReserve(pricingKnownForCurrency(amount, true, basis, usd))
	}
	label := fmt.Sprintf(ptext(usd, "%s/分钟", "%s/min"), pricingTotalMoney(rate, usd))
	return attachSeedAudioReserve(pricingVariableUnknown(label, fmt.Sprintf(ptext(usd, "按实际输出时长结算（%s/分钟）", "Billed by actual output duration (%s/min)"), pricingMoney(rate, usd))))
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

func pricingQualityLabelForCurrency(quality string, usd bool) string {
	switch quality {
	case "low":
		return ptext(usd, "低质量", "low")
	case "medium":
		return ptext(usd, "中质量", "medium")
	case "high":
		return ptext(usd, "高质量", "high")
	case "xhigh":
		return ptext(usd, "超高质量", "xhigh")
	case "max":
		return ptext(usd, "最高质量", "max")
	case "webpage":
		return ptext(usd, "网页设计", "webpage")
	case "ecommerce_short":
		return ptext(usd, "电商·短", "e-commerce short")
	case "ecommerce_medium":
		return ptext(usd, "电商·中", "e-commerce medium")
	case "ecommerce_long":
		return ptext(usd, "电商·长", "e-commerce long")
	case "standard", "":
		return ""
	}
	return quality
}

func ptext(usd bool, zh, en string) string {
	if usd {
		return en
	}
	return zh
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

func pricingKnownForCurrency(amount float64, approx bool, basis string, usd bool) PricingEstimateItem {
	if !pricingFinite(amount) {
		return pricingUnknown(ptext(usd, "参数超出范围，暂无价格", "Parameters out of range; pricing unavailable"))
	}
	amount = pricingRound(amount)
	if !pricingFinite(amount) {
		return pricingUnknown(ptext(usd, "参数超出范围，暂无价格", "Parameters out of range; pricing unavailable"))
	}
	prefix := ptext(usd, "预计 ", "Est. ")
	if approx {
		prefix = ptext(usd, "约 ", "~")
	}
	label := prefix + pricingTotalMoney(amount, usd)
	text := fmt.Sprintf("%s（%s）", label, basis)
	if usd {
		text = fmt.Sprintf("%s (%s)", label, basis)
	}
	return PricingEstimateItem{
		Amount: &amount,
		Approx: approx,
		Label:  label,
		Basis:  basis,
		Text:   text,
	}
}

func pricingReservedForCurrency(reserve float64, basis string, usd bool) PricingEstimateItem {
	if !pricingFinite(reserve) {
		return pricingUnknown(ptext(usd, "参数超出范围，暂无价格", "Parameters out of range; pricing unavailable"))
	}
	return PricingEstimateItem{
		Reserve: &reserve,
		Label:   ptext(usd, "先扣 ", "Hold ") + pricingTotalMoney(reserve, usd),
		Basis:   basis,
		Text:    basis,
	}
}

func pricingWithCountForCurrency(basis string, count int, usd bool) string {
	if count <= 1 {
		return basis
	}
	return fmt.Sprintf(ptext(usd, "每个 %s，共 %d 个", "%s each × %d"), basis, count)
}

func pricingRound(value float64) float64 {
	rounded := math.Round(value*10000) / 10000
	if rounded == 0 {
		return 0
	}
	return rounded
}

func pricingMoney(value float64, usd bool) string {
	symbol := "¥"
	if usd {
		symbol = "$"
	}
	return symbol + pricingNumber(pricingRound(value))
}

func pricingTotalMoney(value float64, usd bool) string {
	if value < 1 {
		return pricingMoney(value, usd)
	}
	rounded := math.Round(value*100) / 100
	if rounded == 0 {
		rounded = 0
	}
	symbol := "¥"
	if usd {
		symbol = "$"
	}
	return symbol + pricingNumber(rounded)
}

func pricingYuan(value float64) string {
	return pricingMoney(value, false)
}

func pricingTotal(value float64) string {
	return pricingTotalMoney(value, false)
}

func quotePricingVideo(table *pricingQuoteTable, target PricingEstimateTarget, count int) PricingEstimateItem {
	return quotePricingVideoForCurrency(table, target, count, false)
}

func pricingKnown(amount float64, approx bool, basis string) PricingEstimateItem {
	return pricingKnownForCurrency(amount, approx, basis, false)
}

func pricingReserved(reserve float64, basis string) PricingEstimateItem {
	return pricingReservedForCurrency(reserve, basis, false)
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
