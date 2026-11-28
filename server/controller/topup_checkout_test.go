package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResumeEnterpriseCheckoutPreservesOrderAndScope(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	previous := operation_setting.PayMethods
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	t.Cleanup(func() { operation_setting.PayMethods = previous })
	order := model.TopUp{UserId: 1, TradeNo: "resume-original", Money: 50, Amount: 50, PaymentMethod: "alipay", Status: common.TopUpStatusPending, ProductType: model.TopUpProductTypeEnterpriseCredit}
	require.NoError(t, db.Create(&order).Error)
	call := func(user int, market string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("id", user)
		c.Set(middleware.SiteContextKey, service.SiteContext{Market: market, AppOrigin: "https://enterprise.beefapi.com/"})
		c.Request = httptest.NewRequest("POST", "/api/user/topup/resume", strings.NewReader(`{"trade_no":"resume-original","amount":1,"payment_method":"wxpay"}`))
		c.Request.Header.Set("Content-Type", "application/json")
		ResumeEnterpriseEpayTopUp(c)
		return w
	}
	for i := 0; i < 2; i++ {
		w := call(1, service.SiteMarketEnterprise)
		require.Equal(t, 200, w.Code, w.Body.String())
		var payload struct {
			Data map[string]string `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &payload))
		require.Equal(t, "50.00", payload.Data["money"])
		require.Equal(t, "resume-original", payload.Data["out_trade_no"])
		require.Equal(t, "alipay", payload.Data["type"])
		require.Contains(t, payload.Data["return_url"], "https://enterprise.beefapi.com/console/topup?")
	}
	require.Equal(t, 404, call(2, service.SiteMarketEnterprise).Code)
	require.Equal(t, 404, call(1, service.SiteMarketDomestic).Code)
	require.NoError(t, db.Model(&order).Update("status", common.TopUpStatusSuccess).Error)
	require.Equal(t, 409, call(1, service.SiteMarketEnterprise).Code)
	require.NoError(t, db.Model(&order).Updates(map[string]interface{}{"status": common.TopUpStatusPending, "product_type": ""}).Error)
	require.Equal(t, 404, call(1, service.SiteMarketEnterprise).Code)
	var count int64
	require.NoError(t, db.Model(&model.TopUp{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var user model.User
	require.NoError(t, db.First(&user, 1).Error)
	require.Zero(t, user.Quota)
}
