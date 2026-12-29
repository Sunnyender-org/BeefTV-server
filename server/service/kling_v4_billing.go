package service

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	klingV4MaxOutputSeconds     = 30.0
	klingV45MaxOutputSeconds    = 45.0
	klingV4MaxInputVideoSeconds = 60.0
)

func isKlingV4Task(task *model.Task) bool {
	if task == nil || task.PrivateData.BillingContext == nil {
		return false
	}
	bc := task.PrivateData.BillingContext
	if bc.VideoSecondBilling != nil {
		if mode, _ := bc.VideoSecondBilling["billing_mode"].(string); mode == "kling_v4_seconds" {
			return true
		}
	}
	return constant.IsKlingV4VideoModel(bc.OriginModelName)
}

// klingV4FinalQuota settles Kling 4.0 / 4.0 Flash video tasks using only the
// frozen rates snapshotted into BillingContext at submission time and the
// actual upstream usage durations reported on completion.
func klingV4FinalQuota(task *model.Task, result *rc.TaskInfo) (int, map[string]any, error) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return 0, nil, fmt.Errorf("missing frozen Kling 4.0 billing context")
	}
	bc := task.PrivateData.BillingContext
	if !bc.PreConsumed {
		return 0, nil, nil
	}
	sb := bc.VideoSecondBilling
	if sb == nil {
		return 0, nil, fmt.Errorf("missing frozen Kling 4.0 billing snapshot")
	}
	mode, _ := sb["billing_mode"].(string)
	if mode != "kling_v4_seconds" {
		return 0, nil, fmt.Errorf("unexpected Kling 4.0 billing mode %q", mode)
	}

	frozenOutSec, _ := klingBillingFloat64(sb["output_seconds"])
	smartDuration, _ := sb["smart_duration"].(bool)
	outSec := frozenOutSec
	inSec, _ := klingBillingFloat64(sb["input_video_seconds"])
	if smartDuration && (result == nil || result.BillableOutputSeconds == nil || *result.BillableOutputSeconds <= 0) {
		return 0, nil, fmt.Errorf("missing actual output duration for Kling 4.0 smart-duration task")
	}
	if result != nil && result.BillableOutputSeconds != nil && *result.BillableOutputSeconds > 0 {
		outSec = *result.BillableOutputSeconds
	}
	if result != nil && result.BillableInputSeconds != nil && *result.BillableInputSeconds > 0 {
		inSec = *result.BillableInputSeconds
	}
	isVODKling := common.IsVODKlingUpstreamModel(task.Properties.UpstreamModelName)
	maxOut := klingV4MaxOutputSeconds
	if ratio_setting.IsKlingV45PreviewModel(bc.OriginModelName) {
		maxOut = klingV45MaxOutputSeconds
		// Kling 4.5 Preview does not accept video input references; output-only pricing always applies.
		inSec = 0
	} else if ratio_setting.IsKlingV4FlashModel(bc.OriginModelName) && !isVODKling {
		maxOut = 20.0
	}
	// On keyframe-only Tencent VOD Kling routes (no video-edit duration override),
	// cap provider-reported duration against the frozen requested duration so an
	// omitted or malformed upstream echo can never bill above the pre-reserved cap.
	if isVODKling && !smartDuration && frozenOutSec > 0 && frozenOutSec < maxOut {
		maxOut = frozenOutSec
	}
	if outSec <= 0 || outSec > maxOut+0.05 || math.IsNaN(outSec) || math.IsInf(outSec, 0) {
		return 0, nil, fmt.Errorf("invalid Kling 4.0 output duration %.2f", outSec)
	}
	if inSec < 0 || inSec > klingV4MaxInputVideoSeconds+0.05 || math.IsNaN(inSec) || math.IsInf(inSec, 0) {
		return 0, nil, fmt.Errorf("invalid Kling 4.0 input duration %.2f", inSec)
	}

	currency := bc.BillingCurrency
	if currency == "" {
		currency = "CNY"
	}
	var outRate, inRate, hdrRate float64
	if currency == "USD" {
		outRate, _ = klingBillingFloat64(sb["output_price_usd"])
		inRate, _ = klingBillingFloat64(sb["video_input_price_usd"])
		hdrRate, _ = klingBillingFloat64(sb["hdr_price_usd"])
	} else {
		outRate, _ = klingBillingFloat64(sb["output_price_cny"])
		inRate, _ = klingBillingFloat64(sb["video_input_price_cny"])
		hdrRate, _ = klingBillingFloat64(sb["hdr_price_cny"])
	}
	dr, _ := sb["dynamic_range"].(string)
	res, _ := sb["resolution"].(string)

	var totalSec, cost float64
	if inSec > 0 {
		if inRate <= 0 || math.IsNaN(inRate) || math.IsInf(inRate, 0) {
			return 0, nil, fmt.Errorf("missing frozen Kling 4.0 video input rate")
		}
		totalSec = math.Max(outSec*2, inSec+outSec)
		cost = totalSec * inRate
	} else {
		if outRate <= 0 || math.IsNaN(outRate) || math.IsInf(outRate, 0) {
			return 0, nil, fmt.Errorf("missing frozen Kling 4.0 output rate")
		}
		totalSec = outSec
		cost = outSec * outRate
	}
	if dr == "hdr" {
		if hdrRate <= 0 || math.IsNaN(hdrRate) || math.IsInf(hdrRate, 0) {
			return 0, nil, fmt.Errorf("missing frozen Kling 4.0 HDR rate")
		}
		cost += outSec * hdrRate
	}

	groupRatio := bc.GroupRatio
	if groupRatio <= 0 {
		groupRatio = 1
	}
	quota := common.QuotaFromFloat(cost * common.QuotaPerUnit * groupRatio)
	receipt := map[string]any{
		"billing_mode":        "kling_v4_seconds",
		"resolution":          res,
		"dynamic_range":       dr,
		"output_seconds":      outSec,
		"input_video_seconds": inSec,
		"total_seconds":       totalSec,
		"currency":            currency,
	}
	if currency == "USD" {
		receipt["output_price_usd"] = outRate
		receipt["video_input_price_usd"] = inRate
		receipt["hdr_price_usd"] = hdrRate
		receipt["per_second_usd"] = cost / outSec
		receipt["settled_amount_usd"] = cost
	} else {
		receipt["output_price_cny"] = outRate
		receipt["video_input_price_cny"] = inRate
		receipt["hdr_price_cny"] = hdrRate
		receipt["per_second_cny"] = cost / outSec
		receipt["settled_amount_cny"] = cost
	}
	return quota, receipt, nil
}

func attachKlingV4VideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return
	}
	_, receipt, err := klingV4FinalQuota(task, result)
	if err != nil || receipt == nil {
		return
	}
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}

func klingBillingFloat64(v any) (float64, bool) {
	switch typed := v.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		f, err := typed.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}
