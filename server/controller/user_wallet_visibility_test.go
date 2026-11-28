package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUserWalletVisibilityDB(t *testing.T) *model.User {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.AffiliateWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	previousDB := model.DB
	previousMemoryCache := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousMemoryCache
	})
	user := &model.User{Username: common.GetUUID(), Password: "password", Quota: 700, UsedQuota: 70, RequestCount: 7, AffQuota: 900, AffHistoryQuota: 1100}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketGlobal, Quota: 500, UsedQuota: 50, RequestCount: 5}).Error)
	require.NoError(t, db.Create(&model.AffiliateWallet{UserID: user.Id, Market: model.WalletMarketGlobal, AffQuota: 400, AffHistory: 600}).Error)
	return user
}

func readSelfWallet(t *testing.T, user *model.User, host string) map[string]interface{} {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "http://"+host+"/api/user/self", nil)
	ctx.Request.Host = host
	ctx.Set("id", user.Id)
	ctx.Set("role", common.RoleCommonUser)
	GetSelf(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Data map[string]interface{} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response.Data
}

func TestGetSelfShowsOnlyCurrentSiteWallet(t *testing.T) {
	user := setupUserWalletVisibilityDB(t)
	domestic := readSelfWallet(t, user, "beefapi.com")
	global := readSelfWallet(t, user, "global.beefapi.com")

	require.Equal(t, float64(700), domestic["quota"])
	require.Equal(t, float64(70), domestic["used_quota"])
	require.Equal(t, float64(7), domestic["request_count"])
	require.Equal(t, float64(500), global["quota"])
	require.Equal(t, float64(50), global["used_quota"])
	require.Equal(t, float64(5), global["request_count"])
	require.Equal(t, float64(900), domestic["aff_quota"])
	require.Equal(t, float64(1100), domestic["aff_history_quota"])
	require.Equal(t, float64(400), global["aff_quota"])
	require.Equal(t, float64(600), global["aff_history_quota"])
}

func TestDefaultRegistrationTokenSiteScopeFollowsRegistrationHost(t *testing.T) {
	require.Equal(t, model.WalletMarketDomestic, defaultRegistrationTokenSiteScope(service.ResolveSiteContext("beefapi.com")))
	require.Equal(t, model.WalletMarketGlobal, defaultRegistrationTokenSiteScope(service.ResolveSiteContext("global.beefapi.com")))
}
