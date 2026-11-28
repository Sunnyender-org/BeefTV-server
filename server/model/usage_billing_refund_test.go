package model

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCursorTurnRefundReturnsToOriginalFunding(t *testing.T) {
	for _, kind := range []string{"wallet", "global", "subscription", "composite", "reset-period"} {
		t.Run(kind, func(t *testing.T) {
			db := setupOnlineExperienceModelTestDB(t, &User{}, &UserWallet{}, &Token{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &BillingReservation{}, &BillingReservationAllocation{}, &UsageBillingReceipt{})
			user := User{Username: "turn-refund", AffCode: "tr1", Quota: 900}
			require.NoError(t, db.Create(&user).Error)
			token := Token{UserId: user.Id, Key: "turn-test-key", RemainQuota: 900, UsedQuota: 100}
			require.NoError(t, db.Create(&token).Error)
			market := WalletMarketDomestic
			subAmount := int64(0)
			if kind == "subscription" || kind == "reset-period" {
				subAmount = 100
			}
			if kind == "composite" {
				subAmount = 60
			}
			if kind == "global" {
				market = WalletMarketGlobal
				require.NoError(t, db.Create(&UserWallet{UserID: user.Id, Market: market, Quota: 900}).Error)
			}
			first := UserSubscription{UserId: user.Id, AmountTotal: 1000, AmountUsed: subAmount, ResetEpoch: 2}
			if subAmount > 0 {
				require.NoError(t, db.Create(&first).Error)
				require.NoError(t, db.Create(&SubscriptionPreConsumeRecord{RequestId: "request-A", UserId: user.Id, UserSubscriptionId: first.Id, PreConsumed: subAmount, Status: "consumed", PeriodEpoch: 2}).Error)
			}
			second := UserSubscription{UserId: user.Id, AmountTotal: 1000, AmountUsed: 17, ResetEpoch: 4}
			require.NoError(t, db.Create(&second).Error)
			if kind == "reset-period" {
				require.NoError(t, db.Model(&first).Updates(map[string]any{"reset_epoch": 3, "amount_used": 9}).Error)
			}
			prior := UsageBillingReceipt{Provider: UsageReceiptProviderCursorTurn, ReceiptId: "turn-one", Fingerprint: "same-owner", RequestId: "request-A", UserId: user.Id, TokenId: token.Id, ChannelId: 301, ModelName: "test", WalletMarket: market, Quota: 100, FundingTokenQuota: 100, State: UsageBillingReceiptStateProvisional}
			prior.FundingKind = kind
			if kind == "global" {
				prior.FundingKind = "wallet"
			}
			if kind == "reset-period" {
				prior.FundingKind = "subscription"
			}
			_, err := AdvanceUsageBillingReceipt(prior)
			require.NoError(t, err)
			final := prior
			final.RequestId = "request-B"
			final.Quota = 40
			final.State = UsageBillingReceiptStateFinal
			claim, err := AdvanceUsageBillingReceipt(final)
			require.NoError(t, err)
			require.EqualValues(t, -60, claim.Delta)
			require.EqualValues(t, 60, claim.Refund.Amount)
			require.False(t, claim.FloorApplied)
			replay, err := AdvanceUsageBillingReceipt(final)
			require.NoError(t, err)
			require.False(t, replay.Applied)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, 40, token.UsedQuota)
			require.Equal(t, 960, token.RemainQuota)
			require.NoError(t, db.First(&user, user.Id).Error)
			wantWallet := 900
			if kind == "wallet" {
				wantWallet = 960
			}
			if kind == "composite" {
				wantWallet = 940
			}
			require.Equal(t, wantWallet, user.Quota)
			if kind == "global" {
				var wallet UserWallet
				require.NoError(t, db.Where("user_id = ? AND market = ?", user.Id, market).First(&wallet).Error)
				require.Equal(t, 960, wallet.Quota)
			}
			if subAmount > 0 {
				require.NoError(t, db.First(&first, first.Id).Error)
				want := int64(40)
				if kind == "reset-period" {
					want = 9
					require.EqualValues(t, 60, claim.Refund.Absorbed)
				}
				require.Equal(t, want, first.AmountUsed)
			}
			require.NoError(t, db.First(&second, second.Id).Error)
			require.EqualValues(t, 17, second.AmountUsed)
		})
	}
}

func TestCursorTurnConcurrentRefundSingleWinner(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{}, &Token{}, &SubscriptionPreConsumeRecord{}, &BillingReservation{}, &UsageBillingReceipt{})
	checkCursorTurnConcurrentRefund(t, db, "sqlite")
}

func checkCursorTurnConcurrentRefund(t *testing.T, db *gorm.DB, suffix string) {
	t.Helper()
	u := User{Username: "turn-race-" + suffix, AffCode: "tr-" + suffix, Quota: 900}
	require.NoError(t, db.Create(&u).Error)
	token := Token{UserId: u.Id, Key: "turn-race-key-" + suffix, RemainQuota: 900, UsedQuota: 100}
	require.NoError(t, db.Create(&token).Error)
	p := UsageBillingReceipt{Provider: UsageReceiptProviderCursorTurn, ReceiptId: "race-" + suffix, Fingerprint: "owner", RequestId: "race-A-" + suffix, UserId: u.Id, TokenId: token.Id, FundingTokenQuota: 100, FundingKind: "wallet", WalletMarket: WalletMarketDomestic, Quota: 100, State: UsageBillingReceiptStateProvisional}
	_, err := AdvanceUsageBillingReceipt(p)
	require.NoError(t, err)
	p.State = UsageBillingReceiptStateFinal
	p.Quota = 40
	p.RequestId = "race-B-" + suffix
	type result struct {
		claim *UsageBillingReceiptClaim
		err   error
	}
	results := make(chan result, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c, e := AdvanceUsageBillingReceipt(p); results <- result{c, e} }()
	}
	wg.Wait()
	close(results)
	winners := 0
	for r := range results {
		require.NoError(t, r.err)
		if r.claim.Applied {
			winners++
		}
	}
	require.Equal(t, 1, winners)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 960, u.Quota)
	require.NoError(t, db.First(&token, token.Id).Error)
	require.Equal(t, 960, token.RemainQuota)
	require.Equal(t, 40, token.UsedQuota)
}

