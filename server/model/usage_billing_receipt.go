package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrUsageBillingReceiptConflict = errors.New("usage billing receipt fingerprint conflict")

// UsageBillingReceipt is the provider-neutral, durable claim that one
// authoritative upstream usage report may affect customer billing at most
// once. Providers that replay a terminal response must reuse the same receipt.
type UsageBillingReceipt struct {
	Id                int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	Provider          string `json:"provider" gorm:"type:varchar(32);not null;uniqueIndex:ux_usage_receipt_provider_id,priority:1"`
	ReceiptId         string `json:"receipt_id" gorm:"type:varchar(96);not null;uniqueIndex:ux_usage_receipt_provider_id,priority:2"`
	Fingerprint       string `json:"fingerprint" gorm:"type:varchar(64);not null"`
	RequestId         string `json:"request_id" gorm:"type:varchar(64);not null;default:'';index"`
	FundingRequestId  string `json:"funding_request_id" gorm:"type:varchar(64);not null;default:''"`
	WalletMarket      string `json:"wallet_market" gorm:"type:varchar(16);not null;default:''"`
	FundingTokenQuota int64  `json:"funding_token_quota" gorm:"type:bigint;not null;default:0"`
	FundingKind       string `json:"funding_kind" gorm:"type:varchar(16);not null;default:''"`
	UserId            int    `json:"user_id" gorm:"not null;index"`
	TokenId           int    `json:"token_id" gorm:"not null;default:0"`
	ChannelId         int    `json:"channel_id" gorm:"not null;default:0"`
	ModelName         string `json:"model_name" gorm:"type:varchar(191);not null;default:''"`
	Quota             int64  `json:"quota" gorm:"type:bigint;not null;default:0"`
	State             string `json:"state" gorm:"type:varchar(16);not null;default:'final';index"`
	CreatedAt         int64  `json:"created_at" gorm:"type:bigint;autoCreateTime;index"`
	UpdatedAt         int64  `json:"updated_at" gorm:"type:bigint;autoUpdateTime"`
}

func (UsageBillingReceipt) TableName() string {
	return "usage_billing_receipts"
}

type UsageBillingReceiptClaim struct {
	Applied              bool
	Created              bool
	Delta                int64
	FloorApplied         bool
	Receipt              UsageBillingReceipt
	Refund               UsageReceiptRefund
	OriginalWallet       int64
	OriginalSubscription int64
}

const (
	UsageBillingReceiptStateProvisional = "provisional"
	UsageBillingReceiptStateFinal       = "final"
)

// UsageReceiptBillingKey is the durable consume-log identity for one
// provider receipt. Keep this the only formula; settlement and sweeps
// must address the same row.
func UsageReceiptBillingKey(provider, receiptId string) string {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "upstream"
	}
	sum := sha256.Sum256([]byte(provider + "\x00" + strings.TrimSpace(receiptId)))
	return "usage-receipt:" + hex.EncodeToString(sum[:])
}

const defaultStaleCursorTurnReceiptLimit = 100

