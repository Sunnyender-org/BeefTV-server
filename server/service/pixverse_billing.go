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

func isPixVerseV7Task(task *model.Task) bool {
	if task == nil || task.PrivateData.BillingContext == nil {
		return false
	}
	bc := task.PrivateData.BillingContext
	return constant.IsPixVerseV7Model(bc.OriginModelName) ||
		common.IsVODPixVerseUpstreamModel(bc.OriginModelName) ||
		common.IsVODPixVerseUpstreamModel(task.Properties.UpstreamModelName)
}

// pixverseV7FinalQuota settles a PixVerse V7 video task from frozen submission
// rates and the actual output / reference-video input seconds reported upstream.
// Billing is additive: output_seconds * output_rate + input_seconds * input_rate.
func pixverseV7FinalQuota(task *model.Task, result *rc.TaskInfo) (int, map[string]any, error) {
	if task == nil || task.PrivateData.BillingContext == nil {
		return 0, nil, fmt.Errorf("missing frozen PixVerse V7 billing context")
	}
	bc := task.PrivateData.BillingContext
	if !bc.PreConsumed {
		return 0, nil, nil
	}
	sb := bc.VideoSecondBilling
	if sb == nil {
		return 0, nil, fmt.Errorf("missing frozen PixVerse V7 billing snapshot")
	}
	mode, _ := sb["billing_mode"].(string)
	if mode != "video_seconds" {
		return 0, nil, fmt.Errorf("unexpected PixVerse V7 billing mode %q", mode)
	}

	outRate, _ := klingBillingFloat64(sb["output_price_cny"])
	inRate, _ := klingBillingFloat64(sb["video_input_price_cny"])
	frozenOut, _ := klingBillingFloat64(sb["output_seconds"])
	frozenIn, _ := klingBillingFloat64(sb["input_video_seconds"])
	res, _ := sb["resolution"].(string)
	res = strings.ToLower(strings.TrimSpace(res))
	if outRate <= 0 || frozenOut <= 0 {
		return 0, nil, fmt.Errorf("missing frozen PixVerse V7 output price")
	}
	if result != nil {
		if got := strings.ToLower(strings.TrimSpace(result.BillingResolution)); got != "" {
			if res != "" && got != res {
				return 0, nil, fmt.Errorf("PixVerse V7 resolution mismatch: task=%s result=%s", res, got)
			}
			res = got
		}
	}
	if !common.StringsContains([]string{"480p", "720p", "1080p", "2k"}, res) {
		return 0, nil, fmt.Errorf("unpriced PixVerse V7 resolution %q", res)
	}

	maxOut := pixVerseV7MaxOutputSeconds
	if frozenOut > 0 && frozenOut < maxOut {
		maxOut = frozenOut
	}
	outSec := frozenOut
	if result != nil && result.BillableOutputSeconds != nil && *result.BillableOutputSeconds > 0 {
		outSec = *result.BillableOutputSeconds
	} else if result != nil && result.BillableSeconds > 0 && (result.BillableInputSeconds == nil || *result.BillableInputSeconds <= 0) {
		outSec = result.BillableSeconds
	}
	if math.IsNaN(outSec) || math.IsInf(outSec, 0) || outSec <= 0 || outSec > maxOut+0.05 {
		return 0, nil, fmt.Errorf("invalid PixVerse V7 output duration %.2f", outSec)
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
	if math.IsNaN(inSec) || math.IsInf(inSec, 0) || inSec < 0 || inSec > pixVerseV7MaxInputVideoSeconds+0.05 {
		return 0, nil, fmt.Errorf("invalid PixVerse V7 input duration %.2f", inSec)
	}
	if inSec > pixVerseV7MaxInputVideoSeconds {
		inSec = pixVerseV7MaxInputVideoSeconds
	}
	if inSec > 0 && inRate <= 0 {
		return 0, nil, fmt.Errorf("missing frozen PixVerse V7 video input rate")
	}

	totalSec := outSec + inSec
	cost := outSec*outRate + inSec*inRate
	groupRatio := bc.GroupRatio
	if groupRatio <= 0 {
		groupRatio = 1
	}
	quota := common.QuotaFromFloat(cost * common.QuotaPerUnit * groupRatio)
	receipt := map[string]any{
		"billing_mode":          "video_seconds",
		"resolution":            res,
		"output_seconds":        outSec,
		"input_video_seconds":   inSec,
		"total_seconds":         totalSec,
		"output_price_cny":      outRate,
		"video_input_price_cny": inRate,
		"per_second_cny":        outRate,
		"currency":              "CNY",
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
