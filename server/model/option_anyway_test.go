package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/stretchr/testify/require"
)

func TestLoadOptionsAppliesAnywayConfigurationAsOneValidatedSnapshot(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Option{}))
	previousConfig := setting.GetGlobalAnywayConfiguration()
	common.OptionMapRWMutex.Lock()
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	require.NoError(t, DB.Where("key LIKE ?", "GlobalAnyway%").Delete(&Option{}).Error)
	t.Cleanup(func() {
		setting.ApplyGlobalAnywayConfiguration(previousConfig)
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		common.OptionMapRWMutex.Unlock()
		_ = DB.Where("key LIKE ?", "GlobalAnyway%").Delete(&Option{}).Error
	})

	options := []Option{
		{Key: "GlobalAnywayEnabled", Value: "true"},
		{Key: "GlobalAnywayFlexibleAmount", Value: "true"},
		{Key: "GlobalAnywayMerchantAPIKey", Value: "ak_fixture"},
		{Key: "GlobalAnywayCredit10ProductID", Value: "PRD_FIXTURE"},
		{Key: "GlobalAnywayCredit10PaymentLinkID", Value: "PL_FIXTURE"},
		{Key: "GlobalAnywayCredit10PaymentLink", Value: "https://app.anyway.sh/pay/PL_FIXTURE"},
	}
	require.NoError(t, DB.Create(&options).Error)
	loadOptionsFromDatabase()
	expected := previousConfig
	expected.Enabled = true
	expected.FlexibleAmount = true
	expected.MerchantAPIKey = "ak_fixture"
	expected.ProductID = "PRD_FIXTURE"
	expected.PaymentLinkID = "PL_FIXTURE"
	expected.PaymentLink = "https://app.anyway.sh/pay/PL_FIXTURE"
	require.Equal(t, expected, setting.GetGlobalAnywayConfiguration())

	baseline := setting.GetGlobalAnywayConfiguration()
	require.NoError(t, DB.Model(&Option{}).
		Where("key = ?", "GlobalAnywayCredit10ProductID").
		Update("value", "broken").Error)
	loadOptionsFromDatabase()
	require.Equal(t, baseline, setting.GetGlobalAnywayConfiguration(), "one invalid field must reject the whole snapshot")
}
