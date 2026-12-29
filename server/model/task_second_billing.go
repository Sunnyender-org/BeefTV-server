package model

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

var publicVideoSecondBillingKeys = []string{
	"billing_mode",
	"resolution",
	"output_seconds",
	"input_video_seconds",
	"billable_input_seconds",
	"total_seconds",
	"output_price_cny",
	"output_price_usd",
	"video_input_price_cny",
	"video_input_price_usd",
	"per_second_cny",
	"per_second_usd",
	"minimum_charge_cny",
	"minimum_charge_usd",
	"total_tokens",
	"price_per_million_cny",
	"price_per_million_usd",
	"settled_amount_cny",
	"settled_amount_usd",
	"currency",
	"served_model",
	"dynamic_range",
	"hdr_price_cny",
	"hdr_price_usd",
}

// PublicTaskPlatform maps supplier-bearing internal media platforms to
// customer-safe generic platform names on customer DTOs while preserving raw
// platform values on operator/admin DTOs.
func PublicTaskPlatform(platform constant.TaskPlatform) string {
	p := string(platform)
	switch {
	case p == "mps_upscale" || p == "fal_upscale":
		return "media_upscale"
	case p == string(constant.TaskPlatformArkSeedAudio):
		return "managed_audio"
	case p == string(constant.TaskPlatformTokenHub3D):
		return "3d"
	case strings.HasPrefix(p, "mps_"):
		return "media_processing"
	case strings.HasPrefix(p, "fal_"):
		return "video"
	default:
		return p
	}
}

// VideoActionMedia is a normalized media input item used across video adaptors
// to classify customer-facing task actions consistently across channels.
type VideoActionMedia struct {
	Kind string
	Role string
}

// ClassifyVideoTaskAction maps normalized request media to the console task
// action across channels (Doubao/BytePlus, VOD WAND Vega, Ali Wan 3.0,
// TokenBox, and historical VOD FileInfos).
func ClassifyVideoTaskAction(items []VideoActionMedia, isDraft bool) string {
	if isDraft {
		return constant.TaskActionGenerate
	}
	if len(items) == 0 {
		return constant.TaskActionText2Video
	}
	hasFirst, hasLast := false, false
	imageCount := 0
	for _, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Kind))
		role := strings.ToLower(strings.TrimSpace(item.Role))
		switch kind {
		case "video", "video_url", "audio", "audio_url":
			return constant.TaskActionReferenceGenerate
		}
		switch role {
		case "first_frame", "firstframe":
			hasFirst = true
		case "last_frame", "lastframe":
			hasLast = true
		case "":
		default:
			return constant.TaskActionReferenceGenerate
		}
		if kind == "image" || kind == "image_url" {
			imageCount++
		}
	}
	if imageCount > 2 || (imageCount > 1 && !(hasFirst && hasLast)) {
		return constant.TaskActionReferenceGenerate
	}
	if hasFirst && hasLast {
		return constant.TaskActionFirstTailGenerate
	}
	if imageCount > 0 || hasFirst || hasLast {
		return constant.TaskActionImage2Video
	}
	return constant.TaskActionText2Video
}

// WandVegaInputSeconds returns the billable reference-video seconds for a WAND
// Vega Pro task, preferring the frozen submission measurement in BillingContext.
func WandVegaInputSeconds(bc *TaskBillingContext, fallback *float64) float64 {
	if bc != nil && bc.WandVideoBilling != nil && finiteNonNegative(bc.WandVideoBilling.InputVideoSeconds) {
		return bc.WandVideoBilling.InputVideoSeconds
	}
	if fallback != nil && finiteNonNegative(*fallback) {
		return *fallback
	}
	return 0
}

// WandVegaBillableTokens computes the authoritative 24fps retail pixel tokens
// for WAND Vega Pro (1.0-pro / 1.5-pro). Both settlement (vod/vega_result.go)
// and historical receipt reconstruction share this single formula.
func WandVegaBillableTokens(width, height int, outputSeconds, inputSeconds float64) int {
	if width <= 0 || height <= 0 || !finitePositive(outputSeconds) || !finiteNonNegative(inputSeconds) {
		return 0
	}
	return int(math.Ceil(float64(width) * float64(height) * (outputSeconds + inputSeconds) * 24 / 1024))
}

