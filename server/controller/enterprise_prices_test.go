package controller

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestEnterpriseDisplayKindSeparatesAudioFromImages(t *testing.T) {
	require.Equal(t, "audio", enterpriseDisplayKind("minimax-music-v3.0", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "audio", enterpriseDisplayKind("minimax-speech-2.8-hd", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "audio", enterpriseDisplayKind("seed-audio-1.0", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "audio", enterpriseDisplayKind("hy-asr-3.0-preview", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "image", enterpriseDisplayKind("gpt-image-2", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "image", enterpriseDisplayKind("hy-image-v3", enterpriseModelPrice{Mode: "per_request"}))
	require.Equal(t, "text", enterpriseDisplayKind("claude-sonnet-4-6", enterpriseModelPrice{Mode: "tokens"}))
	require.Equal(t, "video", enterpriseDisplayKind("seedance-2.0", enterpriseModelPrice{Mode: "video_tokens"}))
}

func TestEnterprisePricesProjectTokenAndVideoUnits(t *testing.T) {
	cache := 0.1
	rows := enterprisePriceRows([]model.Pricing{{ModelName: "example-text", ModelRatio: 1, CompletionRatio: 3, CacheRatio: &cache}, {ModelName: "example-video", GroupVideoSecondPrices: map[string]ratio_setting.TokenBoxVideoPrice{"enterprise": {Output720p: 1, Output1080p: 2, Input720p: .1, Input1080p: .2}}}, {ModelName: "example-token-video", GroupVideoTokenPrices: map[string][]ratio_setting.VideoTokenRate{"enterprise": {{Resolution: "720p", InputCNY: 1, OutputCNY: 2}}}}})
	require.Equal(t, 2.0, *rows[0].Input)
	require.Equal(t, 6.0, *rows[0].Output)
	require.InDelta(t, .2, *rows[0].CacheRead, .000001)
	require.Equal(t, 2.0, rows[1].PerSecond["1080p"])
	require.Equal(t, .2, rows[1].VideoInputPerSecond["1080p"])
	require.Equal(t, "video_tokens", rows[2].Mode)
	require.Nil(t, rows[2].PerRequest)
	require.Equal(t, videoTokenReferencePricingNote, rows[2].Note)
}

func TestEnterprisePricesAttachOfficialDiscountAndSeedanceSeconds(t *testing.T) {
	rows := enterprisePriceRows([]model.Pricing{
		{
			ModelName:       "claude-fable-5",
			ModelRatio:      5,
			CompletionRatio: 5,
		},
		{
			ModelName: "seedance-2.0",
			GroupVideoTokenPrices: map[string][]ratio_setting.VideoTokenRate{
				"enterprise": {{Resolution: "720p", InputCNY: 22.4, OutputCNY: 36.8}},
				"seedance":   {{Resolution: "720p", InputCNY: 22.4, OutputCNY: 36.8}},
			},
		},
	})
	require.Len(t, rows, 2)
	if rows[0].OfficialPriceRatios == nil {
		t.Fatal("expected official token ratios for claude-fable-5")
	}
	require.NotEmpty(t, rows[1].VideoOfficial)
	fact := rows[1].VideoOfficial[0]
	require.Equal(t, "720p", fact.Resolution)
	require.NotNil(t, fact.OutputRatio)
	require.InDelta(t, 0.8, *fact.OutputRatio, 0.000001)
	require.NotNil(t, fact.InputRatio)
	require.InDelta(t, 0.8, *fact.InputRatio, 0.000001)
	require.NotNil(t, fact.OutputPerSecondCNY)
	require.InDelta(t, 0.79488, *fact.OutputPerSecondCNY, 0.000001)
	require.NotNil(t, fact.InputPerSecondCNY)
	require.InDelta(t, 0.48384, *fact.InputPerSecondCNY, 0.000001)
}

func TestEnterprisePricesShowUpscalingAsInvoiceBilling(t *testing.T) {
	old := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(old)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"topaz-standard-v2":{"fixed_cny":27.1256},
		"topaz-wonder-3.5":{"fixed_cny":27.1256},
		"topaz-proteus":{"fixed_cny":27.1256},
		"topaz-starlight-fast-2":{"fixed_cny":27.1256}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "topaz-standard-v2", QuotaType: 1, ModelPrice: 0.05},
		{ModelName: "topaz-proteus", QuotaType: 1, ModelPrice: 0.05},
	})
	require.Len(t, rows, 2)
	for _, row := range rows {
		require.Nil(t, row.PerRequest, row.ModelName)
		require.Equal(t, "upscale", row.DisplayKind, row.ModelName)
		require.NotNil(t, row.InvoiceBilling, row.ModelName)
		require.NotNil(t, row.InvoiceBilling.ReservationCNY, row.ModelName)
		require.InDelta(t, 27.1256, *row.InvoiceBilling.ReservationCNY, 1e-9)
	}
	require.Equal(t, "image", rows[0].InvoiceBilling.MediaType)
	require.Equal(t, "video", rows[1].InvoiceBilling.MediaType)
	payload, err := json.Marshal(rows[0])
	require.NoError(t, err)
	require.Contains(t, string(payload), `"invoice_billing":{"media_type":"image","reservation_cny":27.1256}`)
	require.NotContains(t, string(payload), `"per_request_cny"`)
}

func TestEnterpriseWan3PricesAreSecondsAtSavedDiscount(t *testing.T) {
	old := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(old)) })
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{"wan3.0-video":{"fixed_cny":0.305163}}`))
	rows := enterprisePriceRows([]model.Pricing{{ModelName: "wan3.0-video", QuotaType: 1, ModelPrice: 0.05}})
	require.Len(t, rows, 1)
	require.Nil(t, rows[0].PerRequest)
	require.InDelta(t, 0.305163, rows[0].PerSecond["480p"], 1e-9)
	require.InDelta(t, 0.610326, rows[0].PerSecond["720p"], 1e-9)
	require.InDelta(t, 1.220652, rows[0].PerSecond["1080p"], 1e-9)
	require.Equal(t, "video", rows[0].DisplayKind)
}

func TestEnterpriseVideoTokenPricingNoteRequiresReferenceRate(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
	})
	fast := ratio_setting.VideoTemplate("seedance")
	fast.ID, fast.Label = "seedance-2.0-fast", "Seedance 2.0 Fast"
	fast.Resolutions = []string{"480p", "720p"}
	fast.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"480p": {Output: 11.1, Input: 6.6},
		"720p": {Output: 11.1, Input: 6.6},
	}}
	noRef := fast
	noRef.ID, noRef.Label = "seedance-no-ref", "Seedance No Ref"
	noRef.Resolutions = []string{"720p"}
	noRef.Videos = ratio_setting.VideoReferenceLimits{}
	noRef.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"720p": {Output: 11.1, Input: 0},
	}}
	catalogJSON, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{
		fast.ID:  fast,
		noRef.ID: noRef,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogJSON)))
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"seedance-2.0-fast":{"video_pricing":{"mode":"tokens","rates":{"480p":{"output":11.1,"reference_video":6.6},"720p":{"output":11.1,"reference_video":6.6}}}},
		"seedance-no-ref":{"video_pricing":{"mode":"tokens","rates":{"720p":{"output":11.1,"reference_video":0}}}}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "seedance-2.0-fast"},
		{ModelName: "seedance-no-ref"},
	})
	require.Len(t, rows, 2)
	require.Equal(t, videoTokenReferencePricingNote, rows[0].Note)
	require.Empty(t, rows[1].Note)
}

func TestEnterpriseSeedAudio15OriginalCNYMinutePricing(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	oldFX := operation_setting.USDExchangeRate
	operation_setting.USDExchangeRate = 6.7814
	t.Cleanup(func() {
		operation_setting.USDExchangeRate = oldFX
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"seed-audio-1.5":{"fixed_cny":1.01721},
		"seed-audio-1.5-stem-separation":{"fixed_cny":0.33907},
		"seed-audio-1.5-video-dubbing":{"fixed_cny":6.10326},
		"seed-audio-1.5-video-translation":{"fixed_cny":4.06884}
	}`))
	rows := enterprisePriceRows([]model.Pricing{
		{ModelName: "seed-audio-1.5"},
		{ModelName: "seed-audio-1.5-stem-separation"},
		{ModelName: "seed-audio-1.5-video-dubbing"},
		{ModelName: "seed-audio-1.5-video-translation"},
	})
	require.Len(t, rows, 4)
	expected := []float64{1.01721, 0.33907, 6.10326, 4.06884}
	for i, row := range rows {
		require.Equal(t, "per_request", row.Mode, row.ModelName)
		require.Equal(t, "minute", row.Unit, row.ModelName)
		require.Equal(t, "audio", row.DisplayKind, row.ModelName)
		require.NotNil(t, row.PerRequest, row.ModelName)
		require.InDelta(t, expected[i], *row.PerRequest, 1e-6, row.ModelName)
	}
}
