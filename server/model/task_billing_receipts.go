package model

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func aliOmniUsesDowngradeModel(bc *TaskBillingContext, servedModel string) (string, bool) {
	if bc == nil {
		return "", false
	}
	target := ratio_setting.AliOmniDowngradeTarget(bc.OriginModelName)
	if target == "" {
		return "", false
	}
	if !strings.EqualFold(strings.TrimSpace(servedModel), target) {
		return "", false
	}
	if !finitePositive(bc.DowngradeModelPrice) || !finitePositive(bc.ModelPrice) || bc.DowngradeModelPrice >= bc.ModelPrice {
		return "", false
	}
	return target, true
}

// ResolveAliOmniDynamicRangeForBilling resolves the effective dynamic range
// ("sdr"/"hdr") for settling an Ali all-in-one video task. An explicit upstream
// usage.dynamic_range is authoritative (and validated); only when upstream omits
// dynamic_range on a 4K HDR-capable task does it fall back to the frozen
// submission HDR reservation marker.
func ResolveAliOmniDynamicRangeForBilling(bc *TaskBillingContext, resolution, rawDynamicRange string) (string, bool) {
	origin := ""
	if bc != nil {
		origin = bc.OriginModelName
	}
	trimmed := strings.TrimSpace(rawDynamicRange)
	if trimmed != "" {
		dr, ok := ratio_setting.NormalizeAliDynamicRange(trimmed)
		if !ok {
			return "", false
		}
		if dr == "hdr" && !ratio_setting.AliOmniSupportsHDR(origin, resolution) {
			return "", false
		}
		return dr, true
	}
	if ratio_setting.AliOmniSupportsHDR(origin, resolution) && bc != nil && bc.OtherRatios["resolution-4K-HDR"] > 0 {
		return "hdr", true
	}
	return "sdr", true
}

// AliOmniCostRaw computes the exact unrounded settlement cost and per-second
// output/input rates for Wan 3.0 and HappyWan tasks using frozen submission
// prices.
func AliOmniCostRaw(bc *TaskBillingContext, resolution, servedModel string, totalSeconds float64, outputSeconds, inputSeconds *float64) (totalCost, outputUnitPrice, inputUnitPrice float64, downgradedModel string, ok bool) {
	return AliOmniCostRawWithDynamicRange(bc, resolution, "", servedModel, totalSeconds, outputSeconds, inputSeconds)
}

// AliOmniCostRawWithDynamicRange computes the exact unrounded settlement cost
// and per-second output/input rates for Wan 3.0 and HappyWan tasks including
// HappyWan-Prime 4K SDR/HDR pricing. HappyWan-Prime bills reference video
// seconds at 60% of the SDR output per-second rate (HDR surcharge applies only
// to output seconds); prime downgrades only apply when the standard model
// supports the settled resolution/dynamic_range and is strictly cheaper.
func AliOmniCostRawWithDynamicRange(bc *TaskBillingContext, resolution, dynamicRange, servedModel string, totalSeconds float64, outputSeconds, inputSeconds *float64) (totalCost, outputUnitPrice, inputUnitPrice float64, downgradedModel string, ok bool) {
	if bc == nil || !finitePositive(bc.ModelPrice) || !finitePositive(bc.GroupRatio) {
		return 0, 0, 0, "", false
	}
	origin := bc.OriginModelName
	if !finitePositive(totalSeconds) || totalSeconds > float64(ratio_setting.AliOmniMaxBillableSeconds(origin)) {
		return 0, 0, 0, "", false
	}
	dr, validDR := ResolveAliOmniDynamicRangeForBilling(bc, resolution, dynamicRange)
	if !validDR {
		return 0, 0, 0, "", false
	}
	outRatio, inRatio, _, validRes := ratio_setting.AliOmniPricingRatios(origin, resolution, dr)
	if !validRes {
		return 0, 0, 0, "", false
	}
	outRate := bc.ModelPrice * bc.GroupRatio * outRatio
	inRate := bc.ModelPrice * bc.GroupRatio * inRatio
	if !finitePositive(outRate) || !finitePositive(inRate) {
		return 0, 0, 0, "", false
	}
	splitRate := math.Abs(inRatio-outRatio) > 1e-9

	hasSplit := false
	outVal, inVal := 0.0, 0.0
	if outputSeconds != nil {
		outVal = *outputSeconds
		if inputSeconds != nil {
			inVal = *inputSeconds
		}
		if finiteNonNegative(outVal) && finiteNonNegative(inVal) && math.Abs((outVal+inVal)-totalSeconds) <= 1e-4 {
			hasSplit = true
		} else if splitRate {
			// Split-rate models (e.g. happywan-prime) need an exact split to
			// price output vs reference video seconds accurately; fail closed.
			return 0, 0, 0, "", false
		}
	}

	var cost float64
	if !splitRate {
		cost = outRate * totalSeconds
	} else if hasSplit {
		cost = outVal*outRate + inVal*inRate
	} else if inputSeconds != nil && finitePositive(*inputSeconds) {
		// Split-rate model reported positive input video duration without
		// output_video_duration; fail closed instead of guessing the split.
		return 0, 0, 0, "", false
	} else {
		cost = outRate * totalSeconds
	}
	if !finitePositive(cost) {
		return 0, 0, 0, "", false
	}

	if target, canDowngrade := aliOmniUsesDowngradeModel(bc, servedModel); canDowngrade {
		stdOutRatio, stdInRatio, _, stdOK := ratio_setting.AliOmniPricingRatios(target, resolution, dr)
		if stdOK {
			stdOutRate := bc.DowngradeModelPrice * bc.GroupRatio * stdOutRatio
			stdInRate := bc.DowngradeModelPrice * bc.GroupRatio * stdInRatio
			stdCost := stdOutRate * totalSeconds
			if math.Abs(stdInRatio-stdOutRatio) > 1e-9 && hasSplit {
				stdCost = outVal*stdOutRate + inVal*stdInRate
			}
			if finitePositive(stdCost) && stdCost < cost {
				return stdCost, stdOutRate, stdInRate, target, true
			}
		}
	}
	return cost, outRate, inRate, "", true
}

