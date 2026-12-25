package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BizCreditLotSourceTopUp       = "topup"
	BizCreditLotSourceBonus       = "bonus"
	BizCreditLotSourceMigration   = "migration"
	BizCreditLotSourceManual      = "manual"
	BizCreditLotSourceAdmin       = "admin"
	BizCreditLotSourceRefundGrace = "refund_grace"

	BizCreditLotStatusActive   = "active"
	BizCreditLotStatusDepleted = "depleted"
	BizCreditLotStatusExpired  = "expired"

	BizCreditEventGrant       = "grant"
	BizCreditEventConsume     = "consume"
	BizCreditEventRefund      = "refund"
	BizCreditEventExpire      = "expire"
	BizCreditEventTopUpRefund = "topup_refund"

	bizRefundGraceSeconds = int64(24 * 3600)
)

var (
	bizTopUpCompletedHookMu sync.RWMutex
	bizTopUpCompletedHook   func(topUp *TopUp, quotaAdded int64)
)

// RegisterBizTopUpCompletedHook wires the post-commit partner webhook delivery
// from service without creating a model -> service import cycle.
func RegisterBizTopUpCompletedHook(fn func(topUp *TopUp, quotaAdded int64)) {
	bizTopUpCompletedHookMu.Lock()
	bizTopUpCompletedHook = fn
	bizTopUpCompletedHookMu.Unlock()
}

// NotifyBizTopUpCompleted invokes the registered partner top-up webhook hook.
func NotifyBizTopUpCompleted(topUp *TopUp, quotaAdded int64) {
	if !common.IsBizEdition() || topUp == nil || topUp.WalletMarket() != WalletMarketEnterprise {
		return
	}
	bizTopUpCompletedHookMu.RLock()
	fn := bizTopUpCompletedHook
	bizTopUpCompletedHookMu.RUnlock()
	if fn != nil {
		fn(topUp, quotaAdded)
	}
}

// BizCreditLot tracks each grant batch and its expiration deadline in Enterprise
// Biz Edition so credits expire cleanly at next-month-end (Asia/Shanghai).
type BizCreditLot struct {
	Id             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	UserID         int    `json:"user_id" gorm:"not null;index:idx_biz_lot_user_expiry,priority:1"`
	PartnerCode    string `json:"partner_code" gorm:"type:varchar(64);default:'';index"`
	SourceType     string `json:"source_type" gorm:"type:varchar(32);not null;uniqueIndex:idx_biz_lot_source_unique,priority:1"`
	SourceRef      string `json:"source_ref" gorm:"type:varchar(128);not null;uniqueIndex:idx_biz_lot_source_unique,priority:2"`
	TotalQuota     int64  `json:"total_quota" gorm:"not null;default:0"`
	RemainingQuota int64  `json:"remaining_quota" gorm:"not null;default:0"`
	ExpiredQuota   int64  `json:"expired_quota" gorm:"not null;default:0"`
	ExpiresAt      int64  `json:"expires_at" gorm:"not null;index:idx_biz_lot_user_expiry,priority:2;index:idx_biz_lot_status_expiry,priority:2"`
	Status         string `json:"status" gorm:"type:varchar(16);not null;default:'active';index:idx_biz_lot_status_expiry,priority:1"`
	CreatedAt      int64  `json:"created_at" gorm:"not null"`
	UpdatedAt      int64  `json:"updated_at" gorm:"not null"`
}

// BizCreditLotEvent is the append-only audit trail for credit lot mutations.
type BizCreditLotEvent struct {
	Id          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	LotID       int64  `json:"lot_id" gorm:"not null;index"`
	UserID      int    `json:"user_id" gorm:"not null;index"`
	PartnerCode string `json:"partner_code" gorm:"type:varchar(64);default:'';index"`
	EventType   string `json:"event_type" gorm:"type:varchar(24);not null;index"`
	QuotaDelta  int64  `json:"quota_delta" gorm:"not null"`
	RefID       string `json:"ref_id" gorm:"type:varchar(128);default:''"`
	CreatedAt   int64  `json:"created_at" gorm:"not null;index"`
}

