package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetLogsStatFiltersPaymentsByUsernameMarketAndWindow(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.TopUp{}, &model.SubscriptionPlan{}, &model.SubscriptionOrder{}))

	alice := &model.User{Username: "alice_stat", Password: "hashedpassword", AffCode: "ALICESTAT1"}
	bob := &model.User{Username: "bob_stat", Password: "hashedpassword", AffCode: "BOBSTAT1"}
	require.NoError(t, db.Create(alice).Error)
	require.NoError(t, db.Create(bob).Error)

	plan := &model.SubscriptionPlan{
		Title:         "基础月卡",
		PriceAmount:   30,
		Currency:      "CNY",
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	require.NoError(t, db.Create(plan).Error)

	require.NoError(t, db.Create(&model.Log{
		UserId: alice.Id, Username: alice.Username, Market: model.WalletMarketEnterprise,
		Type: model.LogTypeConsume, Quota: 500000, CreatedAt: 1000,
	}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId: bob.Id, Username: bob.Username, Market: model.WalletMarketEnterprise,
		Type: model.LogTypeConsume, Quota: 900000, CreatedAt: 1000,
	}).Error)

	topups := []*model.TopUp{
		{
			UserId: alice.Id, Amount: 100, Money: 100, TradeNo: "stat_alice_ent",
			PaymentMethod: "wxpay", ProductType: model.TopUpProductTypeEnterpriseCredit,
			CompleteTime: 1000, Status: common.TopUpStatusSuccess,
		},
		{
			UserId: alice.Id, Amount: 50, Money: 50, TradeNo: "stat_alice_dom",
			PaymentMethod: "alipay", CompleteTime: 1050, Status: common.TopUpStatusSuccess,
		},
		{
			UserId: alice.Id, Amount: 200, Money: 200, TradeNo: "stat_alice_old",
			PaymentMethod: "wxpay", ProductType: model.TopUpProductTypeEnterpriseCredit,
			CompleteTime: 100, Status: common.TopUpStatusSuccess,
		},
		{
			UserId: bob.Id, Amount: 300, Money: 300, TradeNo: "stat_bob_ent",
			PaymentMethod: "alipay", ProductType: model.TopUpProductTypeEnterpriseCredit,
			CompleteTime: 1010, Status: common.TopUpStatusSuccess,
		},
	}
	for _, row := range topups {
		require.NoError(t, db.Create(row).Error)
	}

	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId: alice.Id, PlanId: plan.Id, Money: 30, TradeNo: "sub_alice_1",
		PaymentMethod: "alipay", Status: common.TopUpStatusSuccess, CompleteTime: 1020,
	}).Error)
	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId: bob.Id, PlanId: plan.Id, Money: 30, TradeNo: "sub_bob_1",
		PaymentMethod: "alipay", Status: common.TopUpStatusSuccess, CompleteTime: 1030,
	}).Error)

	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/api/log/stat", GetLogsStat)

	query := func(path string) struct {
		Success bool `json:"success"`
		Data    struct {
			Quota             int     `json:"quota"`
			TopupCount        int64   `json:"topup_count"`
			TopupMoneyCNY     float64 `json:"topup_money_cny"`
			TopupMoneyUSD     float64 `json:"topup_money_usd"`
			SubscriptionCount int64   `json:"subscription_count"`
		} `json:"data"`
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beeftv.cn"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var parsed struct {
			Success bool `json:"success"`
			Data    struct {
				Quota             int     `json:"quota"`
				TopupCount        int64   `json:"topup_count"`
				TopupMoneyCNY     float64 `json:"topup_money_cny"`
				TopupMoneyUSD     float64 `json:"topup_money_usd"`
				SubscriptionCount int64   `json:"subscription_count"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
		require.True(t, parsed.Success)
		return parsed
	}

	// All users in [900, 1100]
	all := query("/api/log/stat?start_timestamp=900&end_timestamp=1100")
	require.Equal(t, 1400000, all.Data.Quota)
	require.EqualValues(t, 3, all.Data.TopupCount)
	require.InDelta(t, 450, all.Data.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 2, all.Data.SubscriptionCount)

	// Single user alice (trimmed whitespace) across all markets in [900, 1100]
	aliceAll := query("/api/log/stat?username=%20alice_stat%20&start_timestamp=900&end_timestamp=1100")
	require.Equal(t, 500000, aliceAll.Data.Quota)
	require.EqualValues(t, 2, aliceAll.Data.TopupCount)
	require.InDelta(t, 150, aliceAll.Data.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 1, aliceAll.Data.SubscriptionCount)

	// Single user alice scoped to enterprise market
	aliceEnt := query("/api/log/stat?username=alice_stat&market=enterprise&start_timestamp=900&end_timestamp=1100")
	require.Equal(t, 500000, aliceEnt.Data.Quota)
	require.EqualValues(t, 1, aliceEnt.Data.TopupCount)
	require.InDelta(t, 100, aliceEnt.Data.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 0, aliceEnt.Data.SubscriptionCount)

	// Non-existent username must return zero payments, never platform totals
	missing := query("/api/log/stat?username=does_not_exist&start_timestamp=900&end_timestamp=1100")
	require.Zero(t, missing.Data.Quota)
	require.Zero(t, missing.Data.TopupCount)
	require.Zero(t, missing.Data.TopupMoneyCNY)
	require.Zero(t, missing.Data.TopupMoneyUSD)
	require.Zero(t, missing.Data.SubscriptionCount)

	// Hard-deleted user whose logs and top_ups still remain must still resolve via logs
	require.NoError(t, db.Unscoped().Delete(bob).Error)
	bobAfterDelete := query("/api/log/stat?username=bob_stat&market=enterprise&start_timestamp=900&end_timestamp=1100")
	require.Equal(t, 900000, bobAfterDelete.Data.Quota)
	require.EqualValues(t, 1, bobAfterDelete.Data.TopupCount)
	require.InDelta(t, 300, bobAfterDelete.Data.TopupMoneyCNY, 0.0001)
}

func TestGetLogsSelfStatHonorsUserModelRequestAndTokenFilters(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))

	rows := []*model.Log{
		{UserId: 1, Username: "u1", TokenId: 11, Market: model.WalletMarketEnterprise, ModelName: "seedance-2.5", RequestId: "req_a", Type: model.LogTypeConsume, Quota: 1000000, CreatedAt: 1000},
		{UserId: 1, Username: "u1", TokenId: 11, Market: model.WalletMarketEnterprise, ModelName: "seedance-2.5", RequestId: "req_a", Type: model.LogTypeRefund, Quota: 200000, CreatedAt: 1010},
		{UserId: 1, Username: "u1", TokenId: 12, Market: model.WalletMarketEnterprise, ModelName: "gpt-image-2", RequestId: "req_b", Type: model.LogTypeConsume, Quota: 400000, CreatedAt: 1020},
		{UserId: 2, Username: "u2", TokenId: 11, Market: model.WalletMarketEnterprise, ModelName: "seedance-2.5", RequestId: "req_a", Type: model.LogTypeConsume, Quota: 9999999, CreatedAt: 1005},
		{UserId: 1, Username: "u1", TokenId: 11, Market: model.WalletMarketDomestic, ModelName: "seedance-2.5", RequestId: "req_a", Type: model.LogTypeConsume, Quota: 777777, CreatedAt: 1005},
	}
	for _, row := range rows {
		require.NoError(t, db.Create(row).Error)
	}

	r := gin.New()
	r.Use(middleware.SiteContext(), func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("username", "u1")
	})
	r.GET("/api/log/self/stat", GetLogsSelfStat)

	call := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beeftv.cn"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var parsed struct {
			Success bool `json:"success"`
			Data    struct {
				Quota int `json:"quota"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
		require.True(t, parsed.Success)
		return parsed.Data.Quota
	}

	require.Equal(t, 1200000, call("/api/log/self/stat?start_timestamp=900&end_timestamp=1100"))
	require.Equal(t, 800000, call("/api/log/self/stat?model_name=%20seedance-2.5%20&start_timestamp=900&end_timestamp=1100"))
	require.Equal(t, 800000, call("/api/log/self/stat?request_id=%20req_a%20&start_timestamp=900&end_timestamp=1100"))
	require.Equal(t, 400000, call("/api/log/self/stat?token_id=12&start_timestamp=900&end_timestamp=1100"))

	// Fail closed on missing/invalid user ID
	zeroStat, err := model.SumUserUsedQuota(0, 0, 900, 1100, "", "", 0, 0, "", "", model.WalletMarketEnterprise)
	require.NoError(t, err)
	require.Zero(t, zeroStat.Quota)

	rUnauth := gin.New()
	rUnauth.Use(middleware.SiteContext())
	rUnauth.GET("/api/log/self/stat", GetLogsSelfStat)
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/log/self/stat?start_timestamp=900&end_timestamp=1100", nil)
	reqUnauth.Host = "beeftv.cn"
	wUnauth := httptest.NewRecorder()
	rUnauth.ServeHTTP(wUnauth, reqUnauth)
	require.Equal(t, http.StatusUnauthorized, wUnauth.Code)
}

