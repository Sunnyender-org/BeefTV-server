package ratio_setting

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestEnterpriseCatalogRejectsAmbiguousOrUSDSource(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `{"gpt":"global"}`, `{"gpt":"auto"}`, `{"gpt":"enterprise"}`, `{"gpt":""}`, `{"":"gpt-pro"}`} {
		_, err := ParseEnterpriseModelGroups(raw)
		require.Error(t, err, raw)
	}
	old := EnterpriseModelGroupsJSON()
	t.Cleanup(func() { require.NoError(t, UpdateEnterpriseModelGroups(old)) })
	require.NoError(t, UpdateEnterpriseModelGroups(`{"gpt":"gpt-pro"}`))
	source, ok := EnterpriseModelSourceGroup("gpt")
	require.True(t, ok)
	require.Equal(t, "gpt-pro", source)
	require.Error(t, UpdateEnterpriseModelGroups(`{"gpt":"global"}`))
	source, ok = EnterpriseModelSourceGroup("gpt")
	require.True(t, ok)
	require.Equal(t, "gpt-pro", source, "invalid update must not replace accepted catalog")
}

func TestEnterprisePricedCatalogRejectsUnsetModelPrice(t *testing.T) {
	mappings, groups, prices := EnterpriseModelGroupsJSON(), GroupRatio2JSONString(), ModelPrice2JSONString()
	t.Cleanup(func() {
		require.NoError(t, UpdateEnterpriseModelGroups(mappings))
		require.NoError(t, UpdateGroupRatioByJSONString(groups))
		require.NoError(t, UpdateModelPriceByJSONString(prices))
	})
	require.NoError(t, UpdateEnterpriseModelGroups(`{"enterprise-unset-price-regression":"default"}`))
	require.NoError(t, UpdateGroupRatioByJSONString(`{"default":0.7}`))
	_, ok := EnterprisePricedModelSourceGroup("enterprise-unset-price-regression")
	require.False(t, ok)
	require.NoError(t, UpdateModelPriceByJSONString(`{"enterprise-unset-price-regression":0.02}`))
	source, ok := EnterprisePricedModelSourceGroup("enterprise-unset-price-regression")
	require.True(t, ok)
	require.Equal(t, "default", source)
}

func TestEnterprisePricebookOpensModelsWithoutTheCatalogMap(t *testing.T) {
	mappings, groups, book := EnterpriseModelGroupsJSON(), GroupRatio2JSONString(), EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, UpdateEnterpriseModelGroups(mappings))
		require.NoError(t, UpdateGroupRatioByJSONString(groups))
		require.NoError(t, UpdateEnterpriseCNYPricebook(book))
	})
	require.NoError(t, UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, UpdateGroupRatioByJSONString(`{"企业":1}`))
	require.NoError(t, UpdateEnterpriseCNYPricebook(`{"gpt-image-2":{"fixed_cny":0.2,"input_cny":0,"output_cny":0}}`))
	source, ok := EnterprisePricedModelSourceGroup("gpt-image-2")
	require.True(t, ok)
	require.Equal(t, EnterpriseBillingGroup, source)
	_, ok = EnterprisePricedModelSourceGroup("gpt-image-2.5")
	require.False(t, ok)
}

func TestEnterpriseExactPriceStillRequiresRegisteredSource(t *testing.T) {
	mappings, groups, book := EnterpriseModelGroupsJSON(), GroupRatio2JSONString(), EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, UpdateEnterpriseModelGroups(mappings))
		require.NoError(t, UpdateGroupRatioByJSONString(groups))
		require.NoError(t, UpdateEnterpriseCNYPricebook(book))
	})
	require.NoError(t, UpdateEnterpriseModelGroups(`{"source-check":"企业"}`))
	require.NoError(t, UpdateEnterpriseCNYPricebook(`{"source-check":{"input_cny":1,"output_cny":2,"cache_read_cny":0,"cache_write_cny":0}}`))
	require.NoError(t, UpdateGroupRatioByJSONString(`{"企业":50}`))
	source, ok := EnterprisePricedModelSourceGroup("source-check")
	require.True(t, ok)
	require.Equal(t, "企业", source)
	require.NoError(t, UpdateGroupRatioByJSONString(`{}`))
	_, ok = EnterprisePricedModelSourceGroup("source-check")
	require.False(t, ok, "catalog must not advertise an unregistered source rejected by distribution")
}