// BuildWan3VideoSecondBillingForServedModel builds the canonical customer-safe
// per-second billing receipt for a settled Wan 3.0 / HappyWan task from its
// frozen submission price and settled usage.
func BuildWan3VideoSecondBillingForServedModel(bc *TaskBillingContext, walletMarket, resolution, servedModel string, totalSeconds float64, outputSeconds, inputSeconds *float64) map[string]any {
	return BuildWan3VideoSecondBillingForServedModelWithDynamicRange(bc, walletMarket, resolution, "", servedModel, totalSeconds, outputSeconds, inputSeconds)
}

func BuildWan3VideoSecondBillingForServedModelWithDynamicRange(bc *TaskBillingContext, walletMarket, resolution, dynamicRange, servedModel string, totalSeconds float64, outputSeconds, inputSeconds *float64) map[string]any {
	dr, validDR := ResolveAliOmniDynamicRangeForBilling(bc, resolution, dynamicRange)
	if !validDR {
		return nil
	}
	_, rawOutRate, rawInRate, downgradedModel, ok := AliOmniCostRawWithDynamicRange(bc, resolution, dr, servedModel, totalSeconds, outputSeconds, inputSeconds)
	if !ok {
		return nil
	}
	unitPrice := roundBillingFloat(rawOutRate)
	if !finitePositive(unitPrice) {
		return nil
	}
	currency := billingCurrencyFor(bc, walletMarket)
	normRes := ratio_setting.NormalizeAliOmniResolution(resolution)
	if normRes == "" {
		normRes = strings.TrimSpace(resolution)
	}
	out := map[string]any{
		"billing_mode":  "video_seconds",
		"resolution":    strings.ToLower(normRes),
		"total_seconds": roundBillingFloat(totalSeconds),
		"currency":      currency,
	}
	if dr == "hdr" || normRes == "4K" {
		out["dynamic_range"] = dr
	}
	if downgradedModel != "" {
		out["served_model"] = downgradedModel
	}
	hasSeparateInputRate := false
	if outputSeconds != nil {
		outVal := *outputSeconds
		inVal := 0.0
		if inputSeconds != nil {
			inVal = *inputSeconds
		}
		if finiteNonNegative(outVal) && finiteNonNegative(inVal) && math.Abs((outVal+inVal)-totalSeconds) <= 1e-4 {
			out["output_seconds"] = roundBillingFloat(outVal)
			if inVal > 0 {
				out["input_video_seconds"] = roundBillingFloat(inVal)
				if math.Abs(rawInRate-rawOutRate) > 1e-9 {
					hasSeparateInputRate = true
				}
			}
		}
	}
	if currency == "USD" {
		out["output_price_usd"] = unitPrice
		if hasSeparateInputRate {
			out["video_input_price_usd"] = roundBillingFloat(rawInRate)
		}
	} else {
		out["output_price_cny"] = unitPrice
		if hasSeparateInputRate {
			out["video_input_price_cny"] = roundBillingFloat(rawInRate)
		}
	}
	return out
}

