package service

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"math"
	"strconv"
)

const SelfHostedUpscaleBillingMode = "selfhosted_fixed_cny"

func isSelfHostedUpscaleTask(task *model.Task) bool {
	if task == nil || task.Platform != constant.TaskPlatformFalUpscale {
		return false
	}
	bc := task.PrivateData.BillingContext
	return bc != nil && bc.VideoSecondBilling != nil && bc.VideoSecondBilling["billing_mode"] == SelfHostedUpscaleBillingMode
}

func isFalInvoiceTask(task *model.Task) bool {
	if task == nil {
		return false
	}
	bc := task.PrivateData.BillingContext
	return (task.Platform == constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)) || task.Platform == constant.TaskPlatformFalUpscale) && bc != nil && bc.VideoSecondBilling["billing_mode"] == "fal_invoice"
}

func falInvoiceFinalQuota(task *model.Task, result *relaycommon.TaskInfo) (int, error) {
	if result == nil || result.SupplierInvoiceNanoUSD == nil || result.TaskID != task.GetUpstreamTaskID() {
		return 0, fmt.Errorf("fal task is missing its monetary invoice")
	}
	billing := task.PrivateData.BillingContext.VideoSecondBilling
	if task.PrivateData.BillingContext.BillingCurrency != "CNY" {
		return 0, fmt.Errorf("fal invoice requires a CNY wallet snapshot")
	}
	fx, _ := billing["usd_cny"].(float64)
	markup, _ := billing["markup"].(float64)
	// Keep historical 1.5 snapshots; the new 2x rate belongs only to Topaz.
	if markup != 1.5 && !(task.Platform == constant.TaskPlatformFalUpscale && markup == ratio_setting.FalUpscaleMarkup) {
		return 0, fmt.Errorf("invalid fal task markup snapshot")
	}
	cny, err := (FalInvoice{NanoUSD: *result.SupplierInvoiceNanoUSD, Rows: 1}).SellCNY(fx, markup)
	if err != nil {
		return 0, err
	}
	quota := cny * common.QuotaPerUnit
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota > float64(math.MaxInt) {
		return 0, fmt.Errorf("fal invoice exceeds quota limits")
	}
	return common.QuotaFromFloat(quota), nil
}