// PublicTaskVideoSecondBilling returns a sanitized, customer-safe billing
// breakdown for a task, independent of which upstream supplier served it.
// Stored receipts are filtered through an allow-list, checked for mode-aware
// completeness, and reconciled against settled status and charged quota so
// failed/refunded/mismatched tasks never display misleading charge formulas.
// Historical settled tasks (Wan 3.0, token-billed video across Doubao/BytePlus/
// Volcengine/WAND, TokenBox per-second, and reconciled MPS video processing)
// fall back to reconstructing the customer breakdown gated by quota
// reconciliation and zero shortfall.
func PublicTaskVideoSecondBilling(task *Task) map[string]any {
	if task == nil {
		return nil
	}
	if task.PrivateData.BillingShortfallQuota > 0 ||
		task.Status == TaskStatusFailure ||
		task.PrivateData.BillingState == TaskBillingRefunded {
		return nil
	}
	wan3 := isWan3TaskModel(task)
	if bc := task.PrivateData.BillingContext; bc != nil && len(bc.VideoSecondBilling) > 0 {
		if out := sanitizeVideoSecondBilling(bc.VideoSecondBilling); hasCompletePublicVideoBilling(out) {
			if reconciled := reconcilePublicVideoBilling(task, out); len(reconciled) > 0 {
				return reconciled
			}
		}
		if out := tokenBoxPublicVideoSecondBilling(task); len(out) > 0 {
			return out
		}
		if out := mpsPublicVideoSecondBilling(task); len(out) > 0 {
			return out
		}
		if out := selfHostedUpscalePublicVideoSecondBilling(task); len(out) > 0 {
			return out
		}
	}
	if wan3 {
		return wan3PublicVideoSecondBilling(task)
	}
	return videoTokenPublicBilling(task)
}

