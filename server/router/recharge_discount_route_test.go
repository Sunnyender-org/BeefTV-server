package router

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRechargeDiscountRoutesRequireAuthAndAdmin(t *testing.T) {
	setupDesktopAuthRouterTestDB(t)
	common.GlobalApiRateLimitEnable = false
	common.CriticalRateLimitEnable = false
	require.NoError(t, model.DB.AutoMigrate(&model.UserRechargeDiscount{}, &model.Log{}))
	user := model.User{Username: "discount-common", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "discount-common"}
	admin := model.User{Username: "discount-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AffCode: "discount-admin"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&admin).Error)

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("discount-router-cookie-secret"))), middleware.SiteContext())
	engine.GET("/test-login/:id", func(c *gin.Context) {
		var account model.User
		require.NoError(t, model.DB.First(&account, c.Param("id")).Error)
		s := sessions.Default(c)
		s.Set("id", account.Id)
		s.Set("username", account.Username)
		s.Set("role", account.Role)
		s.Set("status", account.Status)
		s.Set("group", account.Group)
		require.NoError(t, s.Save())
		c.Status(204)
	})
	SetApiRouter(engine)
	seen := map[string]bool{}
	for _, route := range engine.Routes() {
		seen[route.Method+" "+route.Path] = true
	}
	require.True(t, seen["GET /api/user/recharge-discount"])
	require.True(t, seen["POST /api/user/recharge-discount/seen"])
	require.True(t, seen["GET /api/user/recharge-discounts"])
	require.True(t, seen["POST /api/user/recharge-discounts/grant"])

	call := func(method, path, body string, userID int) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if userID > 0 {
			login := httptest.NewRecorder()
			engine.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "http://localhost/test-login/"+strconv.Itoa(userID), nil))
			for _, cookie := range login.Result().Cookies() {
				req.AddCookie(cookie)
			}
			req.Header.Set("New-Api-User", strconv.Itoa(userID))
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}

	require.Equal(t, http.StatusUnauthorized, call(http.MethodGet, "/api/user/recharge-discount", "", 0).Code)
	require.Equal(t, http.StatusUnauthorized, call(http.MethodPost, "/api/user/recharge-discount/seen", "{}", 0).Code)
	require.Equal(t, http.StatusUnauthorized, call(http.MethodGet, "/api/user/recharge-discounts?user_ids=1", "", 0).Code)
	require.Equal(t, http.StatusUnauthorized, call(http.MethodPost, "/api/user/recharge-discounts/grant", `{"user_ids":[1]}`, 0).Code)

	denied := call(http.MethodPost, "/api/user/recharge-discounts/grant", `{"user_ids":[`+strconv.Itoa(user.Id)+`]}`, user.Id)
	var body struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(denied.Body.Bytes(), &body))
	require.False(t, body.Success)

	ok := call(http.MethodPost, "/api/user/recharge-discounts/grant", `{"user_ids":[`+strconv.Itoa(user.Id)+`]}`, admin.Id)
	require.NoError(t, common.Unmarshal(ok.Body.Bytes(), &body))
	require.True(t, body.Success, ok.Body.String())

	self := call(http.MethodGet, "/api/user/recharge-discount", "", user.Id)
	require.Equal(t, http.StatusOK, self.Code)
	require.Contains(t, self.Body.String(), `"enabled":true`)
	require.Contains(t, self.Body.String(), `"pay_rate":0.8`)
}