type BizCreditSummary struct {
	ActiveQuota         int64 `json:"active_quota"`
	CreditsBalance      int64 `json:"credits_balance"`
	NextExpiringQuota   int64 `json:"next_expiring_quota"`
	NextExpiringCredits int64 `json:"next_expiring_credits"`
	NextExpiringAt      int64 `json:"next_expiring_at"`
	ExpiringSoon        bool  `json:"expiring_soon"`
}

func boundedSourceRef(prefix, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return prefix + ":" + common.GetUUID()
	}
	if len(trimmed) <= 120 {
		return trimmed
	}
	sum := sha256.Sum256([]byte(trimmed))
	return prefix + ":" + hex.EncodeToString(sum[:16])
}

func lookupUserPartnerCodeWithDB(tx *gorm.DB, userID int) string {
	if tx == nil || userID <= 0 || !tx.Migrator().HasTable(&BizPartnerIdentity{}) {
		return ""
	}
	var identity BizPartnerIdentity
	if err := tx.Select("partner_code").Where("user_id = ?", userID).Order("id ASC").First(&identity).Error; err != nil {
		return ""
	}
	return strings.TrimSpace(identity.PartnerCode)
}

// GrantBizCreditLotWithDB creates an expiring credit lot atomically (idempotent
// via unique index on (source_type, source_ref)) without modifying user_wallets.quota.
func GrantBizCreditLotWithDB(tx *gorm.DB, userID int, partnerCode, sourceType, sourceRef string, quota int64, now time.Time) (*BizCreditLot, bool, error) {
	if tx == nil {
		return nil, false, errors.New("database transaction is nil")
	}
	if userID <= 0 || quota <= 0 {
		return nil, false, nil
	}
	sourceType = strings.TrimSpace(sourceType)
	if sourceType == "" {
		sourceType = BizCreditLotSourceManual
	}
	sourceRef = boundedSourceRef(sourceType, sourceRef)
	partnerCode = strings.TrimSpace(partnerCode)
	if partnerCode == "" {
		partnerCode = lookupUserPartnerCodeWithDB(tx, userID)
	}
	nowUnix := now.Unix()
	expiresAt := common.NextMonthEndShanghai(now)
	if sourceType == BizCreditLotSourceRefundGrace {
		expiresAt = nowUnix + bizRefundGraceSeconds
	}
	lot := BizCreditLot{
		UserID:         userID,
		PartnerCode:    partnerCode,
		SourceType:     sourceType,
		SourceRef:      sourceRef,
		TotalQuota:     quota,
		RemainingQuota: quota,
		ExpiredQuota:   0,
		ExpiresAt:      expiresAt,
		Status:         BizCreditLotStatusActive,
		CreatedAt:      nowUnix,
		UpdatedAt:      nowUnix,
	}
	res := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "source_type"}, {Name: "source_ref"}},
		DoNothing: true,
	}).Create(&lot)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 {
		var existing BizCreditLot
		if err := tx.Where("source_type = ? AND source_ref = ?", sourceType, sourceRef).First(&existing).Error; err != nil {
			return nil, false, err
		}
		return &existing, false, nil
	}
	eventType := BizCreditEventGrant
	if sourceType == BizCreditLotSourceRefundGrace {
		eventType = BizCreditEventRefund
	}
	event := BizCreditLotEvent{
		LotID:       lot.Id,
		UserID:      userID,
		PartnerCode: partnerCode,
		EventType:   eventType,
		QuotaDelta:  quota,
		RefID:       sourceRef,
		CreatedAt:   nowUnix,
	}
	if err := tx.Create(&event).Error; err != nil {
		return nil, false, err
	}
	return &lot, true, nil
}

