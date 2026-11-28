package fal

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"io"
	"testing"
)

func installFullH3Catalog(t *testing.T) {
	installFamilyCatalog(t)
	var specs map[string]ratio_setting.VideoModelSpec
	require.NoError(t, common.UnmarshalJsonStr(ratio_setting.VideoCatalogJSON(), &specs))
	for _, model := range []string{ratio_setting.FalH3Model, ratio_setting.FalH3MaxModel} {
		s := specs[model]
		s.Seconds.FractionalMin = .92
		s.Seconds.Step = .01
		s.Images.Max = 9
		s.Videos = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 50 << 20, MaxTotalSeconds: 15}
		s.Audios.Max = 3
		s.Audios.MaxTotalSeconds = 15
		s.Ratios = append(s.Ratios, "adaptive")
		s.Pricing.FalReference = &ratio_setting.FalReferencePricing{USDCNY: 6.7814, ReserveUSD: 5}
		specs[model] = s
	}
	for _, model := range ratio_setting.FalH3StyleModels() {
		s := specs[ratio_setting.FalH3Model]
		style, _ := ratio_setting.FalH3StyleForModel(model)
		s.ID = model
		s.Label = style.Label
		s.Images.Max = 1
		s.Videos = ratio_setting.VideoReferenceLimits{}
		s.Audios = ratio_setting.VideoReferenceLimits{}
		s.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 15, Default: 5}
		s.Resolutions = []string{"768p"}
		s.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4"}
		s.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"768p": {Output: .813768}}}
		specs[model] = s
	}
	raw, err := common.Marshal(specs)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func TestFalH3FractionalChargeAndExplicitControls(t *testing.T) {
	installFullH3Catalog(t)
	c, info := requestContext(`{"prompt":"test","seconds":"0.925","seed":0,"enable_safety_checker":false,"sync_mode":true}`)
	a := &TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.InDelta(t, .925*.2441304, a.EstimateBilling(c, info)["billable_units"], 1e-12)
	r, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	raw, _ := io.ReadAll(r)
	var body map[string]any
	require.NoError(t, common.Unmarshal(raw, &body))
	require.Equal(t, .925, body["duration"])
	require.Equal(t, float64(0), body["seed"])
	require.Equal(t, false, body["enable_safety_checker"])
	require.Equal(t, true, body["sync_mode"])
}

func TestFalH3OrderedReferencesAndMixedMiddleFrames(t *testing.T) {
	installFullH3Catalog(t)
	for _, model := range []string{ratio_setting.FalH3Model, ratio_setting.FalH3MaxModel} {
		frames := ""
		if model == ratio_setting.FalH3MaxModel {
			frames = `,"first_frame_url":"https://8.8.8.8/start.png","last_frame_url":"https://8.8.8.8/end.png","middle_image_url":"https://8.8.8.8/middle.png","middle_frame_time":2.5`
		}
		c, info := requestContext(`{"prompt":"test","resolution":"768p","reference_conditions":[{"type":"image","url":"https://8.8.8.8/second.png"},{"type":"image","url":"https://8.8.8.8/first.png"}]` + frames + `}`)
		info.OriginModelName, info.UpstreamModelName = model, model
		a := &TaskAdaptor{}
		a.Init(info)
		plan, err := buildPlan(c, info)
		require.NoError(t, err)
		a.plan = plan
		r, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, _ := io.ReadAll(r)
		var body map[string]any
		require.NoError(t, common.Unmarshal(raw, &body))
		require.NotContains(t, body, "reference_image_urls")
		conditions := body["reference_conditions"].([]any)
		require.Equal(t, "https://8.8.8.8/second.png", conditions[0].(map[string]any)["url"])
		uri, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		require.Contains(t, uri, "/reference-to-video")
		require.InDelta(t, 50.8605, a.EstimateBilling(c, info)["billable_units"], 1e-10)
		if frames != "" {
			require.Equal(t, 2.5, body["middle_frame_time"])
		}
	}
}

func TestFalH3ReferenceBillingAccessFailsBeforePriceReservation(t *testing.T) {
	installFullH3Catalog(t)
	c, info := requestContext(`{"prompt":"test","reference_conditions":[{"type":"image","url":"https://8.8.8.8/subject.png"}]}`)
	info.ChannelId = 445
	t.Setenv("FAL_BILLING_KEY_445", "")
	a := &TaskAdaptor{}
	a.Init(info)
	failure := a.ValidateRequestAndSetAction(c, info)
	require.NotNil(t, failure)
	require.Equal(t, "fal_billing_unavailable", failure.Code)
	require.Nil(t, a.EstimateBilling(c, info))
}

func TestFalH3AllFiveStylesUseExactIndependentRoutes(t *testing.T) {
	installFullH3Catalog(t)
	for _, model := range ratio_setting.FalH3StyleModels() {
		c, info := requestContext(`{"prompt":"test","seconds":5,"resolution":"768p","seed":0}`)
		info.OriginModelName, info.UpstreamModelName = model, model
		a := &TaskAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		uri, err := a.BuildRequestURL(info)
		require.NoError(t, err)
		style, _ := ratio_setting.FalH3StyleForModel(model)
		require.Equal(t, "https://queue.fal.run/minimax/h3-max/styles/"+style.Slug, uri)
		r, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		raw, _ := io.ReadAll(r)
		var body map[string]any
		require.NoError(t, common.Unmarshal(raw, &body))
		require.NotContains(t, body, "resolution")
		require.NotContains(t, body, "prompt_expansion_mode")
		require.Equal(t, float64(0), body["seed"])
		require.InDelta(t, 4.06884, a.EstimateBilling(c, info)["billable_units"], 1e-10)
		if style.Slug == "vhs" {
			require.Equal(t, "medium", body["damage_level"])
		}
	}
}
