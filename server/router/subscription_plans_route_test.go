package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSubscriptionPlansRouteTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	prevUsingSQLite := common.UsingSQLite
	prevUsingMySQL := common.UsingMySQL
	prevUsingPostgreSQL := common.UsingPostgreSQL
	prevRedisEnabled := common.RedisEnabled
	prevGlobalAPIRateLimitEnable := common.GlobalApiRateLimitEnable
	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevNewUserDiscountSetting := *operation_setting.GetSubscriptionNewUserDiscountSetting()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.GlobalApiRateLimitEnable = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	*operation_setting.GetSubscriptionNewUserDiscountSetting() = operation_setting.SubscriptionNewUserDiscountSetting{
		Enabled:    true,
		Discount:   operation_setting.DefaultSubscriptionNewUserDiscountRate,
		WindowDays: operation_setting.DefaultSubscriptionNewUserDiscountWindowDays,
	}

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.UserSubscription{},
		&model.AnalyticsUserAttribution{},
	))
	require.NoError(t, model.EnsureSQLiteSubscriptionTables())

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		*operation_setting.GetSubscriptionNewUserDiscountSetting() = prevNewUserDiscountSetting
		common.UsingSQLite = prevUsingSQLite
		common.UsingMySQL = prevUsingMySQL
		common.UsingPostgreSQL = prevUsingPostgreSQL
		common.RedisEnabled = prevRedisEnabled
		common.GlobalApiRateLimitEnable = prevGlobalAPIRateLimitEnable
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	return db
}

func TestSubscriptionPlansRouteUsesOptionalSessionForNewUserDiscount(t *testing.T) {
	db := setupSubscriptionPlansRouteTestDB(t)
	now := common.GetTimestamp()

	user := &model.User{
		Username: "subscription-plans-session-user",
		Password: "x",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.AnalyticsUserAttribution{
		UserID:       user.Id,
		RegisteredAt: now - 3600,
		LastEventAt:  now - 3600,
	}).Error)
	plan := &model.SubscriptionPlan{
		Title:             "Basic会员",
		PriceAmount:       150,
		Currency:          "CNY",
		RenewalDiscount:   0.95,
		QuarterlyDiscount: 0.9,
		DurationUnit:      model.SubscriptionDurationMonth,
		DurationValue:     1,
		Enabled:           true,
		TotalAmount:       1000,
	}
	require.NoError(t, db.Create(plan).Error)
	require.NoError(t, db.Create(&model.UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: plan.TotalAmount,
		StartTime:   now - 3600,
		EndTime:     now + 3600,
		Status:      "active",
		Source:      "order",
	}).Error)

	engine := gin.New()
	store := cookie.NewStore([]byte("subscription-plans-route-test-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/set-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)

	loginRecorder := httptest.NewRecorder()
	engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/set-session", nil))
	require.Equal(t, http.StatusNoContent, loginRecorder.Code)
	require.NotEmpty(t, loginRecorder.Result().Cookies())

	request := httptest.NewRequest(http.MethodGet, "/api/subscription/plans", nil)
	for _, c := range loginRecorder.Result().Cookies() {
		request.AddCookie(c)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		Success bool `json:"success"`
		Data    []struct {
			NewUserDiscountAvailable bool `json:"new_user_discount_available"`
			NewUserDiscount          int  `json:"new_user_discount"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data, 1)
	require.False(t, response.Data[0].NewUserDiscountAvailable)
	require.Zero(t, response.Data[0].NewUserDiscount)
}