// TaskTokenEffectiveRatio returns the frozen per-token quota multiplier
// (ModelRatio * GroupRatio * product(OtherRatios != 1 && > 0)) used by both
// settlement (service.taskQuotaByTokens) and customer token receipt projection.
func TaskTokenEffectiveRatio(bc *TaskBillingContext) (effectiveRatio, otherMultiplier float64, ok bool) {
	if bc == nil || !finitePositive(bc.ModelRatio) || !finiteNonNegative(bc.GroupRatio) {
		return 0, 0, false
	}
	otherMultiplier = 1.0
	for _, r := range bc.OtherRatios {
		if r != 1.0 && finitePositive(r) {
			otherMultiplier *= r
		}
	}
	effectiveRatio = bc.ModelRatio * bc.GroupRatio * otherMultiplier
	if !finiteNonNegative(effectiveRatio) {
		return 0, 0, false
	}
	return effectiveRatio, otherMultiplier, true
}

// BuildVideoTokenBilling builds the canonical channel-agnostic token billing
// receipt for a settled token-billed video task (Seedance via BytePlus,
// Volcengine, WhatsToken, WAND Vega Pro, etc.).
func BuildVideoTokenBilling(bc *TaskBillingContext, walletMarket, resolution string, totalTokens int, outputSeconds, inputSeconds *float64) map[string]any {
	if totalTokens <= 0 {
		return nil
	}
	effectiveRatio, _, ok := TaskTokenEffectiveRatio(bc)
	if !ok || !finitePositive(effectiveRatio) {
		return nil
	}
	pricePerMillion := roundBillingFloat(effectiveRatio * 1e6 / common.QuotaPerUnit)
	if !finitePositive(pricePerMillion) {
		return nil
	}
	currency := billingCurrencyFor(bc, walletMarket)
	out := map[string]any{
		"billing_mode": "video_tokens",
		"total_tokens": totalTokens,
		"currency":     currency,
	}
	if res := strings.ToLower(strings.TrimSpace(resolution)); res != "" {
		out["resolution"] = res
	}
	if outputSeconds != nil && finitePositive(*outputSeconds) {
		out["output_seconds"] = roundBillingFloat(*outputSeconds)
	}
	if inputSeconds != nil && finitePositive(*inputSeconds) {
		out["input_video_seconds"] = roundBillingFloat(*inputSeconds)
	}
	if currency == "USD" {
		out["price_per_million_usd"] = pricePerMillion
	} else {
		out["price_per_million_cny"] = pricePerMillion
	}
	return out
}

// PublicTaskAction returns the display action for a task. Historical VOD tasks
// (Wan 3.0 and WAND Vega) saved legacy image2video / generate / textGenerate
// actions before the adaptors distinguished referenceGenerate /
// firstTailGenerate; inspect their stored explicit FileInfos so old receipts
// match new ones. Historical Ali and Doubao/BytePlus poll payloads do not
// retain submitted input media, so only newly submitted tasks carry the refined
// action on those channels.
func PublicTaskAction(task *Task) string {
	if task == nil {
		return ""
	}
	switch task.Action {
	case "", constant.TaskActionImage2Video, constant.TaskActionGenerate, constant.TaskActionTextGenerate:
		if projected := vodTaskFileAction(task.Data); projected != "" {
			return projected
		}
	}
	return task.Action
}

func isWan3TaskModel(task *Task) bool {
	if task == nil {
		return false
	}
	if ratio_setting.IsAliOmniVideoModel(task.Properties.OriginModelName) || ratio_setting.IsAliOmniVideoModel(task.Properties.UpstreamModelName) {
		return true
	}
	return task.PrivateData.BillingContext != nil && ratio_setting.IsAliOmniVideoModel(task.PrivateData.BillingContext.OriginModelName)
}

