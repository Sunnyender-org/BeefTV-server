package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

const (
	SubscriptionBonusClaimTypeExistingActive = "existing_active"
	SubscriptionBonusClaimTypeNewPurchase    = "new_purchase"
	subscriptionBonusClaimStatusGranted      = "granted"
)

type SubscriptionBonusClaim struct {
	Id                 int    `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId             int    `json:"user_id" gorm:"not null;index"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"not null;default:0;index"`
	PlanId             int    `json:"plan_id" gorm:"not null;default:0;index"`
	ClaimType          string `json:"claim_type" gorm:"type:varchar(32);not null;index"`
	CampaignKey        string `json:"campaign_key" gorm:"type:varchar(80);not null;default:'';index"`
	SourceKey          string `json:"source_key" gorm:"type:varchar(160);not null;uniqueIndex:idx_sub_bonus_source"`
	GrantedQuota       int64  `json:"granted_quota" gorm:"not null;default:0"`
	Status             string `json:"status" gorm:"type:varchar(32);not null;default:'granted'"`
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint"`
}

func (SubscriptionBonusClaim) TableName() string {
	return "subscription_bonus_claims"
}

type SubscriptionBonusGrantSummary struct {
	ScannedUsers int   `json:"scanned_users"`
	GrantedUsers int   `json:"granted_users"`
	SkippedUsers int   `json:"skipped_users"`
	GrantedQuota int64 `json:"granted_quota"`
}

type SubscriptionBonusStatsSummary struct {
	TotalGrantedQuota int64                            `json:"total_granted_quota"`
	GrantedClaims     int64                            `json:"granted_claims"`
	GrantedUsers      int64                            `json:"granted_users"`
	ByType            map[string]SubscriptionBonusStat `json:"by_type"`
}

type SubscriptionBonusStat struct {
	Claims int64 `json:"claims"`
	Users  int64 `json:"users"`
	Quota  int64 `json:"quota"`
}

type SubscriptionBonusClaimRecord struct {
	Id                 int    `json:"id"`
	UserId             int    `json:"user_id"`
	Username           string `json:"username"`
	UserEmail          string `json:"user_email"`
	UserSubscriptionId int    `json:"user_subscription_id"`
	PlanId             int    `json:"plan_id"`
	PlanTitle          string `json:"plan_title"`
	ClaimType          string `json:"claim_type"`
	CampaignKey        string `json:"campaign_key"`
	SourceKey          string `json:"source_key"`
	GrantedQuota       int64  `json:"granted_quota"`
	Status             string `json:"status"`
	CreatedAt          int64  `json:"created_at"`
	UpdatedAt          int64  `json:"updated_at"`
}

func existingActiveSubscriptionBonusSourceKey(campaignKey string, userId int) string {
	return fmt.Sprintf("existing_active:%s:user:%d", campaignKey, userId)
}

func newPurchaseSubscriptionBonusSourceKey(tradeNo string) string {
	return "subscription_order:" + tradeNo
}

func grantSubscriptionBonus(userId, userSubscriptionId, planId int, claimType, campaignKey, sourceKey string, quota int64) (bool, error) {
	if userId <= 0 {
		return false, errors.New("invalid user id")
	}
	if claimType == "" || sourceKey == "" {
		return false, errors.New("invalid subscription bonus claim key")
	}
	if quota <= 0 {
		return false, nil
	}
	if quota > MaxSingleQuotaIncrease {
		return false, fmt.Errorf("subscription bonus quota %d exceeds single-increase cap", quota)
	}
	now := common.GetTimestamp()
	claim := &SubscriptionBonusClaim{
		UserId:             userId,
		UserSubscriptionId: userSubscriptionId,
		PlanId:             planId,
		ClaimType:          claimType,
		CampaignKey:        campaignKey,
		SourceKey:          sourceKey,
		GrantedQuota:       quota,
		Status:             subscriptionBonusClaimStatusGranted,
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing SubscriptionBonusClaim
		res := tx.Where("source_key = ?", sourceKey).Limit(1).Find(&existing)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			return errAlreadyGranted
		}
		if err := tx.Create(claim).Error; err != nil {
			if readErr := tx.Where("source_key = ?", sourceKey).First(&existing).Error; readErr == nil {
				return errAlreadyGranted
			}
			return err
		}
		updateRes := tx.Model(&User{}).Where("id = ?", userId).
			Update("quota", gorm.Expr("quota + ?", quota))
		if updateRes.Error != nil {
			return updateRes.Error
		}
		if updateRes.RowsAffected == 0 {
			return fmt.Errorf("subscription bonus target user %d not found", userId)
		}
		return nil
	})
	if errors.Is(err, errAlreadyGranted) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if quota > 0 {
		ResetWalletQuotaAlertIfRecovered(userId, WalletMarketDomestic)
	}
	go func() {
		_ = cacheIncrUserQuota(userId, quota)
	}()
	if claimType != SubscriptionBonusClaimTypeNewPurchase {
		// New purchases already get a user-facing "会员购买赠送" log from the order completion path.
		RecordActivityRewardNotice(userId, "会员赠送已到账", fmt.Sprintf(
			"会员赠送活动：类型 %s，活动 key %s，订阅 #%d，计划 #%d，发放 %s",
			claimType, campaignKey, userSubscriptionId, planId, logger.FormatQuota(int(quota))))
	}
	return true, nil
}

