package service

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"math"
	"slices"
)

func isWan3Task(task *model.Task) bool {
	return task != nil && task.PrivateData.BillingContext != nil && (ratio_setting.IsAliOmniVideoModel(task.PrivateData.BillingContext.OriginModelName) || ratio_setting.IsAliOmniVideoModel(task.Properties.UpstreamModelName))
}

// ResolveWan3PrimeDowngradeModelPrice snapshots the frozen standard-rate base
// price (480p per second) in the same pricebook/market at submission time so a
// prime task (wan3.0-video-prime or happywan-prime) that upstream downgrades to
// its standard counterpart settles at the lower rate without consulting mutable
// pricebooks during polling.
func ResolveWan3PrimeDowngradeModelPrice(pricebookID string, info *rc.RelayInfo) float64 {
	if info == nil || info.PriceData.ModelPrice <= 0 {
		return 0
	}
	target := ratio_setting.AliOmniDowngradeTarget(info.OriginModelName)
	if target == "" {
		return 0
	}
	var candidate float64
	switch pricebookID {
	case ratio_setting.EnterpriseCNYPricebookID:
		if p, ok, _, _ := ratio_setting.ResolveEnterpriseCNYPriceSnapshot(target); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	case ratio_setting.WorkBuddyCNYPricebookID:
		if p, ok := ratio_setting.ResolveWorkBuddyCNYModelPrice(target); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	case ratio_setting.GlobalUSDPricebookID:
		if p, ok := ratio_setting.ResolveGlobalUSDModelPrice(target); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	default:
		if p, ok := ratio_setting.GetModelPrice(target, false); ok {
			candidate = p
		}
	}
	if candidate > 0 && !math.IsNaN(candidate) && !math.IsInf(candidate, 0) && candidate < info.PriceData.ModelPrice {
		return candidate
	}
	return 0
}

// USD and CNY base prices and group factors are frozen at submission. Do not
// consult current configuration or derive a wallet from the resource group.
func wan3FinalQuota(task *model.Task, result *rc.TaskInfo) (int, error) {
	if result == nil || math.IsNaN(result.BillableSeconds) || math.IsInf(result.BillableSeconds, 0) || result.BillableSeconds <= 0 {
		return 0, fmt.Errorf("successful Ali video task is missing valid billable seconds")
	}
	bc := task.PrivateData.BillingContext
	maxBillable := ratio_setting.AliOmniMaxBillableSeconds(bc.OriginModelName)
	if result.BillableSeconds > float64(maxBillable) {
		return 0, fmt.Errorf("successful Ali video task billable seconds %.2f exceeds cap %d", result.BillableSeconds, maxBillable)
	}
	if _, ok := ratio_setting.AliOmniResolutionRatio(bc.OriginModelName, result.BillingResolution); !ok {
		return 0, fmt.Errorf("successful Ali video task has unpriced resolution")
	}
	dr, okDR := model.ResolveAliOmniDynamicRangeForBilling(bc, result.BillingResolution, result.BillingDynamicRange)
	if !okDR {
		return 0, fmt.Errorf("successful Ali video task has invalid dynamic_range")
	}
	if math.Abs(ratio_setting.AliOmniInputVideoRatio(bc.OriginModelName)-1.0) > 1e-9 &&
		slices.Contains(task.PrivateData.ReferenceMediaKinds, "video") &&
		result.BillableOutputSeconds == nil {
		return 0, fmt.Errorf("successful split-rate Ali video task with reference video is missing split usage durations")
	}
	totalCost, _, _, _, ok := model.AliOmniCostRawWithDynamicRange(
		bc,
		result.BillingResolution,
		dr,
		result.ServedModel,
		result.BillableSeconds,
		result.BillableOutputSeconds,
		result.BillableInputSeconds,
	)
	if !ok {
		return 0, fmt.Errorf("Ali video task has invalid split usage or no frozen price")
	}
	return common.QuotaFromFloat(totalCost * common.QuotaPerUnit), nil
}

func attachWan3VideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || result == nil || task.PrivateData.BillingContext == nil {
		return
	}
	receipt := model.BuildWan3VideoSecondBillingForServedModelWithDynamicRange(
		task.PrivateData.BillingContext,
		task.PrivateData.WalletMarket,
		result.BillingResolution,
		result.BillingDynamicRange,
		result.ServedModel,
		result.BillableSeconds,
		result.BillableOutputSeconds,
		result.BillableInputSeconds,
	)
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}