type vodVideoTaskPayload struct {
	Response struct {
		Task *struct {
			Input struct {
				ModelName    string `json:"ModelName"`
				ModelVersion string `json:"ModelVersion"`
				FileInfos    []struct {
					Category string `json:"Category"`
					Usage    string `json:"Usage"`
				} `json:"FileInfos"`
				OutputConfig struct {
					Resolution string `json:"Resolution"`
				} `json:"OutputConfig"`
			} `json:"Input"`
			Output struct {
				FileInfos []struct {
					UsageType string `json:"UsageType"`
					URL       string `json:"FileUrl"`
					MetaData  *struct {
						Width  int `json:"Width"`
						Height int `json:"Height"`
					} `json:"MetaData"`
				} `json:"FileInfos"`
				Usage struct {
					TotalSeconds  float64  `json:"TotalSeconds"`
					InputSeconds  *float64 `json:"InputSeconds"`
					OutputSeconds *float64 `json:"OutputSeconds"`
				} `json:"Usage"`
			} `json:"Output"`
		} `json:"AigcVideoTask"`
	} `json:"Response"`
}

func vodTaskFileAction(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var payload vodVideoTaskPayload
	if common.Unmarshal(raw, &payload) != nil || payload.Response.Task == nil {
		return ""
	}
	t := payload.Response.Task
	isSupportedModel := (t.Input.ModelName == "Wan" && t.Input.ModelVersion == "3.0") ||
		commonRelay.IsVODVegaWireModel(t.Input.ModelName, t.Input.ModelVersion)
	if !isSupportedModel || len(t.Input.FileInfos) == 0 {
		return ""
	}
	items := make([]VideoActionMedia, 0, len(t.Input.FileInfos))
	for _, f := range t.Input.FileInfos {
		items = append(items, VideoActionMedia{Kind: f.Category, Role: f.Usage})
	}
	action := ClassifyVideoTaskAction(items, false)
	if action == constant.TaskActionReferenceGenerate || action == constant.TaskActionFirstTailGenerate {
		return action
	}
	return ""
}

