package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSelfHostedUpscaleEnterprisePricingAndCapabilities(t *testing.T) {
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	prevGroupJSON, err := common.Marshal(ratio_setting.GetGroupRatioCopy())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevBook))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(prevGroupJSON)))
	})

	groups := ratio_setting.GetGroupRatioCopy()
	groups[ratio_setting.EnterpriseBillingGroup] = 1
	nextGroupJSON, err := common.Marshal(groups)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(string(nextGroupJSON)))

	// 1. Default pricing works even when EnterpriseCNYPricebook is enabled without explicit entries.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"gpt-5.6-sol":{"input_cny":10,"output_cny":30,"cache_read_cny":0,"cache_write_cny":0}}`))
	for _, spec := range ratio_setting.SelfHostedUpscaleModels() {
		grp, ok := ratio_setting.EnterprisePricedModelSourceGroup(spec.ID)
		require.True(t, ok, spec.ID)
		require.Equal(t, ratio_setting.EnterpriseBillingGroup, grp)
	}

	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: ratio_setting.FlashVSRPlusBeefTV},
		{ModelName: ratio_setting.SeedVR2BeefTV},
	})
	require.Len(t, rows, 2)
	require.Equal(t, "per_request", rows[0].Mode)
	require.Nil(t, rows[0].InvoiceBilling)
	require.InDelta(t, 0.05, rows[0].PerSecond["1080p"], 1e-9)
	require.InDelta(t, 0.08, rows[0].PerSecond["2k"], 1e-9)
	require.InDelta(t, 0.15, rows[0].PerSecond["4k"], 1e-9)

	require.Equal(t, "per_request", rows[1].Mode)
	require.Nil(t, rows[1].InvoiceBilling)
	require.NotNil(t, rows[1].PerRequest)
	require.InDelta(t, 0.08, *rows[1].PerRequest, 1e-9)

	// 2. VideoPricing override works cleanly without VideoModelCatalog and updates displayed & billed rates.
	overrideJSON := `{"flashvsr-plus-beeftv":{"video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.06},"2k":{"output":0.10},"4k":{"output":0.18}}}},"seedvr2-beeftv":{"fixed_cny":0.07}}`
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(overrideJSON))
	grp, ok := ratio_setting.EnterprisePricedModelSourceGroup(ratio_setting.FlashVSRPlusBeefTV)
	require.True(t, ok)
	require.Equal(t, ratio_setting.EnterpriseBillingGroup, grp)
	rows2 := enterprisePriceRows([]model.Pricing{
		{ModelName: ratio_setting.FlashVSRPlusBeefTV},
		{ModelName: ratio_setting.SeedVR2BeefTV},
	})
	require.Len(t, rows2, 2)
	require.InDelta(t, 0.06, rows2[0].PerSecond["1080p"], 1e-9)
	require.InDelta(t, 0.10, rows2[0].PerSecond["2k"], 1e-9)
	require.InDelta(t, 0.18, rows2[0].PerSecond["4k"], 1e-9)
	require.InDelta(t, 0.07, *rows2[1].PerRequest, 1e-9)

	// 3. buildGroupPriceRow never misclassifies self-hosted models as Topaz InvoiceBilling.
	groupRow, ok := buildGroupPriceRow(model.Pricing{ModelName: ratio_setting.FlashVSRPlusBeefTV}, ratio_setting.EnterpriseBillingGroup, nil, true)
	require.True(t, ok)
	require.Nil(t, groupRow.InvoiceBilling)
	require.InDelta(t, 0.06, groupRow.PerSecond["1080p"], 1e-9)

	groupImgRow, ok := buildGroupPriceRow(model.Pricing{ModelName: ratio_setting.SeedVR2BeefTV}, ratio_setting.EnterpriseBillingGroup, nil, true)
	require.True(t, ok)
	require.Nil(t, groupImgRow.InvoiceBilling)
	require.NotNil(t, groupImgRow.PerRequest)
	require.InDelta(t, 0.07, *groupImgRow.PerRequest, 1e-9)

	// 4. Capability metadata exposes 60s max video duration for flashvsr-plus-beeftv.
	fSpec, ok := ratio_setting.FalUpscaleForModel(ratio_setting.FlashVSRPlusBeefTV)
	require.True(t, ok)
	meta := upscaleModelMetadata(fSpec)
	require.Equal(t, 60, meta.MaxVideoSeconds)
	require.Equal(t, "selfhosted_fixed_cny", meta.BillingMode)
}
