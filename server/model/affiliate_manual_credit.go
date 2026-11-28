package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AffiliateManualCreditStatusGranted  = "granted"
	AffiliateManualCreditStatusReversed = "reversed"

	affiliateManualCreditIdempotencyKeyMinLength = 16
	affiliateManualCreditIdempotencyKeyMaxLength = 80
	affiliateManualCreditReasonMaxRunes          = 255
	// users.aff_quota and users.aff_history are signed INT columns on MySQL
	// and PostgreSQL, even though the Go fields are int on 64-bit hosts.
	affiliateManualCreditMaxStoredQuota int64 = 1<<31 - 1
)

var (
	ErrAffiliateManualCreditIdempotencyConflict  = errors.New("该幂等键已用于其他返佣补记，请重新打开弹窗后重试")
	ErrAffiliateManualCreditReverseStateConflict = errors.New("返佣补记流水状态已变化，请刷新后重试")
)

// AffiliateManualCredit is the authoritative ledger for administrator-created
// affiliate commission credits. It is deliberately separate from
// AffiliateWithdrawal: a credit increases both current and lifetime affiliate
// earnings, while a withdrawal only settles current earnings.
type AffiliateManualCredit struct {
	Id                int    `json:"id" gorm:"primaryKey;autoIncrement"`
	UserId            int    `json:"user_id" gorm:"not null;index;uniqueIndex:ux_aff_credit_user_key,priority:1"`
	AdminId           int    `json:"admin_id" gorm:"not null;index"`
	Amount            int64  `json:"amount" gorm:"not null"`
	Reason            string `json:"reason" gorm:"type:varchar(255);not null"`
	IdempotencyKey    string `json:"-" gorm:"type:varchar(80);not null;uniqueIndex:ux_aff_credit_user_key,priority:2"`
	ClaimToken        string `json:"-" gorm:"type:varchar(36);not null;uniqueIndex:ux_aff_credit_claim"`
	Status            string `json:"status" gorm:"type:varchar(16);not null;default:'granted';index"`
	ReversedByAdminId int    `json:"reversed_by_admin_id" gorm:"not null;default:0;index"`
	ReverseReason     string `json:"reverse_reason,omitempty" gorm:"type:varchar(255);not null;default:''"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt         int64  `json:"updated_at" gorm:"bigint"`
	ReversedAt        int64  `json:"reversed_at" gorm:"bigint;not null;default:0;index"`
}

func (AffiliateManualCredit) TableName() string {
	return "affiliate_manual_credits"
}

type AffiliateManualCreditResult struct {
	Credit          *AffiliateManualCredit `json:"credit"`
	AffQuota        int                    `json:"aff_quota"`
	AffHistoryQuota int                    `json:"aff_history_quota"`
	Replayed        bool                   `json:"replayed"`
}

func normalizeAffiliateManualCreditReason(reason string) (string, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	runeCount := len([]rune(reason))
	if runeCount == 0 {
		return "", errors.New("补记原因不能为空")
	}
	if runeCount > affiliateManualCreditReasonMaxRunes {
		return "", fmt.Errorf("补记原因不能超过 %d 个字符", affiliateManualCreditReasonMaxRunes)
	}
	return reason, nil
}

func normalizeAffiliateManualCreditIdempotencyKey(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) < affiliateManualCreditIdempotencyKeyMinLength ||
		len(value) > affiliateManualCreditIdempotencyKeyMaxLength {
		return "", errors.New("无效的幂等键")
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '-' ||
			char == '_' {
			continue
		}
		return "", errors.New("无效的幂等键")
	}
	return value, nil
}

func newAffiliateManualCreditClaimToken() (string, error) {
	token, err := uuid.NewRandom()
	if err != nil {
		return "", fmt.Errorf("生成返佣补记 claim token 失败: %w", err)
	}
	value := token.String()
	if value == "" {
		return "", errors.New("生成返佣补记 claim token 失败")
	}
	return value, nil
}

func affiliateManualCreditMatches(
	credit *AffiliateManualCredit,
	userId int,
	adminId int,
	amount int64,
	reason string,
) bool {
	return credit != nil &&
		credit.UserId == userId &&
		credit.AdminId == adminId &&
		credit.Amount == amount &&
		credit.Reason == reason
}

func affiliateManualCreditBalancesWithDB(tx *gorm.DB, userId int) (int, int, error) {
	var user User
	if err := tx.Select("id", "aff_quota", "aff_history").
		Where("id = ?", userId).
		First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, errors.New("用户不存在")
		}
		return 0, 0, err
	}
	return user.AffQuota, user.AffHistoryQuota, nil
}

// CreateAffiliateManualCredit creates a replay-safe manual affiliate credit.
//
// The winner is identified by a server-generated UUID stored with the
// candidate row, never by dialect-dependent Create.RowsAffected semantics.
// Only the transaction whose UUID matches the stored row may increase money.
func CreateAffiliateManualCredit(
	userId int,
	adminId int,
	amount int64,
	reason string,
	idempotencyKey string,
) (*AffiliateManualCreditResult, error) {
	if userId <= 0 {
		return nil, errors.New("无效用户")
	}
	if adminId <= 0 {
		return nil, errors.New("无效管理员")
	}
	if amount <= 0 {
		return nil, errors.New("补记金额必须大于 0")
	}
	if amount > MaxSingleQuotaIncrease {
		return nil, errors.New("补记金额超过单次安全上限")
	}
	if amount > affiliateManualCreditMaxStoredQuota {
		return nil, errors.New("补记金额超过返佣余额字段安全上限")
	}

	var err error
	reason, err = normalizeAffiliateManualCreditReason(reason)
	if err != nil {
		return nil, err
	}
	idempotencyKey, err = normalizeAffiliateManualCreditIdempotencyKey(idempotencyKey)
	if err != nil {
		return nil, err
	}
	claimToken, err := newAffiliateManualCreditClaimToken()
	if err != nil {
		return nil, err
	}

	now := common.GetTimestamp()
	candidate := &AffiliateManualCredit{
		UserId:         userId,
		AdminId:        adminId,
		Amount:         amount,
		Reason:         reason,
		IdempotencyKey: idempotencyKey,
		ClaimToken:     claimToken,
		Status:         AffiliateManualCreditStatusGranted,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	result := &AffiliateManualCreditResult{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		createResult := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "user_id"},
				{Name: "idempotency_key"},
			},
			DoNothing: true,
		}).Create(candidate)
		if createResult.Error != nil {
			return createResult.Error
		}

		var stored AffiliateManualCredit
		if err := tx.Where(
			"user_id = ? AND idempotency_key = ?",
			userId,
			idempotencyKey,
		).First(&stored).Error; err != nil {
			return err
		}

		if stored.ClaimToken != claimToken {
			if !affiliateManualCreditMatches(&stored, userId, adminId, amount, reason) {
				return ErrAffiliateManualCreditIdempotencyConflict
			}
			affQuota, affHistoryQuota, err := affiliateManualCreditBalancesWithDB(tx, userId)
			if err != nil {
				return err
			}
			result.Credit = &stored
			result.AffQuota = affQuota
			result.AffHistoryQuota = affHistoryQuota
			result.Replayed = true
			return nil
		}

		maxCurrentValue := affiliateManualCreditMaxStoredQuota - amount
		updateResult := tx.Model(&User{}).
			Where(
				"id = ? AND aff_quota <= ? AND aff_history <= ?",
				userId,
				maxCurrentValue,
				maxCurrentValue,
			).
			Updates(map[string]any{
				"aff_quota":   gorm.Expr("aff_quota + ?", amount),
				"aff_history": gorm.Expr("aff_history + ?", amount),
			})
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if updateResult.RowsAffected != 1 {
			var count int64
			if err := tx.Model(&User{}).Where("id = ?", userId).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return errors.New("用户不存在")
			}
			return errors.New("返佣余额超过安全范围，已拒绝补记")
		}

		affQuota, affHistoryQuota, err := affiliateManualCreditBalancesWithDB(tx, userId)
		if err != nil {
			return err
		}
		result.Credit = &stored
		result.AffQuota = affQuota
		result.AffHistoryQuota = affHistoryQuota
		return nil
	})
	if err != nil {
		return nil, err
	}

	if !result.Replayed {
		RecordActivityRewardNotice(userId, "人工补记邀请返佣已到账", fmt.Sprintf(
			"人工补记邀请返佣 %s（流水 #%d）",
			logger.LogQuota(int(amount)),
			result.Credit.Id,
		))
		common.SysLog(fmt.Sprintf(
			"admin manual affiliate credit granted: admin_id=%d user_id=%d amount=%d reason=%q ledger_id=%d",
			adminId,
			userId,
			amount,
			reason,
			result.Credit.Id,
		))
	}
	return result, nil
}

func ListAffiliateManualCredits(
	userId int,
	offset int,
	limit int,
) (credits []AffiliateManualCredit, total int64, err error) {
	if userId <= 0 {
		return nil, 0, errors.New("无效用户")
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := DB.Model(&AffiliateManualCredit{}).Where("user_id = ?", userId)
	if err = query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	err = query.Order("created_at desc, id desc").Offset(offset).Limit(limit).Find(&credits).Error
	return credits, total, err
}

// ReverseAffiliateManualCredit reverses exactly one still-granted manual
// credit. It never performs a partial reversal and never deducts other wallet
// balances when the current affiliate balance is insufficient.
func ReverseAffiliateManualCredit(
	userId int,
	creditId int,
	adminId int,
	reason string,
) (*AffiliateManualCreditResult, error) {
	if userId <= 0 || creditId <= 0 {
		return nil, errors.New("无效返佣补记流水")
	}
	if adminId <= 0 {
		return nil, errors.New("无效管理员")
	}
	var err error
	reason, err = normalizeAffiliateManualCreditReason(reason)
	if err != nil {
		return nil, err
	}

	now := common.GetTimestamp()
	result := &AffiliateManualCreditResult{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		reverseResult := tx.Model(&AffiliateManualCredit{}).
			Where(
				"id = ? AND user_id = ? AND status = ?",
				creditId,
				userId,
				AffiliateManualCreditStatusGranted,
			).
			Updates(map[string]any{
				"status":               AffiliateManualCreditStatusReversed,
				"reversed_by_admin_id": adminId,
				"reverse_reason":       reason,
				"reversed_at":          now,
				"updated_at":           now,
			})
		if reverseResult.Error != nil {
			return reverseResult.Error
		}
		if reverseResult.RowsAffected != 1 {
			return ErrAffiliateManualCreditReverseStateConflict
		}

		var stored AffiliateManualCredit
		if err := tx.Where("id = ? AND user_id = ?", creditId, userId).First(&stored).Error; err != nil {
			return err
		}

		updateResult := tx.Model(&User{}).
			Where(
				"id = ? AND aff_quota >= ? AND aff_history >= ?",
				userId,
				stored.Amount,
				stored.Amount,
			).
			Updates(map[string]any{
				"aff_quota":   gorm.Expr("aff_quota - ?", stored.Amount),
				"aff_history": gorm.Expr("aff_history - ?", stored.Amount),
			})
		if updateResult.Error != nil {
			return updateResult.Error
		}
		if updateResult.RowsAffected != 1 {
			affQuota, affHistoryQuota, balanceErr := affiliateManualCreditBalancesWithDB(tx, userId)
			if balanceErr != nil {
				return balanceErr
			}
			return fmt.Errorf(
				"当前返佣余额不足，无法整笔撤销：需要 %s，待使用 %s，累计 %s",
				logger.LogQuota(int(stored.Amount)),
				logger.LogQuota(affQuota),
				logger.LogQuota(affHistoryQuota),
			)
		}

		affQuota, affHistoryQuota, err := affiliateManualCreditBalancesWithDB(tx, userId)
		if err != nil {
			return err
		}
		result.Credit = &stored
		result.AffQuota = affQuota
		result.AffHistoryQuota = affHistoryQuota
		return nil
	})
	if errors.Is(err, ErrAffiliateManualCreditReverseStateConflict) {
		var stored AffiliateManualCredit
		if readErr := DB.Where("id = ? AND user_id = ?", creditId, userId).First(&stored).Error; readErr != nil {
			if errors.Is(readErr, gorm.ErrRecordNotFound) {
				return nil, errors.New("返佣补记流水不存在")
			}
			return nil, readErr
		}
		if stored.Status != AffiliateManualCreditStatusReversed {
			return nil, ErrAffiliateManualCreditReverseStateConflict
		}
		affQuota, affHistoryQuota, readErr := affiliateManualCreditBalancesWithDB(DB, userId)
		if readErr != nil {
			return nil, readErr
		}
		return &AffiliateManualCreditResult{
			Credit:          &stored,
			AffQuota:        affQuota,
			AffHistoryQuota: affHistoryQuota,
			Replayed:        true,
		}, nil
	}
	if err != nil {
		return nil, err
	}

	RecordActivityRewardNotice(userId, "人工补记邀请返佣已撤销", fmt.Sprintf(
		"人工补记邀请返佣已撤销 %s（流水 #%d）",
		logger.LogQuota(int(result.Credit.Amount)),
		result.Credit.Id,
	))
	common.SysLog(fmt.Sprintf(
		"admin manual affiliate credit reversed: admin_id=%d user_id=%d amount=%d reason=%q ledger_id=%d",
		adminId,
		userId,
		result.Credit.Amount,
		reason,
		result.Credit.Id,
	))
	return result, nil
}