func TestGetUserTaskStatSeparatesSettledPendingAndFailedAcrossMarkets(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.OnlineTaskBillingLedger{}))

	tasks := []*model.Task{
		{
			TaskID: "task_settled_1", UserId: 1, Platform: constant.TaskPlatform("23"),
			Status: model.TaskStatusSuccess, Quota: 1500000, SubmitTime: 1000,
			PrivateData: model.TaskPrivateData{
				WalletMarket:          model.WalletMarketEnterprise,
				OriginalReservedQuota: 1800000,
				BillingState:          model.TaskBillingSettled,
				BillingShortfallQuota: 100000,
			},
		},
		{
			TaskID: "task_pending_1", UserId: 1, Platform: constant.TaskPlatform("23"),
			Status: model.TaskStatusInProgress, Quota: 900000, SubmitTime: 1010,
			PrivateData: model.TaskPrivateData{
				WalletMarket:          model.WalletMarketEnterprise,
				OriginalReservedQuota: 950000,
			},
		},
		{
			TaskID: "task_failed_1", UserId: 1, Platform: constant.TaskPlatform("23"),
			Status: model.TaskStatusFailure, Quota: 0, SubmitTime: 1020,
			PrivateData: model.TaskPrivateData{
				WalletMarket:          model.WalletMarketEnterprise,
				OriginalReservedQuota: 1200000,
				BillingState:          model.TaskBillingRefunded,
			},
		},
		{
			TaskID: "task_online_img_1", UserId: 1, Platform: constant.TaskPlatformOnlineImage,
			Status: model.TaskStatusSuccess, Quota: 500000, SubmitTime: 1030,
			PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise},
		},
		// Different user and different market must be excluded.
		{
			TaskID: "task_other_user", UserId: 2, Platform: constant.TaskPlatform("23"),
			Status: model.TaskStatusSuccess, Quota: 9999999, SubmitTime: 1015,
			PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise, BillingState: model.TaskBillingSettled},
		},
		{
			TaskID: "task_other_market", UserId: 1, Platform: constant.TaskPlatform("23"),
			Status: model.TaskStatusSuccess, Quota: 8888888, SubmitTime: 1015,
			PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketDomestic, BillingState: model.TaskBillingSettled},
		},
	}
	for _, task := range tasks {
		require.NoError(t, db.Create(task).Error)
	}
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{
		TaskID:         "task_online_img_1",
		UserId:         1,
		State:          model.OnlineTaskBillingStateSettled,
		FundingSource:  "wallet",
		ReservedQuota:  600000,
		ActualQuota:    450000,
		ShortfallQuota: 50000,
	}).Error)

	r := gin.New()
	r.Use(middleware.SiteContext(), func(c *gin.Context) {
		c.Set("id", 1)
	})
	r.GET("/api/task/self/stat", GetUserTaskStat)

	req := httptest.NewRequest(http.MethodGet, "/api/task/self/stat?start_timestamp=900&end_timestamp=1100", nil)
	req.Host = "beeftv.cn"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var parsed struct {
		Success bool                  `json:"success"`
		Data    model.UserTaskSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	require.True(t, parsed.Success)
	require.EqualValues(t, 4, parsed.Data.TotalCount)
	require.EqualValues(t, 2, parsed.Data.CompletedCount)
	require.EqualValues(t, 1, parsed.Data.PendingCount)
	require.EqualValues(t, 1, parsed.Data.FailedCount)
	// 1,400,000 (video settled minus shortfall) + 400,000 (online image settled minus shortfall)
	require.EqualValues(t, 1800000, parsed.Data.ChargedQuota)
	// 950,000 reserved for in-flight task
	require.EqualValues(t, 950000, parsed.Data.PendingReservedQuota)

	// Task ID filter isolates single task
	reqOne := httptest.NewRequest(http.MethodGet, "/api/task/self/stat?task_id=task_pending_1&start_timestamp=900&end_timestamp=1100", nil)
	reqOne.Host = "beeftv.cn"
	wOne := httptest.NewRecorder()
	r.ServeHTTP(wOne, reqOne)
	require.Equal(t, http.StatusOK, wOne.Code, wOne.Body.String())
	var parsedOne struct {
		Success bool                  `json:"success"`
		Data    model.UserTaskSummary `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOne.Body.Bytes(), &parsedOne))
	require.EqualValues(t, 1, parsedOne.Data.TotalCount)
	require.EqualValues(t, 0, parsedOne.Data.ChargedQuota)
	require.EqualValues(t, 950000, parsedOne.Data.PendingReservedQuota)
}

func TestBeefTVGetLogsStatIncludesMembershipOrders(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Log{},
		&model.TopUp{},
		&model.SubscriptionPlan{},
		&model.SubscriptionOrder{},
		&model.BeefTVMembershipOrder{},
	))

	alice := &model.User{Username: "alice_bt_stat", Password: "hashedpassword", AffCode: "ALICEBT1"}
	bob := &model.User{Username: "bob_bt_stat", Password: "hashedpassword", AffCode: "BOBBT1"}
	require.NoError(t, db.Create(alice).Error)
	require.NoError(t, db.Create(bob).Error)

	// Enterprise wallet top-up for alice: ¥100
	require.NoError(t, db.Create(&model.TopUp{
		UserId: alice.Id, Amount: 100, Money: 100, TradeNo: "bt_topup_alice",
		PaymentMethod: "wxpay", ProductType: model.TopUpProductTypeEnterpriseCredit,
		CompleteTime: 1000, Status: common.TopUpStatusSuccess,
	}).Error)

	// Standalone BeefTV membership orders (never written to top_ups)
	orders := []*model.BeefTVMembershipOrder{
		{
			TradeNo: "bt_order_pro_alice", UserID: alice.Id,
			Action: model.BeefTVMembershipOrderActionSubscribe, PlanCode: model.BeefTVPlanPro, PlanName: "Pro 会员",
			BillingCycle: model.BeefTVBillingCycleMonthly, AmountFen: 2990, Money: 29.90,
			PaymentMethod: "wechat_native", Status: common.TopUpStatusSuccess, CompleteTime: 1010,
		},
		{
			TradeNo: "bt_order_seats_bob", UserID: bob.Id,
			Action: model.BeefTVMembershipOrderActionAddSeats, PlanCode: model.BeefTVPlanStudio, PlanName: "Studio 团队版",
			BillingCycle: model.BeefTVBillingCycleMonthly, AddSeats: 2, AmountFen: 9900, Money: 99.00,
			PaymentMethod: "alipay_direct", Status: common.TopUpStatusSuccess, CompleteTime: 1020,
		},
		// Pending and out-of-window orders must be excluded
		{
			TradeNo: "bt_order_pending", UserID: alice.Id,
			Action: model.BeefTVMembershipOrderActionSubscribe, PlanCode: model.BeefTVPlanPro, PlanName: "Pro 会员",
			BillingCycle: model.BeefTVBillingCycleMonthly, AmountFen: 2990, Money: 29.90,
			PaymentMethod: "wechat_native", Status: common.TopUpStatusPending, CompleteTime: 0,
		},
		{
			TradeNo: "bt_order_old", UserID: alice.Id,
			Action: model.BeefTVMembershipOrderActionSubscribe, PlanCode: model.BeefTVPlanPro, PlanName: "Pro 会员",
			BillingCycle: model.BeefTVBillingCycleMonthly, AmountFen: 2990, Money: 29.90,
			PaymentMethod: "wechat_native", Status: common.TopUpStatusSuccess, CompleteTime: 500,
		},
	}
	for _, o := range orders {
		require.NoError(t, db.Create(o).Error)
	}

	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/api/log/stat", GetLogsStat)

	query := func(path string) struct {
		TopupCount             int64   `json:"topup_count"`
		TopupMoneyCNY          float64 `json:"topup_money_cny"`
		TopupError             bool    `json:"topup_error"`
		SubscriptionCount      int64   `json:"subscription_count"`
		SubscriptionMoneyCNY   float64 `json:"subscription_money_cny"`
		SubscriptionPlanCounts []struct {
			PlanTitle string `json:"plan_title"`
			Count     int64  `json:"count"`
		} `json:"subscription_plan_counts"`
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "beeftv.cn"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var parsed struct {
			Success bool `json:"success"`
			Data    struct {
				TopupCount             int64   `json:"topup_count"`
				TopupMoneyCNY          float64 `json:"topup_money_cny"`
				TopupError             bool    `json:"topup_error"`
				SubscriptionCount      int64   `json:"subscription_count"`
				SubscriptionMoneyCNY   float64 `json:"subscription_money_cny"`
				SubscriptionPlanCounts []struct {
					PlanTitle string `json:"plan_title"`
					Count     int64  `json:"count"`
				} `json:"subscription_plan_counts"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
		require.True(t, parsed.Success)
		return parsed.Data
	}

	// Enterprise market includes ¥100 topup + ¥29.90 Pro + ¥99.00 add seats = ¥228.90 across 3 paid orders
	ent := query("/api/log/stat?market=enterprise&start_timestamp=900&end_timestamp=1100")
	require.False(t, ent.TopupError)
	require.EqualValues(t, 3, ent.TopupCount)
	require.InDelta(t, 228.90, ent.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 2, ent.SubscriptionCount)
	require.InDelta(t, 128.90, ent.SubscriptionMoneyCNY, 0.0001)
	require.Len(t, ent.SubscriptionPlanCounts, 2)

	// Username filter isolates alice: ¥100 topup + ¥29.90 Pro = ¥129.90
	aliceEnt := query("/api/log/stat?username=alice_bt_stat&market=enterprise&start_timestamp=900&end_timestamp=1100")
	require.EqualValues(t, 2, aliceEnt.TopupCount)
	require.InDelta(t, 129.90, aliceEnt.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 1, aliceEnt.SubscriptionCount)
	require.InDelta(t, 29.90, aliceEnt.SubscriptionMoneyCNY, 0.0001)

	// Domestic market excludes BeefTV membership orders
	dom := query("/api/log/stat?market=domestic&start_timestamp=900&end_timestamp=1100")
	require.Zero(t, dom.TopupCount)
	require.Zero(t, dom.TopupMoneyCNY)
	require.Zero(t, dom.SubscriptionCount)

	// All markets (empty market) includes everything
	all := query("/api/log/stat?start_timestamp=900&end_timestamp=1100")
	require.EqualValues(t, 3, all.TopupCount)
	require.InDelta(t, 228.90, all.TopupMoneyCNY, 0.0001)
	require.EqualValues(t, 2, all.SubscriptionCount)
}
