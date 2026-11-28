package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MaxRechargeDiscountGrantBatch = 200

var (
	ErrRechargeDiscountEmptyBatch    = errors.New("user_ids is required")
	ErrRechargeDiscountBatchTooLarge = errors.New("too many user ids")
	ErrRechargeDiscountInvalidUser   = errors.New("invalid user id")
	ErrRechargeDiscountUserNotFound  = errors.New("user not found")
	ErrRechargeDiscountForbidden     = errors.New("insufficient permission for this account")
)

// UserRechargeDiscount is the dedicated grant row for a permanent 20% off
// global recharge. It is not stored on User so mass-assignment cannot write it.
type UserRechargeDiscount struct {
	UserID    int   `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	GrantedBy int   `json:"granted_by" gorm:"not null"`
	GrantedAt int64 `json:"granted_at" gorm:"not null"`
	SeenAt    int64 `json:"seen_at" gorm:"not null;default:0"`
}

type UserRechargeDiscountStatus struct {
	UserID        int     `json:"user_id,omitempty"`
	Enabled       bool    `json:"enabled"`
	PayRate       float64 `json:"pay_rate"`
	Permanent     bool    `json:"permanent"`
	Unlimited     bool    `json:"unlimited"`
	NoticePending bool    `json:"notice_pending"`
	GrantedAt     int64   `json:"granted_at"`
}

func disabledRechargeDiscountStatus(userID int) UserRechargeDiscountStatus {
	return UserRechargeDiscountStatus{
		UserID:  userID,
		PayRate: RechargePayRateFull,
	}
}

func statusFromRechargeDiscount(row UserRechargeDiscount) UserRechargeDiscountStatus {
	return UserRechargeDiscountStatus{
		UserID:        row.UserID,
		Enabled:       true,
		PayRate:       RechargePayRateDiscount,
		Permanent:     true,
		Unlimited:     true,
		NoticePending: row.SeenAt <= 0,
		GrantedAt:     row.GrantedAt,
	}
}

func NormalizeRechargeDiscountUserIDs(ids []int) ([]int, error) {
	if len(ids) == 0 {
		return nil, ErrRechargeDiscountEmptyBatch
	}
	if len(ids) > MaxRechargeDiscountGrantBatch {
		return nil, ErrRechargeDiscountBatchTooLarge
	}
	out := make([]int, 0, len(ids))
	seen := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrRechargeDiscountInvalidUser
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, ErrRechargeDiscountEmptyBatch
	}
	return out, nil
}

func GetUserRechargeDiscountStatus(userID int) (UserRechargeDiscountStatus, error) {
	return getUserRechargeDiscountStatus(DB, userID)
}

func GetUserRechargeDiscountStatuses(userIDs []int) ([]UserRechargeDiscountStatus, error) {
	ids, err := NormalizeRechargeDiscountUserIDs(userIDs)
	if err != nil {
		return nil, err
	}
	var statuses []UserRechargeDiscountStatus
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := assertRechargeDiscountUsersExist(tx, ids, 0, true); err != nil {
			return err
		}
		statuses = make([]UserRechargeDiscountStatus, 0, len(ids))
		for _, id := range ids {
			status, statusErr := getUserRechargeDiscountStatus(tx, id)
			if statusErr != nil {
				return statusErr
			}
			statuses = append(statuses, status)
		}
		return nil
	})
	return statuses, err
}

func GrantUserRechargeDiscounts(userIDs []int, operatorID, operatorRole int) ([]UserRechargeDiscountStatus, error) {
	ids, err := NormalizeRechargeDiscountUserIDs(userIDs)
	if err != nil {
		return nil, err
	}
	if operatorID <= 0 {
		return nil, ErrRechargeDiscountForbidden
	}
	now := common.GetTimestamp()
	var statuses []UserRechargeDiscountStatus
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := assertRechargeDiscountUsersExist(tx, ids, operatorRole, false); err != nil {
			return err
		}
		for _, id := range ids {
			row := UserRechargeDiscount{UserID: id, GrantedBy: operatorID, GrantedAt: now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		statuses = make([]UserRechargeDiscountStatus, 0, len(ids))
		for _, id := range ids {
			status, statusErr := getUserRechargeDiscountStatus(tx, id)
			if statusErr != nil {
				return statusErr
			}
			if !status.Enabled {
				return fmt.Errorf("recharge discount grant did not persist for user %d", id)
			}
			statuses = append(statuses, status)
		}
		return nil
	})
	return statuses, err
}

func MarkUserRechargeDiscountSeen(userID int) (UserRechargeDiscountStatus, error) {
	if userID <= 0 {
		return UserRechargeDiscountStatus{}, ErrRechargeDiscountInvalidUser
	}
	now := common.GetTimestamp()
	err := DB.Model(&UserRechargeDiscount{}).
		Where("user_id = ? AND seen_at = 0", userID).
		Update("seen_at", now).Error
	if err != nil {
		return UserRechargeDiscountStatus{}, err
	}
	return GetUserRechargeDiscountStatus(userID)
}

func RechargePayRateBpsForUser(userID int) (int, error) {
	return lookupRechargePayRateBps(DB, userID)
}

func lookupRechargePayRateBps(tx *gorm.DB, userID int) (int, error) {
	if userID <= 0 {
		return 0, ErrRechargeDiscountInvalidUser
	}
	var row UserRechargeDiscount
	if err := tx.Where("user_id = ?", userID).Limit(1).Find(&row).Error; err != nil {
		return 0, err
	}
	if row.UserID == 0 {
		return 0, nil
	}
	return RechargePayRateDiscountBps, nil
}

func getUserRechargeDiscountStatus(tx *gorm.DB, userID int) (UserRechargeDiscountStatus, error) {
	if userID <= 0 {
		return UserRechargeDiscountStatus{}, ErrRechargeDiscountInvalidUser
	}
	var row UserRechargeDiscount
	if err := tx.Where("user_id = ?", userID).Limit(1).Find(&row).Error; err != nil {
		return UserRechargeDiscountStatus{}, err
	}
	if row.UserID == 0 {
		return disabledRechargeDiscountStatus(userID), nil
	}
	return statusFromRechargeDiscount(row), nil
}

func assertRechargeDiscountUsersExist(tx *gorm.DB, ids []int, operatorRole int, skipRole bool) error {
	var users []User
	if err := tx.Select("id", "role").Where("id IN ?", ids).Find(&users).Error; err != nil {
		return err
	}
	if len(users) != len(ids) {
		return ErrRechargeDiscountUserNotFound
	}
	if skipRole {
		return nil
	}
	for _, user := range users {
		if operatorRole <= user.Role && operatorRole != common.RoleRootUser {
			return ErrRechargeDiscountForbidden
		}
	}
	return nil
}
