package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCloudSyncI18nLocalization(t *testing.T) {
	t.Run("plan and space names localized only for global market", func(t *testing.T) {
		require.Equal(t, "Free", LocalizePlanNameForMarket(SiteMarketGlobal, "free", "Free 免费版"))
		require.Equal(t, "Pro", LocalizePlanNameForMarket(SiteMarketGlobal, "pro", "Pro 个人版"))
		require.Equal(t, "Studio", LocalizePlanNameForMarket(SiteMarketGlobal, "studio", "Studio 团队云空间"))
		require.Equal(t, "Studio", LocalizePlanNameForMarket(SiteMarketGlobal, "studio", "Studio 团队版"))
		require.Equal(t, "Personal Space", LocalizeSpaceNameForMarket(SiteMarketGlobal, "个人空间"))
		require.Equal(t, "Team Space", LocalizeSpaceNameForMarket(SiteMarketGlobal, "团队空间"))
		require.Equal(t, "My Custom Team", LocalizeSpaceNameForMarket(SiteMarketGlobal, "My Custom Team"))

		require.Equal(t, "Free 免费版", LocalizePlanNameForMarket(SiteMarketEnterprise, "free", "Free 免费版"))
		require.Equal(t, "Pro 个人版", LocalizePlanNameForMarket(SiteMarketEnterprise, "pro", "Pro 个人版"))
		require.Equal(t, "个人空间", LocalizeSpaceNameForMarket(SiteMarketEnterprise, "个人空间"))
	})

	t.Run("plan descriptions and features localized only for global market", func(t *testing.T) {
		desc := LocalizePlanDescriptionForMarket(SiteMarketGlobal, "pro", "多设备同步与高频个人创作")
		require.NotEmpty(t, desc)
		require.False(t, ContainsHan(desc))

		feats := LocalizePlanFeaturesForMarket(SiteMarketGlobal, "pro", []string{"50 GB 个人云空间"})
		require.Len(t, feats, 3)
		for _, f := range feats {
			require.False(t, ContainsHan(f))
		}

		require.Equal(t, "多设备同步与高频个人创作", LocalizePlanDescriptionForMarket(SiteMarketEnterprise, "pro", "多设备同步与高频个人创作"))
	})

	t.Run("error messages translated without Han characters", func(t *testing.T) {
		cases := []struct {
			code string
			msg  string
		}{
			{"invalid_request", "output_name 仅支持字母、数字、下划线和连字符，长度 1-64 位"},
			{"invalid_request", "请求体不能为空"},
			{"invalid_request", "include_deleted 参数无效"},
			{"sync_team_access_denied", "当前 API Key 已绑定固定团队空间，不允许切换至其他团队"},
			{"sync_quota_exceeded", "某条新增的中文配额报错"},
			{"unknown_code", "某条完全未映射的中文报错"},
		}
		for _, tc := range cases {
			got := LocalizeCloudSyncErrorMessage(tc.code, tc.msg)
			require.NotEmpty(t, got)
			require.False(t, ContainsHan(got), "expected Han-free English for %q/%q, got %q", tc.code, tc.msg, got)
		}
		require.Equal(t, "Invalid include_deleted parameter.", LocalizeCloudSyncErrorMessage("invalid_request", "include_deleted 参数无效"))
		require.Equal(t, "Already English error.", LocalizeCloudSyncErrorMessage("invalid_request", "Already English error."))
	})
}