// IncreaseUserQuotaWithBizLotTx atomically grants a Biz credit lot first and
// only increments user_wallets.quota if the lot was newly created (idempotent).
// If the wallet had prior settle-time overrun debt (quota < 0), that debt is
// paid off from the new lot immediately so SUM(remaining_quota) == max(0, quota).
func IncreaseUserQuotaWithBizLotTx(tx *gorm.DB, userID int, market string, quota int, partnerCode, sourceType, sourceRef string) error {
	if tx == nil {
		return errors.New("database transaction is nil")
	}
	if userID <= 0 || quota <= 0 {
		return nil
	}
	market = normalizeWalletMarket(market)
	if market == WalletMarketDomestic {
		return tx.Model(&User{}).Where("id = ?", userID).Update("quota", gorm.Expr("quota + ?", quota)).Error
	}
	if err := ensureUserWalletWithDB(tx, userID, market); err != nil {
		return err
	}
	if market != WalletMarketEnterprise || !common.IsBizCreditsEnabled() {
		return tx.Model(&UserWallet{}).
			Where("user_id = ? AND market = ?", userID, market).
			Update("quota", gorm.Expr("quota + ?", quota)).Error
	}
	// Lock UserWallet row FIRST (same lock order as consume/refund/expire -> zero AB-BA deadlock).
	var wallet UserWallet
	if err := forUpdateTx(tx).Where("user_id = ? AND market = ?", userID, market).First(&wallet).Error; err != nil {
		return err
	}
	now := time.Now()
	lot, created, err := GrantBizCreditLotWithDB(tx, userID, partnerCode, sourceType, sourceRef, int64(quota), now)
	if err != nil {
		return err
	}
	if !created {
		return nil
	}
	// Pay off any pre-existing negative overrun debt out of the newly granted lot.
	if wallet.Quota < 0 && lot != nil {
		debt := int64(-wallet.Quota)
		if debt > lot.RemainingQuota {
			debt = lot.RemainingQuota
		}
		if debt > 0 {
			nextRem := lot.RemainingQuota - debt
			nextStatus := BizCreditLotStatusActive
			if nextRem == 0 {
				nextStatus = BizCreditLotStatusDepleted
			}
			nowUnix := now.Unix()
			if err := tx.Model(&BizCreditLot{}).Where("id = ?", lot.Id).Updates(map[string]any{
				"remaining_quota": nextRem,
				"status":          nextStatus,
				"updated_at":      nowUnix,
			}).Error; err != nil {
				return err
			}
			if err := tx.Create(&BizCreditLotEvent{
				LotID:       lot.Id,
				UserID:      userID,
				PartnerCode: lot.PartnerCode,
				EventType:   BizCreditEventConsume,
				QuotaDelta:  -debt,
				RefID:       "overrun_payoff:" + lot.SourceRef,
				CreatedAt:   nowUnix,
			}).Error; err != nil {
				return err
			}
		}
	}
	return tx.Model(&UserWallet{}).
		Where("user_id = ? AND market = ?", userID, market).
		Update("quota", gorm.Expr("quota + ?", quota)).Error
}

// ExpireDueBizCreditLotsForUserWithDB locks UserWallet FIRST, then expires every
// active lot for userID whose expires_at <= now, subtracting the expired quota
// from UserWallet (clamped at 0). Safe under concurrency (FOR UPDATE + CAS RowsAffected).
func ExpireDueBizCreditLotsForUserWithDB(tx *gorm.DB, userID int, now time.Time) (int64, error) {
	if tx == nil || userID <= 0 || !common.IsBizCreditsEnabled() {
		return 0, nil
	}
	if !tx.Migrator().HasTable(&BizCreditLot{}) {
		return 0, nil
	}
	nowUnix := now.Unix()

	// Quick lock-free check if this user even has due lots before locking wallet.
	var dueCount int64
	if err := tx.Model(&BizCreditLot{}).
		Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at <= ?", userID, BizCreditLotStatusActive, nowUnix).
		Count(&dueCount).Error; err != nil {
		return 0, err
	}
	if dueCount == 0 {
		return 0, nil
	}

	// Lock UserWallet row FIRST (canonical lock order: user_wallets -> biz_credit_lots).
	var wallet UserWallet
	walletErr := forUpdateTx(tx).Where("user_id = ? AND market = ?", userID, WalletMarketEnterprise).First(&wallet).Error
	if walletErr != nil && !errors.Is(walletErr, gorm.ErrRecordNotFound) {
		return 0, walletErr
	}

	var dueLots []BizCreditLot
	if err := forUpdateTx(tx).
		Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at <= ?", userID, BizCreditLotStatusActive, nowUnix).
		Order("expires_at ASC, id ASC").
		Find(&dueLots).Error; err != nil {
		return 0, err
	}
	if len(dueLots) == 0 {
		return 0, nil
	}

	var totalExpired int64
	for _, lot := range dueLots {
		exp := lot.RemainingQuota
		if exp <= 0 {
			continue
		}
		res := tx.Model(&BizCreditLot{}).
			Where("id = ? AND status = ? AND remaining_quota = ?", lot.Id, BizCreditLotStatusActive, exp).
			Updates(map[string]any{
				"remaining_quota": 0,
				"expired_quota":   gorm.Expr("expired_quota + ?", exp),
				"status":          BizCreditLotStatusExpired,
				"updated_at":      nowUnix,
			})
		if res.Error != nil {
			return 0, res.Error
		}
		if res.RowsAffected != 1 {
			continue
		}
		event := BizCreditLotEvent{
			LotID:       lot.Id,
			UserID:      userID,
			PartnerCode: lot.PartnerCode,
			EventType:   BizCreditEventExpire,
			QuotaDelta:  -exp,
			RefID:       fmt.Sprintf("expire:%d", lot.Id),
			CreatedAt:   nowUnix,
		}
		if err := tx.Create(&event).Error; err != nil {
			return 0, err
		}
		totalExpired += exp
	}

	if totalExpired > 0 && walletErr == nil && wallet.Quota > 0 {
		deduct := totalExpired
		if int64(wallet.Quota) < deduct {
			deduct = int64(wallet.Quota)
		}
		if deduct > 0 {
			if err := tx.Model(&UserWallet{}).
				Where("user_id = ? AND market = ?", userID, WalletMarketEnterprise).
				Update("quota", gorm.Expr("quota - ?", deduct)).Error; err != nil {
				return 0, err
			}
		}
	}
	return totalExpired, nil
}

