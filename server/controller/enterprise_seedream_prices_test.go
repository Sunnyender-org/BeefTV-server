package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseSeedreamPricesUseConfiguredTiersAndOfficialReference(t *testing.T) {
	oldBook, oldFX := ratio_setting.EnterpriseCNYPricebookJSON(), operation_setting.USDExchangeRate
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		operation_setting.USDExchangeRate = oldFX
	})
	operation_setting.USDExchangeRate = 6.7814
	book := map[string]map[string]float64{}
	catalog := []model.Pricing{}
	for name, usd := range map[string]float64{
		"dola-seedream-5-5-261028":       .035,
		"dola-seedream-5-0-pro-260628":   .09,
		"dola-seedream-5-0-flash-260915": .018,
		"seedream-5-0-260128":            .035,
		"seedream-4-5-251128":            .04,
		"seedream-4-0-250828":            .03,
	} {
		sell := usd * .3 * operation_setting.USDExchangeRate
		book[name+"/standard/2K"] = map[string]float64{"fixed_cny": sell}
		catalog = append(catalog, model.Pricing{ModelName: name, QuotaType: 1, ModelPrice: 999})
	}
	low, layer, reference := .0915489, .0915489, .00610326
	book["dola-seedream-5-0-pro-260628/standard/1K"] = map[string]float64{"fixed_cny": low}
	book["dola-seedream-5-0-pro-260628/layers/2K"] = map[string]float64{"fixed_cny": layer}
	book["dola-seedream-5-0-pro-260628/reference"] = map[string]float64{"fixed_cny": reference}
	v55Low, v55High, v55Ref := .02*.3*operation_setting.USDExchangeRate, .035*.3*operation_setting.USDExchangeRate, .008*.3*operation_setting.USDExchangeRate
	book["dola-seedream-5-5-261028/standard/1K"] = map[string]float64{"fixed_cny": v55Low}
	book["dola-seedream-5-5-261028/layers/1K"] = map[string]float64{"fixed_cny": v55Low}
	book["dola-seedream-5-5-261028/layers/2K"] = map[string]float64{"fixed_cny": v55High}
	book["dola-seedream-5-5-261028/reference"] = map[string]float64{"fixed_cny": v55Ref}
	raw, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(raw)))
	rows := enterprisePriceRows(catalog)
	require.Len(t, rows, 6)
	for _, row := range rows {
		require.Equal(t, "image", row.DisplayKind)
		require.Equal(t, "per_request", row.Mode)
		require.NotNil(t, row.ImagePriceTable)
		require.Equal(t, row.ImagePriceTable.Output["standard"]["2K"], *row.PerRequest)
		require.InDelta(t, .3, row.OfficialPriceRatios["每张图像"], 1e-12)
		require.Equal(t, "https://docs.byteplus.com/en/docs/ModelArk/model-pricing", row.OfficialSource)
		if row.ModelName == "dola-seedream-5-5-261028" {
			require.Equal(t, v55Ref, *row.ImagePriceTable.Reference)
			require.NotNil(t, row.ImagePriceTable.FreeReferenceImages)
			require.Equal(t, 0, *row.ImagePriceTable.FreeReferenceImages)
			require.Equal(t, int64(2601123), row.ImagePriceTable.LowTierMaxPixels)
			require.Equal(t, 0, row.FreeReferenceImages)
			require.Equal(t, v55Low, row.ImagePriceTable.Output["layers"]["1K"])
			require.Equal(t, v55High, row.ImagePriceTable.Output["layers"]["2K"])
			require.Contains(t, row.Note, "自第一张起")
		} else if row.ModelName == "dola-seedream-5-0-pro-260628" {
			require.Equal(t, reference, *row.ImagePriceTable.Reference)
			require.NotNil(t, row.ImagePriceTable.FreeReferenceImages)
			require.Equal(t, 1, *row.ImagePriceTable.FreeReferenceImages)
			require.Equal(t, int64(2610000), row.ImagePriceTable.LowTierMaxPixels)
			require.Equal(t, 1, row.FreeReferenceImages)
			require.Equal(t, layer, row.ImagePriceTable.Output["layers"]["2K"])
			require.Contains(t, row.Note, "第一张参考图免费")
		} else {
			require.Zero(t, *row.ImagePriceTable.Reference)
			require.Nil(t, row.ImagePriceTable.FreeReferenceImages)
			require.Zero(t, row.ImagePriceTable.LowTierMaxPixels)
			require.Contains(t, row.Note, "参考图免费")
		}
	}
	// Display follows a changed sell price; it must not hard-code the launch discount.
	sell := .09 * .5 * operation_setting.USDExchangeRate
	row := enterpriseModelPrice{ModelName: "dola-seedream-5-0-pro-260628", PerRequest: &sell}
	attachOfficialComparison(&row, nil)
	require.InDelta(t, .5, row.OfficialPriceRatios["每张图像"], 1e-12)
	row.PerRequest = nil
	row.OfficialPriceRatios = nil
	attachOfficialComparison(&row, nil)
	require.Nil(t, row.OfficialPriceRatios)
}
