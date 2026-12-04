package service

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"math"
)

func isWan3Task(task *model.Task) bool {
	return task != nil && task.PrivateData.BillingContext != nil && (ratio_setting.IsWan3VideoModel(task.PrivateData.BillingContext.OriginModelName) || ratio_setting.IsWan3VideoModel(task.Properties.UpstreamModelName))
}

// ResolveWan3PrimeDowngradeModelPrice snapshots the frozen standard-rate
// wan3.0-video base price (480p per second) in the same pricebook/market at
// submission time so a wan3.0-video-prime task that upstream downgrades to
// wan3.0-video (usage.served_model == "wan3.0-video") settles at the lower
// standard rate without consulting mutable pricebooks during polling.
func ResolveWan3PrimeDowngradeModelPrice(pricebookID string, info *rc.RelayInfo) float64 {
	if info == nil || info.OriginModelName != ratio_setting.Wan3VideoPrimeModel || info.PriceData.ModelPrice <= 0 {
		return 0
	}
	var candidate float64
	switch pricebookID {
	case ratio_setting.EnterpriseCNYPricebookID:
		if p, ok, _, _ := ratio_setting.ResolveEnterpriseCNYPriceSnapshot(ratio_setting.Wan3VideoModel); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	case ratio_setting.WorkBuddyCNYPricebookID:
		if p, ok := ratio_setting.ResolveWorkBuddyCNYModelPrice(ratio_setting.Wan3VideoModel); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	case ratio_setting.GlobalUSDPricebookID:
		if p, ok := ratio_setting.ResolveGlobalUSDModelPrice(ratio_setting.Wan3VideoModel); ok && p.UsePrice {
			candidate = p.ModelPrice
		}
	default:
		if p, ok := ratio_setting.GetModelPrice(ratio_setting.Wan3VideoModel, false); ok {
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
		return 0, fmt.Errorf("successful Wan 3 task is missing valid billable seconds")
	}
	if result.BillableSeconds > float64(ratio_setting.Wan3MaxBillableSeconds) {
		return 0, fmt.Errorf("successful Wan 3 task billable seconds %.2f exceeds cap %d", result.BillableSeconds, ratio_setting.Wan3MaxBillableSeconds)
	}
	if _, ok := ratio_setting.Wan3ResolutionRatio(result.BillingResolution); !ok {
		return 0, fmt.Errorf("successful Wan 3 task has unpriced resolution")
	}
	bc := task.PrivateData.BillingContext
	rawUnitPrice, ok := model.Wan3UnitPriceRawForServedModel(bc, result.BillingResolution, result.ServedModel)
	if !ok {
		return 0, fmt.Errorf("Wan 3 task has no frozen price")
	}
	return common.QuotaFromFloat(rawUnitPrice * result.BillableSeconds * common.QuotaPerUnit), nil
}

func attachWan3VideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || result == nil || task.PrivateData.BillingContext == nil {
		return
	}
	receipt := model.BuildWan3VideoSecondBillingForServedModel(
		task.PrivateData.BillingContext,
		task.PrivateData.WalletMarket,
		result.BillingResolution,
		result.ServedModel,
		result.BillableSeconds,
		result.BillableOutputSeconds,
		result.BillableInputSeconds,
	)
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}