func sanitizeVideoSecondBilling(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	// Require explicit public billing_mode ("video_seconds" or "video_tokens")
	// for any priced receipt. Internal supplier modes (fal_invoice,
	// mps_video_seconds) and mode-less maps carrying price or procurement keys
	// fail closed and never reach customers.
	rawMode, hasMode := raw["billing_mode"]
	if hasMode {
		mode, ok := rawMode.(string)
		if !ok || (mode != "video_seconds" && mode != "video_tokens" && mode != "kling_v4_seconds") {
			return nil
		}
	} else {
		for k := range raw {
			switch k {
			case "resolution", "output_seconds", "input_video_seconds", "total_seconds":
			default:
				return nil
			}
		}
	}
	out := make(map[string]any)
	for _, key := range publicVideoSecondBillingKeys {
		if value, ok := raw[key]; ok {
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeOtherVideoSecondBilling(other map[string]any) bool {
	if other == nil {
		return false
	}
	rawSB, exists := other["video_second_billing"]
	if !exists {
		return false
	}
	usageState, _ := other["task_usage_state"].(string)
	billingState, _ := other["task_billing_state"].(string)
	if positiveAnyFloat(other["billing_shortfall_quota"]) ||
		usageState == "failed" ||
		billingState == TaskBillingRefunded {
		delete(other, "video_second_billing")
		return true
	}
	if sbMap, ok := rawSB.(map[string]any); ok {
		if sb := sanitizeVideoSecondBilling(sbMap); sb != nil {
			if _, hasMode := sb["billing_mode"]; !hasMode || hasCompletePublicVideoBilling(sb) {
				other["video_second_billing"] = sb
				return true
			}
		}
	}
	delete(other, "video_second_billing")
	return true
}

func hasCompletePublicVideoBilling(out map[string]any) bool {
	if len(out) == 0 {
		return false
	}
	switch mode, _ := out["billing_mode"].(string); mode {
	case "video_seconds", "kling_v4_seconds":
		hasPrice := positiveAnyFloat(out["output_price_cny"]) ||
			positiveAnyFloat(out["output_price_usd"]) ||
			positiveAnyFloat(out["video_input_price_cny"]) ||
			positiveAnyFloat(out["video_input_price_usd"]) ||
			positiveAnyFloat(out["per_second_cny"]) ||
			positiveAnyFloat(out["per_second_usd"])
		hasSeconds := positiveAnyFloat(out["total_seconds"]) || positiveAnyFloat(out["output_seconds"])
		return hasPrice && hasSeconds
	case "video_tokens":
		hasPrice := positiveAnyFloat(out["price_per_million_cny"]) || positiveAnyFloat(out["price_per_million_usd"])
		return positiveAnyFloat(out["total_tokens"]) && hasPrice
	default:
		return false
	}
}

// AttachSettledAmount records the exact settled amount derived from the
// server's authoritative QuotaPerUnit and settled quota so customer formula
// rendering always matches the final deducted charge.
func AttachSettledAmount(out map[string]any, settledQuota int) {
	if len(out) == 0 || settledQuota <= 0 || !finitePositive(common.QuotaPerUnit) {
		return
	}
	amount := roundBillingFloat(float64(settledQuota) / common.QuotaPerUnit)
	if !finitePositive(amount) {
		return
	}
	currency, _ := out["currency"].(string)
	if strings.EqualFold(strings.TrimSpace(currency), "USD") ||
		positiveAnyFloat(out["output_price_usd"]) ||
		positiveAnyFloat(out["price_per_million_usd"]) {
		out["settled_amount_usd"] = amount
		delete(out, "settled_amount_cny")
		return
	}
	out["settled_amount_cny"] = amount
	delete(out, "settled_amount_usd")
}

func reconcilePublicVideoBilling(task *Task, out map[string]any) map[string]any {
	if task == nil || !hasCompletePublicVideoBilling(out) {
		return nil
	}
	if task.Status != TaskStatusSuccess {
		delete(out, "settled_amount_cny")
		delete(out, "settled_amount_usd")
		return out
	}
	if task.Quota <= 0 || !finitePositive(common.QuotaPerUnit) {
		return nil
	}
	var expectedQuota int
	var tolerance float64
	switch mode, _ := out["billing_mode"].(string); mode {
	case "video_seconds":
		seconds, okSec := anyFloat(out["total_seconds"])
		if !okSec || !finitePositive(seconds) {
			outSec, okOut := anyFloat(out["output_seconds"])
			if !okOut || !finitePositive(outSec) {
				return nil
			}
			seconds = outSec
			if billedIn, okBilled := anyFloat(out["billable_input_seconds"]); okBilled && finitePositive(billedIn) {
				seconds += billedIn
			} else if inSec, okIn := anyFloat(out["input_video_seconds"]); okIn && finitePositive(inSec) {
				seconds += inSec
			}
		}
		rate := 0.0
		currency, _ := out["currency"].(string)
		if strings.EqualFold(strings.TrimSpace(currency), "USD") {
			rate, _ = anyFloat(out["output_price_usd"])
		}
		if !finitePositive(rate) {
			if r, ok := anyFloat(out["output_price_cny"]); ok && finitePositive(r) {
				rate = r
			} else if r, ok := anyFloat(out["per_second_cny"]); ok && finitePositive(r) {
				rate = r
			} else if r, ok := anyFloat(out["output_price_usd"]); ok && finitePositive(r) {
				rate = r
			}
		}
		if !finitePositive(rate) {
			return nil
		}
		inputRate := 0.0
		if strings.EqualFold(strings.TrimSpace(currency), "USD") {
			inputRate, _ = anyFloat(out["video_input_price_usd"])
		} else {
			inputRate, _ = anyFloat(out["video_input_price_cny"])
		}
		if finitePositive(inputRate) {
			outSec, okOut := anyFloat(out["output_seconds"])
			inSec, okIn := anyFloat(out["billable_input_seconds"])
			if !okIn || !finiteNonNegative(inSec) {
				inSec, okIn = anyFloat(out["input_video_seconds"])
			}
			if !okOut || !finiteNonNegative(outSec) || !okIn || !finiteNonNegative(inSec) || math.Abs((outSec+inSec)-seconds) > 1e-4 {
				return nil
			}
			expectedQuota = common.QuotaFromFloat((outSec*rate + inSec*inputRate) * common.QuotaPerUnit)
		} else {
			expectedQuota = common.QuotaFromFloat(seconds * rate * common.QuotaPerUnit)
		}
		tolerance = math.Max(2.0, math.Ceil(seconds*1e-6*common.QuotaPerUnit)+1)
	case "video_tokens":
		tokens, okTok := anyFloat(out["total_tokens"])
		if !okTok || !finitePositive(tokens) {
			return nil
		}
		rate := 0.0
		currency, _ := out["currency"].(string)
		if strings.EqualFold(strings.TrimSpace(currency), "USD") {
			rate, _ = anyFloat(out["price_per_million_usd"])
		}
		if !finitePositive(rate) {
			if r, ok := anyFloat(out["price_per_million_cny"]); ok && finitePositive(r) {
				rate = r
			} else if r, ok := anyFloat(out["price_per_million_usd"]); ok && finitePositive(r) {
				rate = r
			}
		}
		if !finitePositive(rate) {
			return nil
		}
		expectedQuota = common.QuotaFromFloat((tokens / 1e6) * rate * common.QuotaPerUnit)
		tolerance = math.Max(2.0, math.Ceil((tokens/1e6)*1e-6*common.QuotaPerUnit)+1)
	case "kling_v4_seconds":
		outSec, okOut := anyFloat(out["output_seconds"])
		if !okOut || !finitePositive(outSec) {
			return nil
		}
		inSec, _ := anyFloat(out["input_video_seconds"])
		if !finiteNonNegative(inSec) {
			return nil
		}
		currency, _ := out["currency"].(string)
		isUSD := strings.EqualFold(strings.TrimSpace(currency), "USD")
		var outRate, inRate, hdrRate float64
		if isUSD {
			outRate, _ = anyFloat(out["output_price_usd"])
			inRate, _ = anyFloat(out["video_input_price_usd"])
			hdrRate, _ = anyFloat(out["hdr_price_usd"])
		} else {
			outRate, _ = anyFloat(out["output_price_cny"])
			inRate, _ = anyFloat(out["video_input_price_cny"])
			hdrRate, _ = anyFloat(out["hdr_price_cny"])
		}
		var baseSec, cost float64
		if inSec > 0 {
			if !finitePositive(inRate) {
				return nil
			}
			baseSec = math.Max(outSec*2, inSec+outSec)
			cost = baseSec * inRate
		} else {
			if !finitePositive(outRate) {
				return nil
			}
			baseSec = outSec
			cost = outSec * outRate
		}
		dr, _ := out["dynamic_range"].(string)
		if strings.EqualFold(strings.TrimSpace(dr), "hdr") {
			if !finitePositive(hdrRate) {
				return nil
			}
			cost += outSec * hdrRate
		}
		expectedQuota = common.QuotaFromFloat(cost * common.QuotaPerUnit)
		tolerance = math.Max(2.0, math.Ceil(baseSec*1e-6*common.QuotaPerUnit)+1)
	default:
		return nil
	}
	if expectedQuota <= 0 || math.Abs(float64(expectedQuota-task.Quota)) > tolerance {
		return nil
	}
	AttachSettledAmount(out, task.Quota)
	return out
}

func positiveAnyFloat(v any) bool {
	f, ok := anyFloat(v)
	return ok && finitePositive(f)
}

func anyFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func billingCurrencyFor(bc *TaskBillingContext, walletMarket string) string {
	currency := ""
	if bc != nil {
		currency = strings.ToUpper(strings.TrimSpace(bc.BillingCurrency))
	}
	if currency == "" {
		if walletMarket == WalletMarketGlobal {
			return "USD"
		}
		return "CNY"
	}
	return currency
}
