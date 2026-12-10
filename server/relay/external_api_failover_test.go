package relay

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRelayExternalAPITestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	prevSQLite, prevMySQL, prevPG := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	prevMem := common.MemoryCacheEnabled

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.MemoryCacheEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.Midjourney{}))

	t.Cleanup(func() {
		model.DB = prevDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.MemoryCacheEnabled = prevSQLite, prevMySQL, prevPG, prevMem
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func setRelayExternalAPIGlobalPause(t *testing.T, paused bool) {
	t.Helper()
	prev := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_disabled": fmt.Sprintf("%t", prev.ExternalAPIDisabled),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_disabled": fmt.Sprintf("%t", paused),
	}))
	operation_setting.RefreshTokenSettingSnapshot()
}

func TestExternalAPIFailoverTargetsSkipRestrictedChannels(t *testing.T) {
	db := setupRelayExternalAPITestDB(t)
	setRelayExternalAPIGlobalPause(t, false)

	manualToken := &model.Token{UserId: 1, Key: "relaymanualkey12345678", Name: "Manual", Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(manualToken).Error)
	desktopToken := &model.Token{UserId: 1, Key: "relaydesktopkey1234567", Name: "Desktop", Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(desktopToken).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "relay-desktop-hash", UserCode: "ABCD-9999", ClientId: model.DesktopAuthBeefTVClientID,
		UserId: 1, TokenId: desktopToken.Id,
		Status: model.DesktopAuthStatusConsumed, ExpiresTime: time.Now().Add(time.Hour).Unix(),
	}).Error)

	restrictedSetting := `{"external_api_disabled":true}`
	klingBase := "https://api-singapore.klingai.com"
	openCh := &model.Channel{
		Id: 701, Name: "kling-open", Type: constant.ChannelTypeKlingV4, Key: "kling-open-key",
		BaseURL: &klingBase, Status: common.ChannelStatusEnabled, Group: "default",
		Models: constant.KlingV4VideoModel + "," + constant.KlingImage40Model,
	}
	restrictedCh := &model.Channel{
		Id: 702, Name: "kling-product-only", Type: constant.ChannelTypeKlingV4, Key: "kling-restricted-key",
		BaseURL: &klingBase, Status: common.ChannelStatusEnabled, Group: "default",
		Models:  constant.KlingV4VideoModel + "," + constant.KlingImage40Model,
		Setting: &restrictedSetting,
	}
	openSibling := &model.Channel{
		Id: 703, Name: "kling-open-2", Type: constant.ChannelTypeKlingV4, Key: "kling-open-key-2",
		BaseURL: &klingBase, Status: common.ChannelStatusEnabled, Group: "default",
		Models: constant.KlingV4VideoModel + "," + constant.KlingImage40Model,
	}
	require.NoError(t, db.Create(openCh).Error)
	require.NoError(t, db.Create(restrictedCh).Error)
	require.NoError(t, db.Create(openSibling).Error)
	for _, ab := range []model.Ability{
		{ChannelId: 701, Group: "default", Model: constant.KlingV4VideoModel, Enabled: true},
		{ChannelId: 702, Group: "default", Model: constant.KlingV4VideoModel, Enabled: true},
		{ChannelId: 703, Group: "default", Model: constant.KlingV4VideoModel, Enabled: true},
		{ChannelId: 701, Group: "default", Model: constant.KlingImage40Model, Enabled: true},
		{ChannelId: 702, Group: "default", Model: constant.KlingImage40Model, Enabled: true},
		{ChannelId: 703, Group: "default", Model: constant.KlingImage40Model, Enabled: true},
	} {
		require.NoError(t, db.Create(&ab).Error)
	}

	// B2 (deferred video 429 failover): manual key skips restricted channel 702, gets only 703.
	manualPlan := &model.VideoSubmitPlan{
		TokenID: manualToken.Id, RoutingGroup: "default", ModelName: constant.KlingV4VideoModel,
		Payload: []byte(`{"prompt":"hi"}`),
	}
	manualTargets := collectVideoSubmitFailoverTargets(context.Background(), manualPlan, openCh, openCh.Key)
	require.Len(t, manualTargets, 1)
	require.Equal(t, 703, manualTargets[0].channel.Id)

	// Desktop key can fail over to both 702 and 703.
	desktopPlan := &model.VideoSubmitPlan{
		TokenID: desktopToken.Id, RoutingGroup: "default", ModelName: constant.KlingV4VideoModel,
		Payload: []byte(`{"prompt":"hi"}`),
	}
	desktopTargets := collectVideoSubmitFailoverTargets(context.Background(), desktopPlan, openCh, openCh.Key)
	require.Len(t, desktopTargets, 2)

	// B2 (sync Kling image 429 failover): manual key skips restricted channel 702, desktop key includes 702.
	imgInfo := &relaycommon.RelayInfo{
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 701, ApiKey: openCh.Key},
		UsingGroup:      "default",
		OriginModelName: constant.KlingImage40Model,
	}
	manualCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.ApplyTokenCallerContext(manualCtx, manualToken.Id)
	manualImgTargets := collectKlingImageFailoverTargets(context.Background(), manualCtx, imgInfo)
	require.Len(t, manualImgTargets, 1)
	require.Equal(t, 703, manualImgTargets[0].channel.Id)

	desktopCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	service.ApplyTokenCallerContext(desktopCtx, desktopToken.Id)
	desktopImgTargets := collectKlingImageFailoverTargets(context.Background(), desktopCtx, imgInfo)
	require.Len(t, desktopImgTargets, 2)

	// Global pause stops manual failover completely while keeping desktop failover intact.
	setRelayExternalAPIGlobalPause(t, true)
	require.Empty(t, collectVideoSubmitFailoverTargets(context.Background(), manualPlan, openCh, openCh.Key))
	require.Empty(t, collectKlingImageFailoverTargets(context.Background(), manualCtx, imgInfo))
	require.Len(t, collectVideoSubmitFailoverTargets(context.Background(), desktopPlan, openCh, openCh.Key), 2)
	require.Len(t, collectKlingImageFailoverTargets(context.Background(), desktopCtx, imgInfo), 2)
}