func GrantExistingActiveSubscriptionBonuses() (*SubscriptionBonusGrantSummary, error) {
	setting := operation_setting.GetSubscriptionBonusSetting()
	if setting == nil || !setting.Enabled {
		return nil, errors.New("会员赠送活动未启用，请先保存并启用设置")
	}
	if !setting.ExistingActiveGrantEnabled {
		return nil, errors.New("当前 active 会员赠送未启用，请先保存并启用设置")
	}
	campaignKey := setting.NormalizedCampaignKey()
	if err := operation_setting.ValidateSubscriptionBonusCampaignKey(campaignKey); err != nil {
		return nil, err
	}
	bonus := setting.ExistingActiveBonus
	if bonus <= 0 {
		return nil, errors.New("existing active subscription bonus must be positive")
	}

	now := GetDBTimestamp()
	var subs []UserSubscription
	if err := DB.Where("status = ? AND start_time <= ? AND end_time > ?", "active", now, now).
		Order("user_id asc, end_time desc, id desc").
		Find(&subs).Error; err != nil {
		return nil, err
	}

	seenUsers := map[int]struct{}{}
	summary := &SubscriptionBonusGrantSummary{}
	for _, sub := range subs {
		if _, ok := seenUsers[sub.UserId]; ok {
			continue
		}
		seenUsers[sub.UserId] = struct{}{}
		summary.ScannedUsers++
		granted, err := grantSubscriptionBonus(
			sub.UserId,
			sub.Id,
			sub.PlanId,
			SubscriptionBonusClaimTypeExistingActive,
			campaignKey,
			existingActiveSubscriptionBonusSourceKey(campaignKey, sub.UserId),
			bonus,
		)
		if err != nil {
			return summary, err
		}
		if granted {
			summary.GrantedUsers++
			summary.GrantedQuota += bonus
		} else {
			summary.SkippedUsers++
		}
	}
	return summary, nil
}

func GrantNewPurchaseSubscriptionBonus(userId, userSubscriptionId, planId int, tradeNo string) (bool, int64, error) {
	if tradeNo == "" {
		return false, 0, errors.New("subscription trade_no is empty")
	}
	setting := operation_setting.GetSubscriptionBonusSetting()
	bonus := setting.BonusForPlan(planId)
	if bonus <= 0 {
		return false, 0, nil
	}
	granted, err := grantSubscriptionBonus(
		userId,
		userSubscriptionId,
		planId,
		SubscriptionBonusClaimTypeNewPurchase,
		"",
		newPurchaseSubscriptionBonusSourceKey(tradeNo),
		bonus,
	)
	if err != nil {
		return false, bonus, err
	}
	return granted, bonus, nil
}

func GetSubscriptionBonusStatsSummary() (*SubscriptionBonusStatsSummary, error) {
	out := &SubscriptionBonusStatsSummary{ByType: map[string]SubscriptionBonusStat{}}
	var total struct {
		Quota  int64
		Claims int64
		Users  int64
	}
	if err := DB.Model(&SubscriptionBonusClaim{}).
		Where("status = ?", subscriptionBonusClaimStatusGranted).
		Select("COALESCE(SUM(granted_quota),0) AS quota, COUNT(*) AS claims, COUNT(DISTINCT user_id) AS users").
		Scan(&total).Error; err != nil {
		return nil, err
	}
	out.TotalGrantedQuota = total.Quota
	out.GrantedClaims = total.Claims
	out.GrantedUsers = total.Users

	var rows []struct {
		ClaimType string
		Quota     int64
		Claims    int64
		Users     int64
	}
	if err := DB.Model(&SubscriptionBonusClaim{}).
		Where("status = ?", subscriptionBonusClaimStatusGranted).
		Select("claim_type, COALESCE(SUM(granted_quota),0) AS quota, COUNT(*) AS claims, COUNT(DISTINCT user_id) AS users").
		Group("claim_type").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out.ByType[row.ClaimType] = SubscriptionBonusStat{
			Claims: row.Claims,
			Users:  row.Users,
			Quota:  row.Quota,
		}
	}
	return out, nil
}

func ListSubscriptionBonusClaimRecords(startIdx, pageSize int) ([]SubscriptionBonusClaimRecord, int64, error) {
	if startIdx < 0 {
		startIdx = 0
	}
	if pageSize <= 0 {
		pageSize = 20
	}

	baseQuery := func() *gorm.DB {
		return DB.Model(&SubscriptionBonusClaim{}).
			Joins("LEFT JOIN users ON users.id = subscription_bonus_claims.user_id").
			Joins("LEFT JOIN subscription_plans ON subscription_plans.id = subscription_bonus_claims.plan_id")
	}

	var total int64
	if err := baseQuery().Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var records []SubscriptionBonusClaimRecord
	err := baseQuery().Select(
		"subscription_bonus_claims.id, subscription_bonus_claims.user_id, users.username, users.email AS user_email, " +
			"subscription_bonus_claims.user_subscription_id, subscription_bonus_claims.plan_id, subscription_plans.title AS plan_title, " +
			"subscription_bonus_claims.claim_type, subscription_bonus_claims.campaign_key, subscription_bonus_claims.source_key, subscription_bonus_claims.granted_quota, " +
			"subscription_bonus_claims.status, subscription_bonus_claims.created_at, subscription_bonus_claims.updated_at",
	).
		Order("subscription_bonus_claims.id desc").
		Offset(startIdx).
		Limit(pageSize).
		Scan(&records).Error
	if err != nil {
		return nil, 0, err
	}
	return records, total, nil
}
