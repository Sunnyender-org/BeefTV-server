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
	return task != nil && task.PrivateData.BillingContext != nil && (task.PrivateData.BillingContext.OriginModelName == ratio_setting.Wan3VideoModel || task.Properties.UpstreamModelName == ratio_setting.Wan3VideoModel)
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
	rawUnitPrice, ok := model.Wan3UnitPriceRaw(bc, result.BillingResolution)
	if !ok {
		return 0, fmt.Errorf("Wan 3 task has no frozen price")
	}
	return common.QuotaFromFloat(rawUnitPrice * result.BillableSeconds * common.QuotaPerUnit), nil
}

func attachWan3VideoSecondBilling(task *model.Task, result *rc.TaskInfo, actualQuota int) {
	if task == nil || result == nil || task.PrivateData.BillingContext == nil {
		return
	}
	receipt := model.BuildWan3VideoSecondBilling(
		task.PrivateData.BillingContext,
		task.PrivateData.WalletMarket,
		result.BillingResolution,
		result.BillableSeconds,
		result.BillableOutputSeconds,
		result.BillableInputSeconds,
	)
	mergeTaskVideoSecondBilling(task, receipt, actualQuota)
}
