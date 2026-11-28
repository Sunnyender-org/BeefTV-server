package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTopupSupplyPackControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	prevUsingSQLite := common.UsingSQLite
	prevUsingMySQL := common.UsingMySQL
	prevUsingPostgreSQL := common.UsingPostgreSQL
	prevRedisEnabled := common.RedisEnabled
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.TopUp{},
		&model.SubscriptionOrder{},
		&model.UserWallet{},
		&model.AffiliateWallet{},
		&model.AffiliateRateOverride{},
		&model.AffiliateOrderFreeze{},
		&model.AffiliateAward{},
		&model.AffiliateClawback{},
		&model.AffiliateLedger{},
		&model.Log{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "supply-pack-user",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}).Error)

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevUsingSQLite
		common.UsingMySQL = prevUsingMySQL
		common.UsingPostgreSQL = prevUsingPostgreSQL
		common.RedisEnabled = prevRedisEnabled
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func withControllerSupplyPackSetting(t *testing.T, setting operation_setting.SupplyPackSetting) {
	t.Helper()
	current := operation_setting.GetSupplyPackSetting()
	prev := *current
	*current = setting.Normalized()
	t.Cleanup(func() {
		*current = prev
	})
}

func withControllerNewUserPackSetting(t *testing.T, setting operation_setting.SupplyPackSetting) {
	t.Helper()
	current := operation_setting.GetNewUserPackSetting()
	prev := *current
	*current = setting.Normalized()
	t.Cleanup(func() {
		*current = prev
	})
}

func withControllerTopupPaymentSetting(t *testing.T) {
	t.Helper()
	prevPrice := operation_setting.Price
	prevMinTopUp := operation_setting.MinTopUp
	prevPayAddress := operation_setting.PayAddress
	prevEpayId := operation_setting.EpayId
	prevEpayKey := operation_setting.EpayKey

	operation_setting.Price = 7.3
	operation_setting.MinTopUp = 1
	operation_setting.PayAddress = "http://127.0.0.1:3999/epay"
	operation_setting.EpayId = "smoke-epay-id"
	operation_setting.EpayKey = "smoke-epay-key"

	t.Cleanup(func() {
		operation_setting.Price = prevPrice
		operation_setting.MinTopUp = prevMinTopUp
		operation_setting.PayAddress = prevPayAddress
		operation_setting.EpayId = prevEpayId
		operation_setting.EpayKey = prevEpayKey
	})
}

func TestRequestEpaySupplyPackChargesPayAmountAndGrantsConfiguredAmount(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerSupplyPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "dragon-boat-smoke",
		Name:                   "端午补给包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		PendingOrderTTLSeconds: 1800,
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{
		"amount":         50,
		"payment_method": "alipay",
		"supply_pack":    true,
	}, 1)
	RequestEpay(ctx)

	var response struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
		URL     string            `json:"url"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "success", response.Message)
	require.Equal(t, "182.50", response.Data["money"])
	require.Equal(t, "端午补给包", response.Data["name"])
	require.NotEmpty(t, response.URL)

	var topUp model.TopUp
	require.NoError(t, db.First(&topUp).Error)
	require.EqualValues(t, 50, topUp.Amount)
	require.InDelta(t, 182.50, topUp.Money, 0.000001)
	require.Equal(t, model.TopUpProductTypeSupplyPack, topUp.ProductType)
	require.Equal(t, "dragon-boat-smoke", topUp.ProductKey)
	require.Equal(t, "端午补给包", topUp.ProductName)
	require.EqualValues(t, 25, topUp.ProductPayAmount)
}

func TestRequestAmountSupplyPackChargesPayAmount(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerSupplyPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "dragon-boat-amount",
		Name:                   "端午补给包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		PendingOrderTTLSeconds: 1800,
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/amount", map[string]any{
		"amount":      50,
		"supply_pack": true,
	}, 1)
	RequestAmount(ctx)

	var response struct {
		Message string `json:"message"`
		Data    string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "success", response.Message)
	require.Equal(t, "182.50", response.Data)
}

func TestRequestEpayNewUserPackChargesPayAmountAndGrantsConfiguredAmount(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerTopupPaymentSetting(t)
	withControllerNewUserPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "new-user-smoke",
		Name:                   "新人福利包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		PendingOrderTTLSeconds: 1800,
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/pay", map[string]any{
		"amount":         50,
		"payment_method": "alipay",
		"new_user_pack":  true,
	}, 1)
	RequestEpay(ctx)

	var response struct {
		Message string            `json:"message"`
		Data    map[string]string `json:"data"`
		URL     string            `json:"url"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "success", response.Message)
	require.Equal(t, "182.50", response.Data["money"])
	require.Equal(t, "新人福利包", response.Data["name"])
	require.NotEmpty(t, response.URL)

	var topUp model.TopUp
	require.NoError(t, db.First(&topUp).Error)
	require.EqualValues(t, 50, topUp.Amount)
	require.InDelta(t, 182.50, topUp.Money, 0.000001)
	require.Equal(t, model.TopUpProductTypeSupplyPack, topUp.ProductType)
	require.Equal(t, "new-user-smoke", topUp.ProductKey)
	require.Equal(t, "新人福利包", topUp.ProductName)
	require.EqualValues(t, 25, topUp.ProductPayAmount)
}