// ListStaleProvisionalCursorTurnReceipts returns Agent v1 turn receipts that
// never reached a terminal usage report.
func ListStaleProvisionalCursorTurnReceipts(olderThanUnix int64, limit int) ([]UsageBillingReceipt, error) {
	if limit <= 0 {
		limit = defaultStaleCursorTurnReceiptLimit
	}
	var rows []UsageBillingReceipt
	err := DB.Where("provider = ? AND state = ? AND updated_at > 0 AND updated_at <= ?", UsageReceiptProviderCursorTurn, UsageBillingReceiptStateProvisional, olderThanUnix).
		Order("updated_at ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// FinalizeStaleProvisionalCursorTurnReceipts closes abandoned tool turns at
// their already-charged provisional amount. It does not invent usage.
func FinalizeStaleProvisionalCursorTurnReceipts(olderThanUnix int64, limit int) (int, error) {
	rows, err := ListStaleProvisionalCursorTurnReceipts(olderThanUnix, limit)
	if err != nil {
		return 0, err
	}
	closed := 0
	for _, row := range rows {
		ok, finalizeErr := FinalizeUsageBillingReceiptAtFloor(row.Provider, row.ReceiptId)
		if finalizeErr != nil {
			return closed, finalizeErr
		}
		if !ok {
			continue
		}
		_ = MarkUsageReceiptConsumeLogTurnAbandoned(UsageReceiptBillingKey(row.Provider, row.ReceiptId))
		closed++
	}
	return closed, nil
}

func FinalizeUsageBillingReceiptAtFloor(provider, receiptId string) (bool, error) {
	provider = strings.TrimSpace(provider)
	receiptId = strings.TrimSpace(receiptId)
	if provider == "" || receiptId == "" {
		return false, errors.New("usage billing receipt identity is incomplete")
	}
	result := DB.Model(&UsageBillingReceipt{}).
		Where("provider = ? AND receipt_id = ? AND state = ?", provider, receiptId, UsageBillingReceiptStateProvisional).
		Update("state", UsageBillingReceiptStateFinal)
	return result.RowsAffected == 1, result.Error
}

// ClaimUsageBillingReceipt durably elects the first HTTP request that presents
// one provider receipt. A byte-identical retry is a no-op; a different billing
// fingerprint under the same receipt is a hard conflict.
func ClaimUsageBillingReceipt(receipt UsageBillingReceipt) (*UsageBillingReceiptClaim, error) {
	receipt.State = UsageBillingReceiptStateFinal
	return AdvanceUsageBillingReceipt(receipt)
}

// AdvanceUsageBillingReceipt advances one logical upstream Run from a
// provisional estimate to its authoritative final usage. Delta is the quota
// attributable to the caller's HTTP request; replays return zero.
func AdvanceUsageBillingReceipt(receipt UsageBillingReceipt) (*UsageBillingReceiptClaim, error) {
	if receipt.Provider != UsageReceiptProviderCursorTurn {
		return advanceUsageBillingReceiptWithDB(DB, receipt)
	}
	return advanceCursorUsageBillingReceipt(receipt, false)
}

// AdvanceUsageBillingReceiptWithWalletFunding commits an unreserved wallet's
// provisional charge together with its receipt. A failed debit cannot leave
// a receipt that a later finalization could refund as if it had been paid.
func AdvanceUsageBillingReceiptWithWalletFunding(receipt UsageBillingReceipt) (*UsageBillingReceiptClaim, error) {
	if receipt.Provider != UsageReceiptProviderCursorTurn || receipt.State != UsageBillingReceiptStateProvisional || receipt.FundingKind != "wallet" {
		return nil, errors.New("atomic receipt funding requires a provisional cursor wallet charge")
	}
	return advanceCursorUsageBillingReceipt(receipt, true)
}

func advanceCursorUsageBillingReceipt(receipt UsageBillingReceipt, fundWallet bool) (*UsageBillingReceiptClaim, error) {
	var claim *UsageBillingReceiptClaim
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		claim, err = advanceUsageBillingReceiptWithDB(tx, receipt)
		if err != nil || !fundWallet || claim == nil || !claim.Created {
			return err
		}
		if err := DecreaseUserQuotaForMarketWithDB(tx, receipt.UserId, receipt.WalletMarket, int(receipt.Quota)); err != nil {
			return err
		}
		if receipt.FundingTokenQuota > 0 {
			result := tx.Model(&Token{}).Where("id = ? AND user_id = ?", receipt.TokenId, receipt.UserId).Updates(map[string]any{
				"remain_quota": gorm.Expr("remain_quota - ?", receipt.FundingTokenQuota),
				"used_quota":   gorm.Expr("used_quota + ?", receipt.FundingTokenQuota), "accessed_time": common.GetTimestamp(),
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if claim != nil && fundWallet && claim.Created {
		_ = InvalidateUserCache(receipt.UserId)
		var token Token
		if common.RedisEnabled && receipt.FundingTokenQuota > 0 && DB.Select(quotedTokenKeyColumn()).Where("id = ?", receipt.TokenId).First(&token).Error == nil {
			invalidateTokenCacheAfterCommit(token.Key)
		}
	}
	if claim != nil && claim.Refund.Amount > 0 {
		_ = InvalidateUserCache(receipt.UserId)
		if claim.Refund.Wallet > 0 {
			ResetWalletQuotaAlertIfRecovered(receipt.UserId, receipt.WalletMarket)
		}
		if claim.Refund.Subscription > 0 {
			ResetUserSubscriptionQuotaAlertsIfRecovered(receipt.UserId)
		}
		var token Token
		if common.RedisEnabled && claim.Refund.Token > 0 && DB.Select(quotedTokenKeyColumn()).Where("id = ?", receipt.TokenId).First(&token).Error == nil {
			invalidateTokenCacheAfterCommit(token.Key)
		}
	}
	return claim, err
}

func advanceUsageBillingReceiptWithDB(db *gorm.DB, receipt UsageBillingReceipt) (*UsageBillingReceiptClaim, error) {
	receipt.Provider = strings.TrimSpace(receipt.Provider)
	receipt.ReceiptId = strings.TrimSpace(receipt.ReceiptId)
	receipt.Fingerprint = strings.TrimSpace(receipt.Fingerprint)
	receipt.RequestId = strings.TrimSpace(receipt.RequestId)
	receipt.ModelName = strings.TrimSpace(receipt.ModelName)
	receipt.State = strings.TrimSpace(receipt.State)
	if receipt.State == "" {
		receipt.State = UsageBillingReceiptStateFinal
	}
	if receipt.Provider == "" || receipt.ReceiptId == "" || receipt.Fingerprint == "" {
		return nil, errors.New("usage billing receipt provider, id, and fingerprint are required")
	}
	if len(receipt.Provider) > 32 || len(receipt.ReceiptId) > 96 || len(receipt.Fingerprint) > 64 || len(receipt.RequestId) > 64 {
		return nil, errors.New("usage billing receipt field exceeds storage limit")
	}
	if receipt.State != UsageBillingReceiptStateProvisional && receipt.State != UsageBillingReceiptStateFinal {
		return nil, errors.New("usage billing receipt state is invalid")
	}
	if receipt.Provider == UsageReceiptProviderCursorTurn {
		if receipt.WalletMarket != "" && receipt.WalletMarket != WalletMarketDomestic && receipt.WalletMarket != WalletMarketGlobal && receipt.WalletMarket != WalletMarketEnterprise {
			return nil, errors.New("invalid receipt wallet market")
		}
		switch receipt.FundingKind {
		case "wallet", "subscription", "composite", "pooled":
		default:
			return nil, errors.New("invalid receipt funding kind")
		}
		receipt.WalletMarket = normalizeWalletMarket(receipt.WalletMarket)
		if receipt.FundingRequestId == "" {
			receipt.FundingRequestId = receipt.RequestId
		}
		if receipt.Quota < 0 || receipt.FundingRequestId == "" {
			return nil, errors.New("cursor turn receipt has no funding identity")
		}
		if len(receipt.FundingRequestId) > 64 || receipt.FundingTokenQuota < 0 || (receipt.State == UsageBillingReceiptStateProvisional && receipt.FundingTokenQuota > receipt.Quota) {
			return nil, errors.New("invalid receipt funding reservation")
		}
	}

	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "provider"}, {Name: "receipt_id"}},
		DoNothing: true,
	}).Create(&receipt)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 1 {
		return &UsageBillingReceiptClaim{Applied: true, Created: true, Delta: receipt.Quota, Receipt: receipt}, nil
	}
	for attempt := 0; attempt < 4; attempt++ {
		var existing UsageBillingReceipt
		query := db
		if receipt.Provider == UsageReceiptProviderCursorTurn {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		queryErr := query.Where("provider = ? AND receipt_id = ?", receipt.Provider, receipt.ReceiptId).
			Limit(1).
			Find(&existing).Error
		if queryErr != nil || existing.Id == 0 {
			return nil, errors.New("usage billing receipt conflict was not readable")
		}
		if existing.State == "" {
			existing.State = UsageBillingReceiptStateFinal
		}
		if existing.UserId != receipt.UserId || existing.TokenId != receipt.TokenId || existing.ModelName != receipt.ModelName {
			return nil, fmt.Errorf("%w: provider=%s receipt=%s identity mismatch", ErrUsageBillingReceiptConflict, receipt.Provider, receipt.ReceiptId)
		}
		if receipt.Provider == UsageReceiptProviderCursorTurn && (existing.WalletMarket != receipt.WalletMarket || existing.ChannelId != receipt.ChannelId) {
			return nil, ErrUsageBillingReceiptConflict
		}
		if receipt.State == UsageBillingReceiptStateProvisional || existing.State == UsageBillingReceiptStateFinal {
			if existing.State == receipt.State && (receipt.State == UsageBillingReceiptStateProvisional || existing.Fingerprint == receipt.Fingerprint) {
				return &UsageBillingReceiptClaim{Applied: false, Receipt: existing}, nil
			}
			if receipt.State == UsageBillingReceiptStateProvisional && existing.State == UsageBillingReceiptStateFinal {
				return &UsageBillingReceiptClaim{Applied: false, Receipt: existing}, nil
			}
			return nil, fmt.Errorf("%w: provider=%s receipt=%s", ErrUsageBillingReceiptConflict, receipt.Provider, receipt.ReceiptId)
		}

		updates := map[string]interface{}{
			"fingerprint": receipt.Fingerprint,
			"request_id":  receipt.RequestId,
			"channel_id":  receipt.ChannelId,
			"quota":       receipt.Quota,
			"state":       UsageBillingReceiptStateFinal,
		}
		floorApplied := false
		if receipt.Quota < existing.Quota && receipt.Provider != UsageReceiptProviderCursorTurn {
			receipt.Quota = existing.Quota
			updates["quota"] = receipt.Quota
			floorApplied = true
		}
		updated := db.Model(&UsageBillingReceipt{}).
			Where("id = ? AND state = ? AND fingerprint = ?", existing.Id, UsageBillingReceiptStateProvisional, existing.Fingerprint).
			Updates(updates)
		if updated.Error != nil {
			return nil, updated.Error
		}
		if updated.RowsAffected == 1 {
			refund := UsageReceiptRefund{}
			originalWallet, originalSubscription := int64(0), int64(0)
			if receipt.Provider == UsageReceiptProviderCursorTurn {
				var err error
				originalWallet, originalSubscription, err = cursorTurnOriginalFundingWithDB(db, existing)
				if err != nil {
					return nil, err
				}
			}
			if receipt.Provider == UsageReceiptProviderCursorTurn && receipt.Quota < existing.Quota {
				var err error
				refund, err = refundCursorTurnProvisionalWithDB(db, existing, receipt.Quota)
				if err != nil {
					return nil, err
				}
			}
			receipt.Id = existing.Id
			receipt.CreatedAt = existing.CreatedAt
			receipt.FundingRequestId = existing.FundingRequestId
			receipt.FundingTokenQuota = existing.FundingTokenQuota
			receipt.FundingKind = existing.FundingKind
			return &UsageBillingReceiptClaim{Applied: true, Delta: receipt.Quota - existing.Quota, FloorApplied: floorApplied, Receipt: receipt, Refund: refund, OriginalWallet: originalWallet, OriginalSubscription: originalSubscription}, nil
		}
	}
	return nil, errors.New("usage billing receipt advance contention exceeded retry limit")
}
