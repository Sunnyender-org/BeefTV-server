package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// KeyBalanceWallet reports the authenticated account wallet balance for the
// request's market (enterprise = CNY, global = USD).
type KeyBalanceWallet struct {
	AvailableAmount string `json:"available_amount"`
	UsedAmount      string `json:"used_amount"`
	AvailableQuota  int64  `json:"available_quota"`
	UsedQuota       int64  `json:"used_quota"`
	RequestCount    int    `json:"request_count"`
}

// KeyBalanceToken reports the authenticated API key's quota state without ever
// exposing its secret value.
type KeyBalanceToken struct {
	ID              int     `json:"id"`
	Name            string  `json:"name"`
	Status          string  `json:"status"`
	UnlimitedQuota  bool    `json:"unlimited_quota"`
	RemainingAmount *string `json:"remaining_amount"`
	UsedAmount      string  `json:"used_amount"`
	RemainingQuota  *int64  `json:"remaining_quota"`
	UsedQuota       int64   `json:"used_quota"`
	ExpiresAt       *int64  `json:"expires_at"`
}

// KeyBalanceSummary is the read-only payload returned by GET /v1/balance.
type KeyBalanceSummary struct {
	Currency string           `json:"currency"`
	Market   string           `json:"market"`
	Wallet   KeyBalanceWallet `json:"wallet"`
	Key      KeyBalanceToken  `json:"key"`
}

func tokenBalanceStatusLabel(status int) string {
	switch status {
	case common.TokenStatusEnabled:
		return "enabled"
	case common.TokenStatusExpired:
		return "expired"
	case common.TokenStatusExhausted:
		return "exhausted"
	default:
		return "disabled"
	}
}

// GetKeyBalance loads the authoritative wallet snapshot for (userID, market)
// and the owned API key's non-secret quota metadata.
func GetKeyBalance(ctx context.Context, userID, tokenID int, market string) (KeyBalanceSummary, error) {
	if DB == nil {
		return KeyBalanceSummary{}, errors.New("database is not initialized")
	}
	if market != WalletMarketGlobal && market != WalletMarketEnterprise {
		return KeyBalanceSummary{}, errors.New("unsupported balance market")
	}
	db := DB.WithContext(ctx)
	wallet, err := GetUserWalletForMarketWithDB(db, userID, market)
	if err != nil {
		return KeyBalanceSummary{}, err
	}

	flushEpochBefore := batchTokenFlushEpoch.Load()
	var token Token
	err = db.Select("id", "user_id", "name", "status", "remain_quota", "used_quota", "unlimited_quota", "expired_time", "site_scope").
		Where("id = ? AND user_id = ? AND site_scope = ?", tokenID, userID, market).
		First(&token).Error
	if err != nil {
		return KeyBalanceSummary{}, err
	}
	if common.BatchUpdateEnabled {
		pendingDelta, flushEpochNow, _ := pendingTokenQuotaSnapshot(token.Id)
		if flushEpochBefore%2 == 0 && flushEpochNow == flushEpochBefore && pendingDelta != 0 {
			adjustedRemain := token.RemainQuota + pendingDelta
			if adjustedRemain < 0 {
				adjustedRemain = 0
			}
			token.RemainQuota = adjustedRemain
			adjustedUsed := token.UsedQuota - pendingDelta
			if adjustedUsed < 0 {
				adjustedUsed = 0
			}
			token.UsedQuota = adjustedUsed
		}
	}

	currency := "USD"
	if market == WalletMarketEnterprise {
		currency = "CNY"
	}

	now := time.Now().Unix()
	key := KeyBalanceToken{
		ID:             token.Id,
		Name:           token.Name,
		Status:         tokenBalanceStatusLabel(token.EffectiveStatus(now)),
		UnlimitedQuota: token.UnlimitedQuota,
		UsedAmount:     usageAmount(int64(token.UsedQuota)),
		UsedQuota:      int64(token.UsedQuota),
	}
	if !token.UnlimitedQuota {
		remainQuota := int64(token.RemainQuota)
		remainAmount := usageAmount(remainQuota)
		key.RemainingQuota = &remainQuota
		key.RemainingAmount = &remainAmount
	}
	if token.ExpiredTime != -1 {
		expiresAt := token.ExpiredTime
		key.ExpiresAt = &expiresAt
	}

	return KeyBalanceSummary{
		Currency: currency,
		Market:   market,
		Wallet: KeyBalanceWallet{
			AvailableAmount: usageAmount(int64(wallet.Quota)),
			UsedAmount:      usageAmount(int64(wallet.UsedQuota)),
			AvailableQuota:  int64(wallet.Quota),
			UsedQuota:       int64(wallet.UsedQuota),
			RequestCount:    wallet.RequestCount,
		},
		Key: key,
	}, nil
}

// ErrKeyBalanceTokenNotFound reports a missing or cross-scope API key row.
func IsKeyBalanceNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}