// ExpireDueBizCreditLotsForUser runs ExpireDueBizCreditLotsForUserWithDB in its own transaction.
func ExpireDueBizCreditLotsForUser(userID int, now time.Time) (int64, error) {
	if DB == nil || userID <= 0 || !common.IsBizCreditsEnabled() {
		return 0, nil
	}
	var expired int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var innerErr error
		expired, innerErr = ExpireDueBizCreditLotsForUserWithDB(tx, userID, now)
		return innerErr
	})
	return expired, err
}

// ExpireAllDueBizCreditLots sweeps every user with overdue active credit lots.
func ExpireAllDueBizCreditLots(now time.Time) (usersExpired int, totalQuotaExpired int64, err error) {
	if DB == nil || !common.IsBizCreditsEnabled() {
		return 0, 0, nil
	}
	if !DB.Migrator().HasTable(&BizCreditLot{}) {
		return 0, 0, nil
	}
	var userIDs []int
	if err := DB.Model(&BizCreditLot{}).
		Distinct("user_id").
		Where("status = ? AND remaining_quota > 0 AND expires_at <= ?", BizCreditLotStatusActive, now.Unix()).
		Pluck("user_id", &userIDs).Error; err != nil {
		return 0, 0, err
	}
	for _, uid := range userIDs {
		exp, expErr := ExpireDueBizCreditLotsForUser(uid, now)
		if expErr != nil {
			return usersExpired, totalQuotaExpired, expErr
		}
		if exp > 0 {
			usersExpired++
			totalQuotaExpired += exp
		}
	}
	return usersExpired, totalQuotaExpired, nil
}

