package controller

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayhelper "github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGlobalKeyListsAndPricesEveryEnabledGlobalModel(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousPricebook := ratio_setting.GlobalUSDPricebook2JSONString()
	previousMemoryCache := common.MemoryCacheEnabled
	previousRedis := common.RedisEnabled
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgreSQL := common.UsingPostgreSQL
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.MemoryCacheEnabled = previousMemoryCache
		common.RedisEnabled = previousRedis
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgreSQL
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousPricebook))
	})

	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.UserWallet{}, &model.Ability{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))

	user := &model.User{
		Username: "global-model-user",
		Password: "x",
		Group:    ratio_setting.GlobalUSDPricebookGroup,
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketGlobal, Quota: int(common.QuotaPerUnit)}).Error)
	require.NoError(t, db.Create(&model.Token{
		UserId:         user.Id,
		Key:            "globalmodels123",
		Name:           "Global API Key",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
		SiteScope:      model.WalletMarketGlobal,
	}).Error)

	pricedModels := []string{"global-chat", "global-image", "global-reasoning"}
	for index, modelName := range pricedModels {
		require.NoError(t, db.Create(&model.Ability{
			Group:     ratio_setting.GlobalUSDPricebookGroup,
			Model:     modelName,
			ChannelId: index + 1,
			Enabled:   true,
		}).Error)
	}
	require.NoError(t, db.Create(&model.Ability{Group: ratio_setting.GlobalUSDPricebookGroup, Model: "unpriced-global", ChannelId: 9, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "domestic-only", ChannelId: 10, Enabled: true}).Error)
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"global-chat":{"mode":"token","input_usd":1,"output_usd":1},
		"global-image":{"mode":"per_request","per_request_usd":1},
		"global-reasoning":{"mode":"token","input_usd":2.5,"output_usd":15}
	}`))

	router := gin.New()
	router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) {
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "http://global.beefapi.com/v1/models", nil)
	request.Host = "global.beefapi.com"
	request.Header.Set("Authorization", "Bearer sk-globalmodels123")
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var response struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	modelNames := make([]string, 0, len(response.Data))
	for _, item := range response.Data {
		modelNames = append(modelNames, item.ID)
	}
	sort.Strings(modelNames)
	require.Equal(t, pricedModels, modelNames)
	require.NotContains(t, modelNames, "unpriced-global")
	require.NotContains(t, modelNames, "domestic-only")

	for _, modelName := range pricedModels {
		_, priceErr := relayhelper.ModelPriceHelper(ginContextForGlobalPriceTest(), &relaycommon.RelayInfo{
			UserId:          user.Id,
			UserGroup:       ratio_setting.GlobalUSDPricebookGroup,
			UsingGroup:      ratio_setting.GlobalUSDPricebookGroup,
			OriginModelName: modelName,
		}, 1, &types.TokenCountMeta{MaxTokens: 1})
		require.NoError(t, priceErr, modelName)
	}
}

// An anonymous /v1/models probe is answered on behalf of a global key holder,
// so it must not advertise models that only other groups can route.
func TestPublicModelsListOnlyRoutableGlobalModels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousPricebook := ratio_setting.GlobalUSDPricebook2JSONString()
	previousMemoryCache := common.MemoryCacheEnabled
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgreSQL := common.UsingPostgreSQL
	previousSelfUse := operation_setting.SelfUseModeEnabled
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousMemoryCache
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgreSQL
		operation_setting.SelfUseModeEnabled = previousSelfUse
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousPricebook))
	})

	common.MemoryCacheEnabled = false
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	operation_setting.SelfUseModeEnabled = false
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Ability{}))

	global := ratio_setting.GlobalUSDPricebookGroup
	require.NoError(t, db.Create(&model.Ability{Group: global, Model: "global-chat", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: global, Model: "global-disabled", ChannelId: 2, Enabled: false}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: global, Model: "global-unpriced", ChannelId: 3, Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "claude aws官转", Model: "other-group-only", ChannelId: 4, Enabled: true}).Error)
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{
		"global-chat":{"mode":"token","input_usd":1,"output_usd":1},
		"global-disabled":{"mode":"token","input_usd":1,"output_usd":1},
		"other-group-only":{"mode":"token","input_usd":1,"output_usd":1}
	}`))

	router := gin.New()
	router.GET("/v1/models", ListPublicModels)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var response struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	modelNames := make([]string, 0, len(response.Data))
	for _, item := range response.Data {
		modelNames = append(modelNames, item.ID)
	}
	require.Equal(t, []string{"global-chat"}, modelNames)
}

func ginContextForGlobalPriceTest() *gin.Context {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	return ctx
}
