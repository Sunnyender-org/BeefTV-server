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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSubscriptionBonusControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionBonusClaim{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))

	t.Cleanup(func() {
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func withControllerSubscriptionBonusSetting(t *testing.T, fn func(*operation_setting.SubscriptionBonusSetting)) {
	t.Helper()
	setting := operation_setting.GetSubscriptionBonusSetting()
	prev := *setting
	prevGrants := append([]operation_setting.SubscriptionBonusPlanGrant(nil), setting.NewPurchasePlanGrants...)
	t.Cleanup(func() {
		*setting = prev
		setting.NewPurchasePlanGrants = prevGrants
	})
	fn(setting)
}

func TestGrantExistingActiveSubscriptionBonusDisabledReturnsErrorResponse(t *testing.T) {
	setupSubscriptionBonusControllerTestDB(t)
	withControllerSubscriptionBonusSetting(t, func(s *operation_setting.SubscriptionBonusSetting) {
		s.Enabled = false
		s.ExistingActiveGrantEnabled = true
		s.ExistingActiveCampaignKey = "controller-disabled"
		s.ExistingActiveBonus = 1000
	})

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/option/subscription_bonus/grant_existing_active", nil, 1)
	GrantExistingActiveSubscriptionBonus(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "未启用")
}

func TestListSubscriptionBonusClaimRecordsReturnsUserInfo(t *testing.T) {
	db := setupSubscriptionBonusControllerTestDB(t)
	now := common.GetTimestamp()
	user := &model.User{Username: "claim-reader", Email: "claim-reader@example.com", Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	plan := &model.SubscriptionPlan{
		Title:         "记录会员",
		PriceAmount:   10,
		Currency:      "USD",
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		Enabled:       true,
		TotalAmount:   1000,
	}
	require.NoError(t, db.Create(plan).Error)
	claim := &model.SubscriptionBonusClaim{
		UserId:             user.Id,
		UserSubscriptionId: 7,
		PlanId:             plan.Id,
		ClaimType:          model.SubscriptionBonusClaimTypeExistingActive,
		CampaignKey:        "records-controller",
		SourceKey:          "existing_active:records-controller:user:1",
		GrantedQuota:       5000000,
		Status:             "granted",
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	require.NoError(t, db.Create(claim).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/option/subscription_bonus/claims?p=1&size=20", nil, 1)
	ListSubscriptionBonusClaimRecords(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	assert.True(t, response.Success)
	assert.Contains(t, string(response.Data), "claim-reader")
	assert.Contains(t, string(response.Data), "claim-reader@example.com")
	assert.Contains(t, string(response.Data), "记录会员")
	assert.Contains(t, string(response.Data), "records-controller")
}
