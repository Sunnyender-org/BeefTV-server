package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVAdminPaymentOrdersEndpoint(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TopUp{}, &model.BeefTVMembershipOrder{}))

	user := &model.User{Username: "sunny_pay", Email: "sunny@beeftv.cn", Password: "x", AffCode: "SPAY1"}
	require.NoError(t, db.Create(user).Error)

	// Compute top-up id=1 (enterprise card) + membership order id=1 to verify unified projection & user hydration
	require.NoError(t, db.Create(&model.TopUp{
		UserId: user.Id, Amount: 50, Money: 7, TradeNo: "WXT_TEST_1",
		PaymentMethod: "anyway", ProductType: model.TopUpProductTypeEnterpriseCredit,
		ProductKey: model.EnterpriseCardCreditProductID,
		CreateTime: 1000, CompleteTime: 1005, Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, db.Create(&model.BeefTVMembershipOrder{
		TradeNo: "WXM_TEST_1", UserID: user.Id, Action: model.BeefTVMembershipOrderActionSubscribe,
		PlanCode: model.BeefTVPlanPro, PlanName: "Pro 个人版", BillingCycle: model.BeefTVBillingCycleMonthly,
		AmountFen: 2900, Money: 29, PaymentMethod: "wechat_native",
		Status: common.TopUpStatusSuccess, CreateTime: 2000, CompleteTime: 2005,
	}).Error)

	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/api/user/topup", GetAllTopUps)

	fetch := func(path string) (int, struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Total int `json:"total"`
			Items []struct {
				OrderKey        string  `json:"order_key"`
				OrderSource     string  `json:"order_source"`
				TradeNo         string  `json:"trade_no"`
				Username        string  `json:"username"`
				Email           string  `json:"email"`
				ProductType     string  `json:"product_type"`
				ProductName     string  `json:"product_name"`
				PaymentCurrency string  `json:"payment_currency"`
				Money           float64 `json:"money"`
			} `json:"items"`
		} `json:"data"`
	}) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beeftv.cn"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
			Data    struct {
				Total int `json:"total"`
				Items []struct {
					OrderKey        string  `json:"order_key"`
					OrderSource     string  `json:"order_source"`
					TradeNo         string  `json:"trade_no"`
					Username        string  `json:"username"`
					Email           string  `json:"email"`
					ProductType     string  `json:"product_type"`
					ProductName     string  `json:"product_name"`
					PaymentCurrency string  `json:"payment_currency"`
					Money           float64 `json:"money"`
				} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return w.Code, out
	}

	// Unified default returns membership order first (newer create_time), populated with user info and CNY currency
	code, all := fetch("/api/user/topup?p=1&page_size=20")
	require.Equal(t, http.StatusOK, code)
	require.True(t, all.Success)
	require.Equal(t, 2, all.Data.Total)
	require.Len(t, all.Data.Items, 2)
	require.Equal(t, "WXM_TEST_1", all.Data.Items[0].TradeNo)
	require.Equal(t, "membership:1", all.Data.Items[0].OrderKey)
	require.Equal(t, "membership", all.Data.Items[0].OrderSource)
	require.Equal(t, model.TopUpProductTypeBeefTVMembership, all.Data.Items[0].ProductType)
	require.Equal(t, "sunny_pay", all.Data.Items[0].Username)
	require.Equal(t, "sunny@beeftv.cn", all.Data.Items[0].Email)
	require.Equal(t, "CNY", all.Data.Items[0].PaymentCurrency, "membership order id=1 must not be overwritten by top_up_id=1 payment transaction")
	require.InDelta(t, 29.0, all.Data.Items[0].Money, 0.0001)
	require.Equal(t, "topup:1", all.Data.Items[1].OrderKey)
	require.Equal(t, "topup", all.Data.Items[1].OrderSource)

	// Membership-only filter
	_, mem := fetch("/api/user/topup?order_type=membership")
	require.True(t, mem.Success)
	require.Equal(t, 1, mem.Data.Total)
	require.Equal(t, "WXM_TEST_1", mem.Data.Items[0].TradeNo)

	// Invalid order_type rejected cleanly
	_, bad := fetch("/api/user/topup?order_type=bogus")
	require.False(t, bad.Success)
}