func TestMidjourneyFollowUpRejectsRestrictedChannelForExternalKey(t *testing.T) {
	db := setupRelayExternalAPITestDB(t)
	setRelayExternalAPIGlobalPause(t, false)

	manualToken := &model.Token{UserId: 9, Key: "mjmanualkey1234567890", Name: "Manual", Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(manualToken).Error)

	restrictedSetting := `{"external_api_disabled":true}`
	mjBase := "https://mj.example.invalid"
	require.NoError(t, db.Create(&model.Channel{
		Id: 801, Name: "mj-product-only", Type: constant.ChannelTypeMidjourneyPlus, Key: "mj-secret",
		BaseURL: &mjBase, Status: common.ChannelStatusEnabled, Group: "default",
		Models: "mj_change", Setting: &restrictedSetting,
	}).Error)
	require.NoError(t, db.Create(&model.Midjourney{
		UserId: 9, MjId: "mj_origin_801", ChannelId: 801, Status: "SUCCESS", Prompt: "cat",
	}).Error)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/mj/submit/change", strings.NewReader(`{"action":"UPSCALE","index":1,"taskId":"mj_origin_801"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	service.ApplyTokenCallerContext(c, manualToken.Id)

	info := &relaycommon.RelayInfo{
		UserId:    9,
		RelayMode: relayconstant.RelayModeMidjourneyChange,
	}
	mjErr := RelayMidjourneySubmit(c, info)
	require.NotNil(t, mjErr)
	require.Equal(t, http.StatusForbidden, mjErr.Code)
	require.NotEqual(t, "Bearer mj-secret", c.Request.Header.Get("Authorization"))
}
