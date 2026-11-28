package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestQuotaToOpenAIBillingAmountUsesCustomCurrencyRate(t *testing.T) {
	generalSetting := operation_setting.GetGeneralSetting()
	prevDisplayType := generalSetting.QuotaDisplayType
	prevCustomRate := generalSetting.CustomCurrencyExchangeRate
	prevQuotaPerUnit := common.QuotaPerUnit
	prevUSDExchangeRate := operation_setting.USDExchangeRate
	defer func() {
		generalSetting.QuotaDisplayType = prevDisplayType
		generalSetting.CustomCurrencyExchangeRate = prevCustomRate
		common.QuotaPerUnit = prevQuotaPerUnit
		operation_setting.USDExchangeRate = prevUSDExchangeRate
	}()

	common.QuotaPerUnit = 500000
	operation_setting.USDExchangeRate = 6.7814
	quota := int(100 * common.QuotaPerUnit)

	generalSetting.QuotaDisplayType = operation_setting.QuotaDisplayTypeCustom
	generalSetting.CustomCurrencyExchangeRate = 1
	require.InDelta(t, 100, quotaToOpenAIBillingAmount(quota), 0.000001)

	generalSetting.QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	require.InDelta(t, 678.14, quotaToOpenAIBillingAmount(quota), 0.000001)
}
