package model

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTrustedProvisionalReceiptFundingRollsBackOnDebitFailure(t *testing.T) {
	for _, failure := range []string{"user_wallets", "tokens"} {
		t.Run(failure, func(t *testing.T) {
			db := setupOnlineExperienceModelTestDB(t, &User{}, &UserWallet{}, &Token{}, &UsageBillingReceipt{})
			user := User{Username: "atomic-provisional", AffCode: "atomic", Quota: 5000}
			require.NoError(t, db.Create(&user).Error)
			wallet := UserWallet{UserID: user.Id, Market: WalletMarketGlobal, Quota: 5000}
			require.NoError(t, db.Create(&wallet).Error)
			token := Token{UserId: user.Id, Key: "atomic-test-token", RemainQuota: 5000}
			require.NoError(t, db.Create(&token).Error)
			receipt := UsageBillingReceipt{Provider: UsageReceiptProviderCursorTurn, ReceiptId: "atomic-test", Fingerprint: "owner", RequestId: "A", FundingRequestId: "A", WalletMarket: WalletMarketGlobal, FundingKind: "wallet", FundingTokenQuota: 800, UserId: user.Id, TokenId: token.Id, ModelName: "test", Quota: 800, State: UsageBillingReceiptStateProvisional}
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:funding_failure", func(tx *gorm.DB) {
				if tx.Statement.Table == failure {
					tx.AddError(errors.New("injected debit failure"))
				}
			}))
			claim, err := AdvanceUsageBillingReceiptWithWalletFunding(receipt)
			require.Error(t, err)
			require.Nil(t, claim)
			var count int64
			require.NoError(t, db.Model(&UsageBillingReceipt{}).Count(&count).Error)
			require.Zero(t, count)
			require.NoError(t, db.First(&wallet, wallet.Id).Error)
			require.Equal(t, 5000, wallet.Quota)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, 5000, token.RemainQuota)
			require.Zero(t, token.UsedQuota)
			require.NoError(t, db.Callback().Update().Remove("test:funding_failure"))
			claim, err = AdvanceUsageBillingReceiptWithWalletFunding(receipt)
			require.NoError(t, err)
			require.True(t, claim.Created)
			duplicate, err := AdvanceUsageBillingReceiptWithWalletFunding(receipt)
			require.NoError(t, err)
			require.False(t, duplicate.Applied)
			require.NoError(t, db.First(&wallet, wallet.Id).Error)
			require.Equal(t, 4200, wallet.Quota)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, 4200, token.RemainQuota)
			require.Equal(t, 800, token.UsedQuota)
		})
	}
}

func TestAdvanceUsageBillingReceiptInvalidatesTokenCacheOnFundingAndRefund(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{}, &UserWallet{}, &Token{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &BillingReservation{}, &BillingReservationAllocation{}, &UsageBillingReceipt{})
	setupDesktopAuthTokenCache(t)
	ctx := context.Background()

	user := User{Username: "receipt-cache-inv", AffCode: "rci1", Quota: 5000}
	require.NoError(t, db.Create(&user).Error)
	wallet := UserWallet{UserID: user.Id, Market: WalletMarketGlobal, Quota: 5000}
	require.NoError(t, db.Create(&wallet).Error)
	token := Token{
		UserId:      user.Id,
		Key:         "receipt-cache-inv-token",
		Status:      common.TokenStatusEnabled,
		ExpiredTime: -1,
		RemainQuota: 5000,
		SiteScope:   WalletMarketGlobal,
	}
	require.NoError(t, db.Create(&token).Error)

	// Warm Redis cache before provisional funding debit.
	warm, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 5000, warm.RemainQuota)
	redisKey := tokenCacheKey(token.Key)
	require.Equal(t, int64(1), common.RDB.Exists(ctx, redisKey).Val())

	// 1. Provisional wallet+token funding must invalidate the warm Redis hash post-commit.
	provisional := UsageBillingReceipt{
		Provider:          UsageReceiptProviderCursorTurn,
		ReceiptId:         "receipt-cache-inv-turn",
		Fingerprint:       "owner",
		RequestId:         "req-A",
		FundingRequestId:  "req-A",
		WalletMarket:      WalletMarketGlobal,
		FundingKind:       "wallet",
		FundingTokenQuota: 800,
		UserId:            user.Id,
		TokenId:           token.Id,
		ModelName:         "test",
		Quota:             800,
		State:             UsageBillingReceiptStateProvisional,
	}
	claim, err := AdvanceUsageBillingReceiptWithWalletFunding(provisional)
	require.NoError(t, err)
	require.True(t, claim.Created)
	require.Equal(t, int64(0), common.RDB.Exists(ctx, redisKey).Val(), "funding debit must invalidate cached token hash")

	afterDebit, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 4200, afterDebit.RemainQuota)
	require.Equal(t, int64(1), common.RDB.Exists(ctx, redisKey).Val())

	// 2. Finalization refunding token quota must invalidate the warm Redis hash post-commit.
	final := provisional
	final.RequestId = "req-B"
	final.Quota = 300
	final.State = UsageBillingReceiptStateFinal
	refundClaim, err := AdvanceUsageBillingReceipt(final)
	require.NoError(t, err)
	require.EqualValues(t, 500, refundClaim.Refund.Token)
	require.Equal(t, int64(0), common.RDB.Exists(ctx, redisKey).Val(), "token refund must invalidate cached token hash")

	afterRefund, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 4700, afterRefund.RemainQuota)
}