func TestCursorTurnReceiptMigrationPreservesLegacyRows(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	p := UsageBillingReceipt{Provider: "cursor-sdk", ReceiptId: "legacy-migration", Fingerprint: "legacy", Quota: 100, State: UsageBillingReceiptStateFinal}
	require.NoError(t, db.Create(&p).Error)
	for _, column := range []string{"funding_request_id", "funding_kind", "wallet_market", "funding_token_quota"} {
		require.NoError(t, db.Migrator().DropColumn(&UsageBillingReceipt{}, column))
	}
	require.NoError(t, db.AutoMigrate(&UsageBillingReceipt{}))
	var saved UsageBillingReceipt
	require.NoError(t, db.First(&saved, p.Id).Error)
	require.Equal(t, p.Provider, saved.Provider)
	require.EqualValues(t, 100, saved.Quota)
	require.Empty(t, saved.FundingKind)
}

func TestCursorTurnRefundRepricesExistingPooledReservation(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{}, &Token{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &BillingReservation{}, &BillingReservationAllocation{}, &UsageBillingReceipt{})
	u := User{Username: "turn-pool", AffCode: "tr2", Quota: 10, Status: 1}
	require.NoError(t, db.Create(&u).Error)
	plan := SubscriptionPlan{Title: "test", Enabled: true, TotalAmount: 100, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, QuotaResetPeriod: SubscriptionResetDaily}
	require.NoError(t, db.Create(&plan).Error)
	now := time.Now().Unix()
	for i, used := range []int64{97, 96} {
		s := UserSubscription{UserId: u.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: used, Status: "active", StartTime: now - 3600, EndTime: now + int64(i+1)*86400, LastResetTime: now - 3600, NextResetTime: now + 3600}
		require.NoError(t, db.Create(&s).Error)
	}
	_, err := ReserveBillingReservation(BillingReservationRequest{RequestId: "pool-A", UserId: u.Id, ModelName: "test", Preference: "subscription_first", ConsumeOrder: "expires_first", Amount: 10})
	require.NoError(t, err)
	_, err = SettleBillingReservation("pool-A", 10)
	require.NoError(t, err)
	prior := UsageBillingReceipt{Provider: UsageReceiptProviderCursorTurn, ReceiptId: "pooled-turn", Fingerprint: "owner", RequestId: "pool-A", WalletMarket: WalletMarketDomestic, UserId: u.Id, Quota: 10, State: UsageBillingReceiptStateProvisional}
	prior.FundingKind = "pooled"
	_, err = AdvanceUsageBillingReceipt(prior)
	require.NoError(t, err)
	final := prior
	final.RequestId = "pool-B"
	final.State = UsageBillingReceiptStateFinal
	final.Quota = 4
	claim, err := AdvanceUsageBillingReceipt(final)
	require.NoError(t, err)
	require.EqualValues(t, 3, claim.Refund.Wallet)
	require.EqualValues(t, 3, claim.Refund.Subscription)
	var r BillingReservation
	require.NoError(t, db.Where("request_id = ?", "pool-A").First(&r).Error)
	require.EqualValues(t, 4, r.ActualAmount)
	require.EqualValues(t, 0, r.WalletSettled)
	require.EqualValues(t, 4, r.SubscriptionSettled)
	require.Equal(t, BillingReservationStateSettled, r.State)
	require.EqualValues(t, 3, r.Version, "initial settle, provisional reprice claim, final settle each advance the version")
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 10, u.Quota)
}

func TestCursorTurnRefundFailureRollsBackReceiptAndMoney(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{}, &Token{}, &SubscriptionPreConsumeRecord{}, &BillingReservation{}, &UsageBillingReceipt{})
	u := User{Username: "refund-rollback", AffCode: "tr3", Quota: 900}
	require.NoError(t, db.Create(&u).Error)
	p := UsageBillingReceipt{Provider: UsageReceiptProviderCursorTurn, ReceiptId: "rollback-turn", Fingerprint: "owner", RequestId: "A", UserId: u.Id, TokenId: 999, FundingTokenQuota: 100, Quota: 100, WalletMarket: WalletMarketDomestic, State: UsageBillingReceiptStateProvisional}
	p.FundingKind = "wallet"
	_, err := AdvanceUsageBillingReceipt(p)
	require.NoError(t, err)
	p.Quota = 40
	p.State = UsageBillingReceiptStateFinal
	_, err = AdvanceUsageBillingReceipt(p)
	require.Error(t, err)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.Equal(t, 900, u.Quota)
	var saved UsageBillingReceipt
	require.NoError(t, db.First(&saved).Error)
	require.Equal(t, UsageBillingReceiptStateProvisional, saved.State)
	require.EqualValues(t, 100, saved.Quota)
}
