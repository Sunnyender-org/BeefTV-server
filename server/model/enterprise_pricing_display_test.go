package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestParseEnterprisePricingDisplayValidAndNormalized(t *testing.T) {
	parsed, err := ParseEnterprisePricingDisplay(`{
		"MiniMax-H3-BeefTV": {"display_kind":"VIDEO","sort_order":1,"display_name":"MiniMax H3 自部署"},
		"flashvsr-plus-beeftv": {"display_kind":"upscale","sort_order":0,"feature_project":"视频超分"}
	}`)
	require.NoError(t, err)
	require.Len(t, parsed, 2)

	h3 := parsed["minimax-h3-beeftv"]
	require.Equal(t, "video", h3.DisplayKind)
	require.NotNil(t, h3.SortOrder)
	require.Equal(t, 1, *h3.SortOrder)
	require.Equal(t, "MiniMax H3 自部署", h3.DisplayName)

	vsr := parsed["flashvsr-plus-beeftv"]
	require.Equal(t, "upscale", vsr.DisplayKind)
	require.NotNil(t, vsr.SortOrder)
	require.Equal(t, 0, *vsr.SortOrder)
	require.Equal(t, "视频超分", vsr.FeatureProject)
}

func TestParseEnterprisePricingDisplayRejectsInvalidEntries(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"invalid json", `{not-json}`},
		{"unknown kind", `{"m":{"display_kind":"unknown"}}`},
		{"empty entry", `{"m":{}}`},
		{"sort out of range", `{"m":{"sort_order":99999}}`},
		{"control char in name", "{\"m\":{\"display_name\":\"bad\\nname\"}}"},
		{"duplicate case-insensitive model", `{"Model-A":{"display_kind":"video"},"model-a":{"display_kind":"image"}}`},
		{"leading space key", `{" m":{"display_kind":"video"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseEnterprisePricingDisplay(tc.raw)
			require.Error(t, err)
			require.Error(t, ValidateEnterprisePricingDisplayJSON(tc.raw))
		})
	}
}

func TestGetEnterprisePricingDisplayOverridesGracefullyHandlesBrokenOption(t *testing.T) {
	oldMap := common.OptionMap
	common.OptionMap = map[string]string{
		EnterprisePricingDisplayOptionKey: `{broken`,
	}
	t.Cleanup(func() { common.OptionMap = oldMap })

	overrides := GetEnterprisePricingDisplayOverrides()
	require.Empty(t, overrides)

	common.OptionMap[EnterprisePricingDisplayOptionKey] = `{"birefnet-beeftv":{"display_kind":"media_processing","sort_order":2}}`
	overrides = GetEnterprisePricingDisplayOverrides()
	require.Len(t, overrides, 1)
	require.Equal(t, "media_processing", overrides["birefnet-beeftv"].DisplayKind)
	require.Equal(t, 2, *overrides["birefnet-beeftv"].SortOrder)
}

func TestParseAndGetEnterprisePricingSectionOrder(t *testing.T) {
	parsed, err := ParseEnterprisePricingSectionOrder(`["3D", "video", "image", "audio", "text", "upscale", "media_processing", "web_tools"]`)
	require.NoError(t, err)
	require.Equal(t, []string{"3d", "video", "image", "audio", "text", "upscale", "media_processing", "web_tools"}, parsed)

	empty, err := ParseEnterprisePricingSectionOrder("   ")
	require.NoError(t, err)
	require.Empty(t, empty)

	cases := []struct {
		name string
		raw  string
	}{
		{"non-array json", `{"video":1}`},
		{"invalid kind", `["video","unknown"]`},
		{"duplicate kind", `["video","VIDEO"]`},
		{"empty item", `["video",""]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseEnterprisePricingSectionOrder(tc.raw)
			require.Error(t, err)
			require.Error(t, ValidateEnterprisePricingSectionOrderJSON(tc.raw))
		})
	}

	oldMap := common.OptionMap
	common.OptionMap = map[string]string{
		EnterprisePricingSectionOrderOptionKey: `{broken`,
	}
	t.Cleanup(func() { common.OptionMap = oldMap })

	require.Nil(t, GetEnterprisePricingSectionOrder())

	common.OptionMap[EnterprisePricingSectionOrderOptionKey] = `["image","video"]`
	require.Equal(t, []string{"image", "video"}, GetEnterprisePricingSectionOrder())
}