// ConsumeBizCreditLotsWithDB deducts quota FIFO from active unexpired lots
// (earliest expires_at first). Caller should hold the UserWallet row lock first.
func ConsumeBizCreditLotsWithDB(tx *gorm.DB, userID int, quota int64, refID string, now time.Time) error {
	if tx == nil || userID <= 0 || quota <= 0 || !common.IsBizCreditsEnabled() {
		return nil
	}
	if !tx.Migrator().HasTable(&BizCreditLot{}) {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	var lots []BizCreditLot
	if err := forUpdateTx(tx).
		Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at > ?", userID, BizCreditLotStatusActive, nowUnix).
		Order("expires_at ASC, id ASC").
		Find(&lots).Error; err != nil {
		return err
	}
	left := quota
	for _, lot := range lots {
		if left <= 0 {
			break
		}
		take := lot.RemainingQuota
		if take > left {
			take = left
		}
		nextRem := lot.RemainingQuota - take
		nextStatus := BizCreditLotStatusActive
		if nextRem == 0 {
			nextStatus = BizCreditLotStatusDepleted
		}
		if err := tx.Model(&BizCreditLot{}).
			Where("id = ?", lot.Id).
			Updates(map[string]any{
				"remaining_quota": nextRem,
				"status":          nextStatus,
				"updated_at":      nowUnix,
			}).Error; err != nil {
			return err
		}
		if err := tx.Create(&BizCreditLotEvent{
			LotID:       lot.Id,
			UserID:      userID,
			PartnerCode: lot.PartnerCode,
			EventType:   BizCreditEventConsume,
			QuotaDelta:  -take,
			RefID:       boundedSourceRef("consume", refID),
			CreatedAt:   nowUnix,
		}).Error; err != nil {
			return err
		}
		left -= take
	}
	return nil
}

// RefundBizCreditLotsWithDB returns failed-task quota to earliest-expiring active
// lots with headroom first (expires_at ASC -> never extends expiry into newer lots).
// If all consumed lots already expired mid-task, grants a 24h refund_grace lot
// recorded with a refund audit event so reconciliation stays balanced.
func RefundBizCreditLotsWithDB(tx *gorm.DB, userID int, quota int64, refID string, now time.Time) error {
	if tx == nil || userID <= 0 || quota <= 0 || !common.IsBizCreditsEnabled() {
		return nil
	}
	if !tx.Migrator().HasTable(&BizCreditLot{}) {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowUnix := now.Unix()
	var lots []BizCreditLot
	if err := forUpdateTx(tx).
		Where("user_id = ? AND expires_at > ? AND status IN ? AND remaining_quota < total_quota", userID, nowUnix, []string{BizCreditLotStatusActive, BizCreditLotStatusDepleted}).
		Order("expires_at ASC, id ASC").
		Find(&lots).Error; err != nil {
		return err
	}
	left := quota
	for _, lot := range lots {
		if left <= 0 {
			break
		}
		headroom := lot.TotalQuota - lot.RemainingQuota
		if headroom <= 0 {
			continue
		}
		put := headroom
		if put > left {
			put = left
		}
		nextRem := lot.RemainingQuota + put
		if err := tx.Model(&BizCreditLot{}).
			Where("id = ?", lot.Id).
			Updates(map[string]any{
				"remaining_quota": nextRem,
				"status":          BizCreditLotStatusActive,
				"updated_at":      nowUnix,
			}).Error; err != nil {
			return err
		}
		if err := tx.Create(&BizCreditLotEvent{
			LotID:       lot.Id,
			UserID:      userID,
			PartnerCode: lot.PartnerCode,
			EventType:   BizCreditEventRefund,
			QuotaDelta:  put,
			RefID:       boundedSourceRef("refund", refID),
			CreatedAt:   nowUnix,
		}).Error; err != nil {
			return err
		}
		left -= put
	}
	if left > 0 {
		if _, _, err := GrantBizCreditLotWithDB(tx, userID, "", BizCreditLotSourceRefundGrace, "", left, now); err != nil {
			return err
		}
	}
	return nil
}

// GetBizCreditSummaryForUser lazily expires due lots for userID and returns the
// unexpired credit total plus earliest expiring batch and 3-day warning flag.
func GetBizCreditSummaryForUser(userID int, now time.Time) (*BizCreditSummary, error) {
	out := &BizCreditSummary{}
	if DB == nil || userID <= 0 || !common.IsBizCreditsEnabled() {
		return out, nil
	}
	if _, err := ExpireDueBizCreditLotsForUser(userID, now); err != nil {
		return nil, err
	}
	nowUnix := now.Unix()
	var lots []BizCreditLot
	if err := DB.Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at > ?", userID, BizCreditLotStatusActive, nowUnix).
		Order("expires_at ASC, id ASC").
		Find(&lots).Error; err != nil {
		return nil, err
	}
	for _, lot := range lots {
		out.ActiveQuota += lot.RemainingQuota
		if out.NextExpiringAt == 0 {
			out.NextExpiringAt = lot.ExpiresAt
		}
		if lot.ExpiresAt == out.NextExpiringAt {
			out.NextExpiringQuota += lot.RemainingQuota
		}
	}
	out.CreditsBalance = common.QuotaToBizCredits(out.ActiveQuota)
	out.NextExpiringCredits = common.QuotaToBizCredits(out.NextExpiringQuota)
	if out.NextExpiringAt > 0 && out.NextExpiringQuota > 0 {
		out.ExpiringSoon = (out.NextExpiringAt - nowUnix) <= common.BizExpiringSoonWindowSec
	}
	return out, nil
}