func tokenBoxPublicVideoSecondBilling(task *Task) map[string]any {
	if task == nil || task.PrivateData.BillingShortfallQuota > 0 {
		return nil
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || len(bc.VideoSecondBilling) == 0 {
		return nil
	}
	raw := bc.VideoSecondBilling
	mode, _ := raw["billing_mode"].(string)
	if mode != "video_seconds" {
		return nil
	}
	rawPrices, exists := raw["video_second_prices"]
	if !exists || rawPrices == nil {
		return nil
	}
	var prices ratio_setting.TokenBoxVideoPrice
	switch p := rawPrices.(type) {
	case ratio_setting.TokenBoxVideoPrice:
		prices = p
	case *ratio_setting.TokenBoxVideoPrice:
		if p != nil {
			prices = *p
		}
	default:
		encoded, err := common.Marshal(rawPrices)
		if err != nil || common.Unmarshal(encoded, &prices) != nil {
			return nil
		}
	}
	resolution, _ := raw["resolution"].(string)
	resolution = strings.ToLower(strings.TrimSpace(resolution))
	outFloat, okOut := anyFloat(raw["output_seconds"])
	if !okOut || !finitePositive(outFloat) {
		return nil
	}
	outSec := int(math.Round(outFloat))
	inSec := 0
	if inFloat, okIn := anyFloat(raw["input_video_seconds"]); okIn && finitePositive(inFloat) {
		inSec = int(math.Round(inFloat))
	}
	cost, err := prices.Cost(resolution, outSec, inSec)
	if err != nil || !finitePositive(cost) {
		return nil
	}
	billedInput := 0
	if inSec > 0 {
		billedInput = max(inSec, ratio_setting.TokenBoxMinReferenceSeconds)
	}
	totalSec := outSec + billedInput
	var unitPrice float64
	switch resolution {
	case "720p":
		if inSec > 0 {
			unitPrice = prices.Input720p
		} else {
			unitPrice = prices.Output720p
		}
	case "1080p":
		if inSec > 0 {
			unitPrice = prices.Input1080p
		} else {
			unitPrice = prices.Output1080p
		}
	default:
		return nil
	}
	if !finitePositive(unitPrice) {
		return nil
	}
	out := map[string]any{
		"billing_mode":     "video_seconds",
		"resolution":       resolution,
		"output_seconds":   float64(outSec),
		"total_seconds":    float64(totalSec),
		"currency":         "CNY",
		"output_price_cny": roundBillingFloat(unitPrice),
	}
	if inSec > 0 {
		out["input_video_seconds"] = float64(inSec)
		if billedInput > inSec {
			out["billable_input_seconds"] = float64(billedInput)
		}
	}
	if task.Status == TaskStatusSuccess {
		expectedQuota := common.QuotaFromFloat(cost * common.QuotaPerUnit)
		if expectedQuota <= 0 || task.Quota <= 0 || math.Abs(float64(expectedQuota-task.Quota)) > 1 {
			return nil
		}
		AttachSettledAmount(out, task.Quota)
	}
	return out
}

func mpsPublicVideoSecondBilling(task *Task) map[string]any {
	if task == nil || task.Status != TaskStatusSuccess || task.PrivateData.BillingShortfallQuota > 0 {
		return nil
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || len(bc.VideoSecondBilling) == 0 {
		return nil
	}
	raw := bc.VideoSecondBilling
	mode, _ := raw["billing_mode"].(string)
	if mode != "mps_video_seconds" && mode != "ark_audio_seconds" {
		return nil
	}
	currency := "CNY"
	totalKey := "output_price_cny"
	if strings.EqualFold(bc.BillingCurrency, "USD") {
		currency = "USD"
		totalKey = "output_price_usd"
	}
	outputSeconds, okSec := anyFloat(raw["output_seconds"])
	totalCost, okTotal := anyFloat(raw[totalKey])
	if !okSec || !okTotal || !finitePositive(outputSeconds) || !finitePositive(totalCost) {
		return nil
	}
	expectedQuota := common.QuotaFromFloat(totalCost * common.QuotaPerUnit)
	if expectedQuota < 1 {
		expectedQuota = 1
	}
	if expectedQuota <= 0 || task.Quota <= 0 || math.Abs(float64(expectedQuota-task.Quota)) > 1 {
		return nil
	}
	billableSeconds := outputSeconds
	if mode == "mps_video_seconds" {
		billableSeconds = math.Max(1.0, outputSeconds)
	}
	unitPrice := roundBillingFloat(totalCost / billableSeconds)
	if !finitePositive(unitPrice) {
		return nil
	}
	out := map[string]any{
		"billing_mode":   "video_seconds",
		"output_seconds": roundBillingFloat(billableSeconds),
		"total_seconds":  roundBillingFloat(billableSeconds),
		"currency":       currency,
		totalKey:         unitPrice,
	}
	if res, _ := raw["resolution"].(string); strings.TrimSpace(res) != "" {
		out["resolution"] = strings.ToLower(strings.TrimSpace(res))
	}
	AttachSettledAmount(out, task.Quota)
	return out
}

func selfHostedUpscalePublicVideoSecondBilling(task *Task) map[string]any {
	if task == nil || task.Status != TaskStatusSuccess || task.PrivateData.BillingShortfallQuota > 0 {
		return nil
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || len(bc.VideoSecondBilling) == 0 {
		return nil
	}
	raw := bc.VideoSecondBilling
	mode, _ := raw["billing_mode"].(string)
	if mode != "selfhosted_fixed_cny" {
		return nil
	}
	if mediaType, _ := raw["media_type"].(string); mediaType != "video" {
		return nil
	}
	currency := "CNY"
	totalKey := "output_price_cny"
	rateKey := "per_second_cny"
	minKey := "minimum_charge_cny"
	if strings.EqualFold(bc.BillingCurrency, "USD") {
		currency = "USD"
		totalKey = "output_price_usd"
		rateKey = "per_second_usd"
		minKey = "minimum_charge_usd"
	}
	outputSeconds, okSec := anyFloat(raw["output_seconds"])
	totalCost, okTotal := anyFloat(raw[totalKey])
	if !okSec || !okTotal || !finitePositive(outputSeconds) || !finitePositive(totalCost) {
		return nil
	}
	expectedQuota := common.QuotaFromFloat(totalCost * common.QuotaPerUnit)
	if expectedQuota <= 0 || task.Quota <= 0 || math.Abs(float64(expectedQuota-task.Quota)) > 1 {
		return nil
	}
	unitPrice, okRate := anyFloat(raw[rateKey])
	if !okRate || !finitePositive(unitPrice) {
		unitPrice = roundBillingFloat(totalCost / outputSeconds)
	}
	if !finitePositive(unitPrice) {
		return nil
	}
	out := map[string]any{
		"billing_mode":   "video_seconds",
		"output_seconds": roundBillingFloat(outputSeconds),
		"total_seconds":  roundBillingFloat(outputSeconds),
		"currency":       currency,
		totalKey:         roundBillingFloat(unitPrice),
	}
	res, _ := raw["resolution"].(string)
	if strings.TrimSpace(res) == "" {
		res, _ = raw["tier"].(string)
	}
	if trimmedRes := strings.ToLower(strings.TrimSpace(res)); trimmedRes != "" && trimmedRes != "source" {
		out["resolution"] = trimmedRes
	}
	if minCharge, okMin := anyFloat(raw[minKey]); okMin && finitePositive(minCharge) {
		out[minKey] = roundBillingFloat(minCharge)
	}
	AttachSettledAmount(out, task.Quota)
	return out
}

func wan3PublicVideoSecondBilling(task *Task) map[string]any {
	if task == nil || task.Status != TaskStatusSuccess || task.PrivateData.BillingShortfallQuota > 0 || !isWan3TaskModel(task) || len(task.Data) == 0 {
		return nil
	}
	bc := task.PrivateData.BillingContext
	originModel := task.Properties.OriginModelName
	if bc != nil && bc.OriginModelName != "" {
		originModel = bc.OriginModelName
	}
	resolution, dynamicRange, servedModel, total, outputSec, inputSec, hasSplit, ok := parseWan3SettledUsage(task.Data, originModel)
	if !ok {
		return nil
	}
	var outPtr, inPtr *float64
	if hasSplit {
		outVal, inVal := outputSec, inputSec
		outPtr, inPtr = &outVal, &inVal
	}
	totalCost, _, _, _, ok := AliOmniCostRawWithDynamicRange(bc, resolution, dynamicRange, servedModel, total, outPtr, inPtr)
	if !ok {
		return nil
	}
	// Reconcile the reconstructed total against the settled charged quota within
	// 1 quota unit of rounding so historical fallback never displays a basis that
	// contradicts the settled final charge.
	expectedQuota := common.QuotaFromFloat(totalCost * common.QuotaPerUnit)
	chargedQuota := task.Quota - int(task.PrivateData.BillingShortfallQuota)
	if expectedQuota <= 0 || chargedQuota <= 0 || math.Abs(float64(expectedQuota-chargedQuota)) > 1 {
		return nil
	}
	out := BuildWan3VideoSecondBillingForServedModelWithDynamicRange(bc, task.PrivateData.WalletMarket, resolution, dynamicRange, servedModel, total, outPtr, inPtr)
	AttachSettledAmount(out, chargedQuota)
	return out
}

func videoTokenPublicBilling(task *Task) map[string]any {
	if task == nil || task.Status != TaskStatusSuccess || task.PrivateData.BillingShortfallQuota > 0 || len(task.Data) == 0 {
		return nil
	}
	if !IsVideoTaskPlatform(task.Platform) || task.Platform == constant.TaskPlatformManagedAudio || task.Platform == constant.TaskPlatformArkSeedAudio {
		return nil
	}
	bc := task.PrivateData.BillingContext
	if bc == nil || bc.PerCallBilling {
		return nil
	}
	effectiveRatio, _, ok := TaskTokenEffectiveRatio(bc)
	if !ok || !finitePositive(effectiveRatio) {
		return nil
	}
	totalTokens, resolution, outSec, inSec, ok := parseVideoTokenSettledUsage(task.Data, bc)
	if !ok || totalTokens <= 0 {
		return nil
	}
	expectedQuota := common.QuotaFromFloat(float64(totalTokens) * effectiveRatio)
	chargedQuota := task.Quota - int(task.PrivateData.BillingShortfallQuota)
	if expectedQuota <= 0 || chargedQuota <= 0 || math.Abs(float64(expectedQuota-chargedQuota)) > 1 {
		return nil
	}
	out := BuildVideoTokenBilling(bc, task.PrivateData.WalletMarket, resolution, totalTokens, outSec, inSec)
	AttachSettledAmount(out, chargedQuota)
	return out
}

// SettledTaskCompletionTokens returns the authoritative retail token count for
// a settled, non-refunded task usage row. Failed/refunded tasks and non-token
// billing modes fail closed to 0. Historical WAND Vega Pro rows rely on the
// quota-reconciled receipt in projectedOther["video_second_billing"] so
// reconciliation and frozen input-seconds rules stay owned here.
func SettledTaskCompletionTokens(task *Task, projectedOther map[string]any) int {
	if task == nil || task.Status != TaskStatusSuccess || task.PrivateData.BillingState != TaskBillingSettled {
		return 0
	}
	if tokens := videoTokenBillingTotalTokens(projectedOther["video_second_billing"]); tokens > 0 {
		return tokens
	}
	if task.PrivateData.BillingShortfallQuota > 0 {
		if bc := task.PrivateData.BillingContext; bc != nil && len(bc.VideoSecondBilling) > 0 {
			if out := sanitizeVideoSecondBilling(bc.VideoSecondBilling); hasCompletePublicVideoBilling(out) {
				if reconciled := reconcilePublicVideoBilling(task, out); len(reconciled) > 0 {
					if tokens := videoTokenBillingTotalTokens(reconciled); tokens > 0 {
						return tokens
					}
				}
			}
		}
	}
	var data struct {
		Usage struct {
			Total      int `json:"total_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if common.Unmarshal(task.Data, &data) == nil {
		if data.Usage.Total > 0 {
			return data.Usage.Total
		}
		if data.Usage.Completion > 0 {
			return data.Usage.Completion
		}
	}
	return 0
}

func videoTokenBillingTotalTokens(raw any) int {
	sb, ok := raw.(map[string]any)
	if !ok || len(sb) == 0 {
		return 0
	}
	mode, _ := sb["billing_mode"].(string)
	if mode != "video_tokens" {
		return 0
	}
	return positiveIntFromAny(sb["total_tokens"])
}

func positiveIntFromAny(v any) int {
	f, ok := anyFloat(v)
	if !ok || !finitePositive(f) {
		return 0
	}
	rounded := math.Round(f)
	if rounded < 1 || rounded > float64(math.MaxInt32) {
		return 0
	}
	return int(rounded)
}

func parseVideoTokenSettledUsage(raw []byte, bc *TaskBillingContext) (totalTokens int, resolution string, outSec, inSec *float64, ok bool) {
	// 1. Doubao / BytePlus / Volcengine / WhatsToken response payload.
	var doubao struct {
		Resolution string  `json:"resolution"`
		Duration   float64 `json:"duration"`
		Usage      *struct {
			TotalTokens      int `json:"total_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if common.Unmarshal(raw, &doubao) == nil && doubao.Usage != nil {
		tokens := doubao.Usage.TotalTokens
		if tokens <= 0 {
			tokens = doubao.Usage.CompletionTokens
		}
		if tokens > 0 {
			var outPtr *float64
			if finitePositive(doubao.Duration) {
				d := doubao.Duration
				outPtr = &d
			}
			return tokens, strings.TrimSpace(doubao.Resolution), outPtr, nil, true
		}
	}

	// 2. Historical WAND Vega / VOD Seedance payload: never use raw
	// upstream CompletionTokens; use the shared 24fps retail pixel-token helper
	// and let the caller's quota reconciliation gate accept or reject it.
	var vod vodVideoTaskPayload
	if common.Unmarshal(raw, &vod) == nil && vod.Response.Task != nil {
		t := vod.Response.Task
		if commonRelay.IsVODSeedanceWireModel(t.Input.ModelName, t.Input.ModelVersion) {
			if t.Output.Usage.OutputSeconds == nil || !finitePositive(*t.Output.Usage.OutputSeconds) {
				return 0, "", nil, nil, false
			}
			width, height := 0, 0
			for _, f := range t.Output.FileInfos {
				if f.UsageType == "" && strings.TrimSpace(f.URL) != "" && f.MetaData != nil {
					width, height = f.MetaData.Width, f.MetaData.Height
					break
				}
			}
			outputVal := *t.Output.Usage.OutputSeconds
			inputVal := WandVegaInputSeconds(bc, t.Output.Usage.InputSeconds)
			tokens := WandVegaBillableTokens(width, height, outputVal, inputVal)
			if tokens <= 0 {
				return 0, "", nil, nil, false
			}
			var inPtr *float64
			if inputVal > 0 {
				v := inputVal
				inPtr = &v
			}
			return tokens, strings.TrimSpace(t.Input.OutputConfig.Resolution), &outputVal, inPtr, true
		}
	}
	return 0, "", nil, nil, false
}

func parseWan3SettledUsage(raw []byte, originModel string) (resolution, dynamicRange, servedModel string, total, outputSec, inputSec float64, hasSplit, ok bool) {
	maxBillable := float64(ratio_setting.AliOmniMaxBillableSeconds(originModel))
	var vod vodVideoTaskPayload
	if common.Unmarshal(raw, &vod) == nil && vod.Response.Task != nil {
		t := vod.Response.Task
		if t.Input.ModelName == "Wan" && t.Input.ModelVersion == "3.0" {
			res := strings.TrimSpace(t.Input.OutputConfig.Resolution)
			tot := t.Output.Usage.TotalSeconds
			if _, validRes := ratio_setting.Wan3ResolutionRatio(res); !validRes || !finitePositive(tot) || tot > float64(ratio_setting.Wan3MaxBillableSeconds) {
				return "", "", "", 0, 0, 0, false, false
			}
			if t.Output.Usage.OutputSeconds != nil {
				outVal := *t.Output.Usage.OutputSeconds
				inVal := 0.0
				if t.Output.Usage.InputSeconds != nil {
					inVal = *t.Output.Usage.InputSeconds
				}
				if finiteNonNegative(outVal) && finiteNonNegative(inVal) && math.Abs((outVal+inVal)-tot) <= 1e-4 {
					return res, "", "", tot, outVal, inVal, true, true
				}
			}
			return res, "", "", tot, 0, 0, false, true
		}
	}

	var ali struct {
		Usage *struct {
			Duration            json.Number     `json:"duration"`
			OutputVideoDuration json.Number     `json:"output_video_duration"`
			InputVideoDuration  json.Number     `json:"input_video_duration"`
			SR                  json.RawMessage `json:"SR"`
			DynamicRange        string          `json:"dynamic_range"`
			ServedModel         string          `json:"served_model"`
		} `json:"usage"`
	}
	if common.Unmarshal(raw, &ali) == nil && ali.Usage != nil {
		tot, err := ali.Usage.Duration.Float64()
		if err != nil || !finitePositive(tot) || tot > maxBillable {
			return "", "", "", 0, 0, 0, false, false
		}
		sr, err := parsePositiveIntRaw(ali.Usage.SR)
		if err != nil {
			return "", "", "", 0, 0, 0, false, false
		}
		res := ratio_setting.AliOmniSRToResolution(sr)
		if _, validRes := ratio_setting.AliOmniResolutionRatio(originModel, res); !validRes {
			return "", "", "", 0, 0, 0, false, false
		}
		dr := strings.ToLower(strings.TrimSpace(ali.Usage.DynamicRange))
		served := strings.TrimSpace(ali.Usage.ServedModel)
		if strings.TrimSpace(ali.Usage.OutputVideoDuration.String()) != "" {
			if outVal, outErr := ali.Usage.OutputVideoDuration.Float64(); outErr == nil && finiteNonNegative(outVal) {
				inVal := 0.0
				inOK := true
				if strings.TrimSpace(ali.Usage.InputVideoDuration.String()) != "" {
					if parsedIn, inErr := ali.Usage.InputVideoDuration.Float64(); inErr == nil && finiteNonNegative(parsedIn) {
						inVal = parsedIn
					} else {
						inOK = false
					}
				}
				if inOK && math.Abs((outVal+inVal)-tot) <= 1e-4 {
					return res, dr, served, tot, outVal, inVal, true, true
				}
			}
		}
		return res, dr, served, tot, 0, 0, false, true
	}
	return "", "", "", 0, 0, 0, false, false
}

func parsePositiveIntRaw(raw json.RawMessage) (int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, fmt.Errorf("empty int")
	}
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if err := common.Unmarshal(raw, &s); err != nil {
			return 0, err
		}
		trimmed = strings.TrimSpace(s)
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("invalid positive int")
	}
	return v, nil
}

func finitePositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func finiteNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func roundBillingFloat(v float64) float64 {
	return math.Round(v*1e6) / 1e6
}