func TestGetTopUpInfoNewUserPackHiddenAfterSuccessfulTopup(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)
	withControllerNewUserPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "new-user-visible",
		Name:                   "新人福利包",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		PendingOrderTTLSeconds: 1800,
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, 1)
	GetTopUpInfo(ctx)

	var firstResponse struct {
		Success bool `json:"success"`
		Data    struct {
			NewUserPack struct {
				Visible   bool   `json:"visible"`
				Available bool   `json:"available"`
				Key       string `json:"key"`
			} `json:"new_user_pack"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &firstResponse))
	require.True(t, firstResponse.Success)
	require.True(t, firstResponse.Data.NewUserPack.Visible)
	require.True(t, firstResponse.Data.NewUserPack.Available)
	require.Equal(t, "new-user-visible", firstResponse.Data.NewUserPack.Key)

	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         10,
		TradeNo:       "paid-before-new-user-pack",
		PaymentMethod: "alipay",
		CreateTime:    common.GetTimestamp(),
		CompleteTime:  common.GetTimestamp(),
		Status:        common.TopUpStatusSuccess,
	}).Error)

	ctx, recorder = newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, 1)
	GetTopUpInfo(ctx)

	var secondResponse struct {
		Success bool `json:"success"`
		Data    struct {
			NewUserPack struct {
				Visible           bool   `json:"visible"`
				Available         bool   `json:"available"`
				UnavailableReason string `json:"unavailable_reason"`
			} `json:"new_user_pack"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &secondResponse))
	require.True(t, secondResponse.Success)
	require.False(t, secondResponse.Data.NewUserPack.Visible)
	require.False(t, secondResponse.Data.NewUserPack.Available)
	require.Equal(t, "新人福利包仅限未充值新人购买", secondResponse.Data.NewUserPack.UnavailableReason)
}

func TestGetNewUserPackPreviewReturnsConfiguredOffer(t *testing.T) {
	setupTopupSupplyPackControllerTestDB(t)
	withControllerNewUserPackSetting(t, operation_setting.SupplyPackSetting{
		Enabled:                true,
		Key:                    "new-user-preview",
		Name:                   "新人福利包",
		Badge:                  "新人专享",
		Description:            "25 元购买 50 元额度，仅限新人首单一次",
		PayAmount:              25,
		GrantAmount:            50,
		LimitPeriod:            operation_setting.SupplyPackLimitOnce,
		PendingOrderTTLSeconds: 1800,
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/topup/new-user-pack", nil, 0)
	GetNewUserPackPreview(ctx)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			PreviewOnly bool   `json:"preview_only"`
			Visible     bool   `json:"visible"`
			Available   bool   `json:"available"`
			Key         string `json:"key"`
			Name        string `json:"name"`
			Badge       string `json:"badge"`
			Description string `json:"description"`
			PayAmount   int64  `json:"pay_amount"`
			GrantAmount int64  `json:"grant_amount"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.True(t, response.Data.PreviewOnly)
	require.True(t, response.Data.Visible)
	require.True(t, response.Data.Available)
	require.Equal(t, "new-user-preview", response.Data.Key)
	require.Equal(t, "新人福利包", response.Data.Name)
	require.Equal(t, "新人专享", response.Data.Badge)
	require.Equal(t, "25 元购买 50 元额度，仅限新人首单一次", response.Data.Description)
	require.EqualValues(t, 25, response.Data.PayAmount)
	require.EqualValues(t, 50, response.Data.GrantAmount)
}

func TestGetTopUpInfoNewUserStatusTracksPaidHistory(t *testing.T) {
	db := setupTopupSupplyPackControllerTestDB(t)

	decodeStatus := func(userID int) struct {
		Unpaid                    bool `json:"unpaid"`
		HasSuccessfulTopup        bool `json:"has_successful_topup"`
		HasSuccessfulSubscription bool `json:"has_successful_subscription"`
		HasSuccessfulPayment      bool `json:"has_successful_payment"`
	} {
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/user/topup/info", nil, userID)
		GetTopUpInfo(ctx)

		var response struct {
			Success bool `json:"success"`
			Data    struct {
				NewUserStatus struct {
					Unpaid                    bool `json:"unpaid"`
					HasSuccessfulTopup        bool `json:"has_successful_topup"`
					HasSuccessfulSubscription bool `json:"has_successful_subscription"`
					HasSuccessfulPayment      bool `json:"has_successful_payment"`
				} `json:"new_user_status"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		require.True(t, response.Success)
		return response.Data.NewUserStatus
	}

	firstStatus := decodeStatus(1)
	require.True(t, firstStatus.Unpaid)
	require.False(t, firstStatus.HasSuccessfulPayment)

	require.NoError(t, db.Create(&model.TopUp{
		UserId:        1,
		Amount:        10,
		Money:         10,
		TradeNo:       "new-user-status-topup",
		PaymentMethod: "alipay",
		CreateTime:    common.GetTimestamp(),
		CompleteTime:  common.GetTimestamp(),
		Status:        common.TopUpStatusSuccess,
	}).Error)

	secondStatus := decodeStatus(1)
	require.False(t, secondStatus.Unpaid)
	require.True(t, secondStatus.HasSuccessfulTopup)
	require.True(t, secondStatus.HasSuccessfulPayment)

	require.NoError(t, db.Create(&model.SubscriptionOrder{
		UserId:        2,
		PlanId:        1,
		Money:         9,
		TradeNo:       "new-user-status-subscription",
		PaymentMethod: "alipay",
		Status:        common.TopUpStatusSuccess,
		CreateTime:    common.GetTimestamp(),
		CompleteTime:  common.GetTimestamp(),
	}).Error)

	thirdStatus := decodeStatus(2)
	require.False(t, thirdStatus.Unpaid)
	require.True(t, thirdStatus.HasSuccessfulSubscription)
	require.True(t, thirdStatus.HasSuccessfulPayment)
}
