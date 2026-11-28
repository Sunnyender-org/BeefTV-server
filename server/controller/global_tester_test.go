package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestGlobalTesterRequiresAdmin(t *testing.T) {
	r := gin.New()
	r.Use(sessions.Sessions("session", cookie.NewStore([]byte("test-session-key-0123456789"))))
	r.POST("/user/:id/tester", middleware.AdminAuth(), ManageGlobalTester)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/user/1/tester", nil))
	require.NotEqual(t, 200, w.Code)
}
func TestGlobalTesterAdminCreditsOnlyGlobal(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GlobalTesterClaim{}, &model.GlobalTesterGrant{}))
	u := model.User{Username: "tester-target", Status: common.UserStatusEnabled, Quota: 4321}
	require.NoError(t, db.Create(&u).Error)
	ctx, w := newAuthenticatedContext(t, "POST", "/api/user/1/tester", map[string]any{"action": "enroll", "market": "domestic"}, 999)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: "1"}}
	ManageGlobalTester(ctx)
	require.True(t, decodeAPIResponse(t, w).Success)
	wallet, err := model.GetUserWalletForMarket(u.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 10*model.TesterUnit, wallet.Quota)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 4321, u.Quota)
}

func TestManageGlobalTesterEnrollAsksForRelatedConfirm(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GlobalTesterClaim{}, &model.GlobalTesterGrant{}, &model.UserWallet{}))
	first := model.User{Username: "rel-enroll-a", Email: "cedarwoodkumarmp8@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-enroll-a"}
	second := model.User{Username: "rel-enroll-b", Email: "wkumarmp12@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-enroll-b"}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/"+itoa(second.Id)+"/tester", map[string]any{"action": "enroll"}, 99)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: itoa(second.Id)}}
	ManageGlobalTester(ctx)
	response := decodeAPIResponse(t, recorder)
	require.False(t, response.Success, "response message: %s", response.Message)
	require.Contains(t, response.Message, "确认后再发放")
	wallet, err := model.GetUserWalletForMarket(second.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Zero(t, wallet.Quota)

	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/user/"+itoa(second.Id)+"/tester", map[string]any{"action": "enroll", "confirm_related": true}, 99)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: itoa(second.Id)}}
	ManageGlobalTester(ctx)
	response = decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	wallet, err = model.GetUserWalletForMarket(second.Id, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 10*model.TesterUnit, wallet.Quota)
}

func itoa(id int) string {
	return strconv.Itoa(id)
}

func TestGetGlobalTesterAdminKeepsRelatedAfterEnroll(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GlobalTesterClaim{}, &model.GlobalTesterGrant{}, &model.UserWallet{}))
	first := model.User{Username: "rel-admin-a", Email: "thevijethkumar@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-admin-a"}
	second := model.User{Username: "vijethk12@example.com", Email: "vijethk12@example.com", DisplayName: "Vijeth K", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-admin-b"}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)
	require.NoError(t, model.ApplyGlobalTester(first.Id, 1, "enroll"))

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/"+itoa(first.Id)+"/tester", nil, 99)
	ctx.Set("role", common.RoleRootUser)
	ctx.Params = gin.Params{{Key: "id", Value: itoa(first.Id)}}
	GetGlobalTesterAdmin(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	require.Contains(t, recorder.Body.String(), `"related"`)
	require.Contains(t, recorder.Body.String(), second.Email)
	require.Contains(t, recorder.Body.String(), `"enrolled":true`)
}

func TestGetGlobalTesterSelfOmitsRelated(t *testing.T) {
	db := setupUserManageControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.GlobalTesterClaim{}, &model.GlobalTesterGrant{}, &model.UserWallet{}))
	first := model.User{Username: "rel-self-a", Email: "cedarwoodkumarmp8@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-self-a"}
	second := model.User{Username: "rel-self-b", Email: "wkumarmp12@example.com", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "rel-self-b"}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/tester", nil, first.Id)
	ctx.Request.Host = "global.localhost"
	GetGlobalTesterSelf(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, "response message: %s", response.Message)
	require.NotContains(t, recorder.Body.String(), `"related"`)
	require.NotContains(t, recorder.Body.String(), second.Email)
}
