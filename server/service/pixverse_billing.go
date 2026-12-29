package service

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
)

const (
	pixVerseV7MaxOutputSeconds     = 60.0
	pixVerseV7MaxInputVideoSeconds = 30.0
)

var (
	pixVerseV7AllowedResolutions = []string{"480p", "720p", "1080p", "2k"}
	vega15LiteAllowedResolutions = []string{"480p", "720p", "1080p", "2k", "4k"}
)

func isPixVerseV7Task(task *model.Task) bool {
	if task == nil || task.PrivateData.BillingContext == nil {
		return false
	}
	bc := task.PrivateData.BillingContext
	return constant.IsPixVerseV7Model(bc.OriginModelName) ||
		common.IsVODPixVerseUpstreamModel(bc.OriginModelName) ||
		common.IsVODPixVerseUpstreamModel(task.Properties.UpstreamModelName)
}

func isWandVega15LiteTask(task *model.Task) bool {
	if task == nil || task.PrivateData.BillingContext == nil {
		return false
	}
	bc := task.PrivateData.BillingContext
	return constant.IsWandVegaVideo15LiteModel(bc.OriginModelName) ||
		strings.EqualFold(strings.TrimSpace(task.Properties.UpstreamModelName), "vod/wand-vega-video/1.5-lite")
}

// pixverseV7FinalQuota settles a PixVerse V7 video task from frozen submission
// rates and the actual output / reference-video input seconds reported upstream.
// Billing is additive: output_seconds * output_rate + input_seconds * input_rate.
func pixverseV7FinalQuota(task *model.Task, result *rc.TaskInfo) (int, map[string]any, error) {
	return additiveSecondVideoFinalQuota(task, result, pixVerseV7MaxOutputSeconds, pixVerseV7MaxInputVideoSeconds, pixVerseV7AllowedResolutions, "PixVerse V7")
}

func vega15LiteFinalQuota(task *model.Task, result *rc.TaskInfo) (int, map[string]any, error) {
	limits, _ := rc.WandSeedanceLimitsForVersion("1.5-lite")
	maxOut := float64(limits.MaxSeconds)
	maxIn := float64(limits.MaxInputVideoSeconds)
	if maxOut <= 0 {
		maxOut = 30.0
	}
	if maxIn <= 0 {
		maxIn = 15.0
	}
	return additiveSecondVideoFinalQuota(task, result, maxOut, maxIn, vega15LiteAllowedResolutions, "HappyWan Lite")
}

func additiveSecondVideoFinalQuota(task *model.Task, result *rc.TaskInfo, maxOutputSeconds, maxInputSeconds float64, allowedResolutions []string, label string) (int, map[string]any, error) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return 0, nil, fmt.Errorf("missing frozen %s billing context", label)
	}
	bc := task.PrivateData.BillingContext
	if !bc.PreConsumed {
		return 0, nil, nil
	}
	sb := bc.VideoSecondBilling
	if sb == nil {
		return 0, nil, fmt.Errorf("missing frozen %s billing snapshot", label)
	}
	mode, _ := sb["billing_mode"].(string)
	if mode != "video_seconds" {
		return 0, nil, fmt.Errorf("unexpected %s billing mode %q", label, mode)
	}

	currency := bc.BillingCurrency
	if currency == "" {
		currency = "CNY"
	}
	var outRate, inRate float64
	if currency == "USD" {
		outRate, _ = klingBillingFloat64(sb["output_price_usd"])
		inRate, _ = klingBillingFloat64(sb["video_input_price_usd"])
	} else {
		outRate, _ = klingBillingFloat64(sb["output_price_cny"])
		inRate, _ = klingBillingFloat64(sb["video_input_price_cny"])
	}
	frozenOut, _ := klingBillingFloat64(sb["output_seconds"])
	frozenIn, _ := klingBillingFloat64(sb["input_video_seconds"])
	res, _ := sb["resolution"].(string)
	res = strings.ToLower(strings.TrimSpace(res))
	if outRate <= 0 || frozenOut <= 0 {
		return 0, nil, fmt.Errorf("missing frozen %s output price", label)
	}
	if result != nil {
		if got := strings.ToLower(strings.TrimSpace(result.BillingResolution)); got != "" {
			if res != "" && got != res {
				return 0, nil, fmt.Errorf("%s resolution mismatch: task=%s result=%s", label, res, got)
			}
			res = got
		}
	}
	if !common.StringsContains(allowedResolutions, res) {
		return 0, nil, fmt.Errorf("unpriced %s resolution %q", label, res)
	}

	isAutoDuration, _ := sb["is_auto_duration"].(bool)
	maxOut := maxOutputSeconds
	if !isAutoDuration && frozenOut > 0 && frozenOut < maxOut {
		maxOut = frozenOut
	}
	outSec := frozenOut
	if result != nil && result.BillableOutputSeconds != nil && *result.BillableOutputSeconds > 0 {
		outSec = *result.BillableOutputSeconds
	} else if result != nil && result.BillableSeconds > 0 && (result.BillableInputSeconds == nil || *result.BillableInputSeconds <= 0) {
		outSec = result.BillableSeconds
	}
	if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec <= 0 || outSec > maxOut+0.05 {
		return 0, nil, fmt.Errorf("invalid %s output duration %.2f", label, outSec)
	}
	if outSec > maxOut {
		outSec = maxOut
	}

	inSec := frozenIn
	if result != nil && result.BillableInputSeconds != nil && *result.BillableInputSeconds >= 0 {
		inSec = *result.BillableInputSeconds
	}
	if !math.IsNaN(inSec) && !math.IsInf(inSec, 0) && inSec > 0 {
		// Reference video input duration is billed per rounded-up second.
		inSec = math.Ceil(inSec - 1e-6)
	}
	if math.IsNaN(inSec) || math.IsInf(inSec, 0) || inSec < 0 || inSec > maxInputSeconds+0.05 {
		return 0, nil, fmt.Errorf("invalid %s input duration %.2f", label, inSec)
	}
	if inSec > maxInputSeconds {
		inSec = maxInputSeconds
	}
	if isAutoDuration && inSec > 0 && outSec+inSec > maxOutputSeconds+0.05 {
		return 0, nil, fmt.Errorf("invalid %s combined duration %.2f", label, outSec+inSec)
	}
	if inSec > 0 && inRate <= 0 {
		return 0, nil, fmt.Errorf("missing frozen %s video input rate", label)
	}

	totalSec := outSec + inSec
	cost := outSec*outRate + inSec*inRate
	groupRatio := bc.GroupRatio
	if groupRatio <= 0 {
		groupRatio = 1
	}
	quota := common.QuotaFromFloat(cost * common.QuotaPerUnit * groupRatio)
	receipt := map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          res,
		"output_seconds":      outSec,
		"input_video_seconds": inSec,
		"total_seconds":       totalSec,
		"currency":            currency,
	}
	if currency == "USD" {
		receipt["output_price_usd"] = outRate
		receipt["video_input_price_usd"] = inRate
		receipt["per_second_usd"] = outRate
	} else {
		receipt["output_price_cny"] = outRate
		receipt["video_input_price_cny"] = inRate
		receipt["per_second_cny"] = outRate
	}
	return quota, receipt, nil
}

func attachPixVerseV7VideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return
	}
	_, receipt, err := pixverseV7FinalQuota(task, result)
	if err != nil || receipt == nil {
		return
	}
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}

func attachVega15LiteVideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return
	}
	_, receipt, err := vega15LiteFinalQuota(task, result)
	if err != nil || receipt == nil {
		return
	}
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}
