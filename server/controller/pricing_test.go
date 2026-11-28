package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestFilterPricingByUsableGroupsRedactsHiddenGroups(t *testing.T) {
	pricing := []model.Pricing{
		{
			ModelName:   "gpt-image-2",
			EnableGroup: []string{"gpt-vip", "gpt-pro", "workbuddy"},
		},
		{
			ModelName:   "private-only",
			EnableGroup: []string{"workbuddy"},
		},
		{
			ModelName:   "available-to-all",
			EnableGroup: []string{"all", "workbuddy"},
		},
	}

	filtered := filterPricingByUsableGroups(pricing, map[string]string{
		"gpt-pro": "GPT Pro",
	})

	require.Equal(t, []model.Pricing{
		{
			ModelName:   "gpt-image-2",
			EnableGroup: []string{"gpt-pro"},
		},
		{
			ModelName:   "available-to-all",
			EnableGroup: []string{"all"},
		},
	}, filtered)
	require.Equal(t, []string{"gpt-vip", "gpt-pro", "workbuddy"}, pricing[0].EnableGroup)
	require.Equal(t, []string{"all", "workbuddy"}, pricing[2].EnableGroup)
}

func TestFilterPricingByUsableGroupsWithoutUsableGroupsReturnsEmpty(t *testing.T) {
	pricing := []model.Pricing{{
		ModelName:   "available-to-all",
		EnableGroup: []string{"all"},
	}}

	require.Empty(t, filterPricingByUsableGroups(pricing, nil))
}
