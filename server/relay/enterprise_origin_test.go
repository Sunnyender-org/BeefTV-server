package relay

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestEnterpriseRemixUsesOriginalModelMappedSource(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "remix.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Channel{}, &model.Ability{}))
	oldDB, oldRedis, oldCache := model.DB, common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, common.RedisEnabled, common.MemoryCacheEnabled = db, false, true
	mappings, groups, prices := ratio_setting.EnterpriseModelGroupsJSON(), ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		db.Where("1 = 1").Delete(&model.Channel{})
		db.Where("1 = 1").Delete(&model.Ability{})
		model.InitChannelCache()
		model.DB, common.RedisEnabled, common.MemoryCacheEnabled = oldDB, oldRedis, oldCache
		if oldDB != nil && oldCache {
			model.InitChannelCache()
		}
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(mappings))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		sqlDB, _ := db.DB()
		sqlDB.Close()
	})
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{"enterprise-remix-test":"source"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"source":0.7}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"enterprise-remix-test":0.02}`))
	require.NoError(t, db.Create(&model.Channel{Id: 1, Type: 1, Key: "local-test-key", Status: common.ChannelStatusEnabled, Group: "source", Models: "enterprise-remix-test"}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "source", Model: "enterprise-remix-test", ChannelId: 1, Enabled: true}).Error)
	model.InitChannelCache()
	task := model.Task{TaskID: "enterprise-origin", UserId: 1, ChannelId: 1, Properties: model.Properties{OriginModelName: "enterprise-remix-test"}, PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise}}
	require.NoError(t, db.Create(&task).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "https://enterprise.beefapi.com/v1/videos/enterprise-origin/remix", nil)
	ctx.Params = gin.Params{{Key: "video_id", Value: task.TaskID}}
	info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{}, UserId: 1, WalletMarket: model.WalletMarketEnterprise, UsingGroup: "enterprise"}
	require.Nil(t, ResolveOriginTask(ctx, info))
	require.Equal(t, "source", info.UsingGroup)
	require.Equal(t, "source", common.GetContextKeyString(ctx, constant.ContextKeyUsingGroup))
	require.Equal(t, 1, info.LockedChannel.(*model.Channel).Id)
	// Removing the public mapping cannot silently reuse the old identity group.
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	info = &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}, ChannelMeta: &relaycommon.ChannelMeta{}, UserId: 1, WalletMarket: model.WalletMarketEnterprise, UsingGroup: "enterprise"}
	require.NotNil(t, ResolveOriginTask(ctx, info))
}
