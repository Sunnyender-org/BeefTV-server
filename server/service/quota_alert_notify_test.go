package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupQuotaAlertServiceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	require.NoError(t, db.AutoMigrate(
		&model.Option{},
		&model.User{},
		&model.UserWallet{},
		&model.AnalyticsUserAttribution{},
		&model.AnalyticsEvent{},
		&model.Task{},
		&model.Token{},
		&model.Channel{},
		&model.Log{},
		&model.UserSubscription{},
		&model.UserSubscriptionAlertState{},
		&model.SubscriptionPreConsumeRecord{},
		&model.Redemption{},
		&model.OnlineTaskBillingLedger{},
	))

	prevDB := model.DB
	prevLogDB := model.LOG_DB
	prevSQLite := common.UsingSQLite
	prevRedis := common.RedisEnabled
	prevBatch := common.BatchUpdateEnabled
	prevLimit := constant.NotifyLimitCount

	model.DB = db
	model.LOG_DB = db
	common.UsingSQLite = true
	common.RedisEnabled = false
	common.BatchUpdateEnabled = false
	constant.NotifyLimitCount = 50

	t.Cleanup(func() {
		model.DB = prevDB
		model.LOG_DB = prevLogDB
		common.UsingSQLite = prevSQLite
		common.RedisEnabled = prevRedis
		common.BatchUpdateEnabled = prevBatch
		constant.NotifyLimitCount = prevLimit
		_ = sqlDB.Close()
	})
	return db
}

func TestDefaultQuotaRemindThresholdIs20Units(t *testing.T) {
	require.Equal(t, 20*500000, common.DefaultQuotaRemindThreshold)
	require.Equal(t, 10_000_000, common.DefaultQuotaRemindThreshold)
}

func TestFormatEmailWalletQuota(t *testing.T) {
	require.Equal(t, "¥18.50", formatEmailWalletQuota(model.WalletMarketEnterprise, 9_250_000))
	require.Equal(t, "¥19.875", formatEmailWalletQuota(model.WalletMarketEnterprise, 9_937_500))
	require.Equal(t, "$18.50", formatEmailWalletQuota(model.WalletMarketGlobal, 9_250_000))
	require.Equal(t, "$0.00", formatEmailWalletQuota(model.WalletMarketDomestic, 0))
	require.Equal(t, "-¥1.25", formatEmailWalletQuota(model.WalletMarketEnterprise, -625_000))
}

func TestWalletQuotaAlertPerCycleDedupAndReArm(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault, prevBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() {
		sendTransactionalEmail = prevDefault
		sendBeefTVTransactionalEmail = prevBeefTV
	})

	type sentEmail struct {
		brand   string
		subject string
		to      string
		content string
	}
	var sent []sentEmail
	sendTransactionalEmail = func(subject, to, content string) error {
		sent = append(sent, sentEmail{brand: "BeefAPI", subject: subject, to: to, content: content})
		return nil
	}
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		sent = append(sent, sentEmail{brand: "BeefTV", subject: subject, to: to, content: content})
		return nil
	}

	user := &model.User{
		Username: "alert-cycle-" + common.GetUUID()[:8],
		Email:    "customer@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    11_000_000, // ¥22 / $22 domestic
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 11_000_000)) // ¥22
	require.NoError(t, model.DecreaseUserQuotaStrictForMarket(user.Id, model.WalletMarketEnterprise, 1_750_000)) // -> ¥18.50 (9,250,000)

	// 1) First drop below ¥20 sends exactly one BeefTV email to registered email.
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.Len(t, sent, 1)
	require.Equal(t, "BeefTV", sent[0].brand)
	require.Equal(t, "customer@example.invalid", sent[0].to)
	require.Contains(t, sent[0].content, "¥18.50")
	require.NotContains(t, sent[0].content, "18.500000")

	// 2) Second debit while still below ¥20 does NOT re-send.
	require.NoError(t, model.DecreaseUserQuotaStrictForMarket(user.Id, model.WalletMarketEnterprise, 1_000_000)) // -> ¥16.50
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.Len(t, sent, 1)

	// 3) Small refund still < ¥20 does NOT re-arm.
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 500_000)) // -> ¥17.50
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.Len(t, sent, 1)

	// 4) Top-up >= ¥20 followed by a large debit back < ¥20 re-arms and sends a fresh email.
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 5_000_000)) // -> ¥27.50
	require.NoError(t, model.DecreaseUserQuotaStrictForMarket(user.Id, model.WalletMarketEnterprise, 6_000_000)) // -> ¥15.50
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.Len(t, sent, 2)
	require.Contains(t, sent[1].content, "¥15.50")

	// 5) Domestic and Global wallets maintain independent latches and branding.
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketGlobal, 12_000_000)) // $24
	require.NoError(t, model.DecreaseUserQuotaStrictForMarket(user.Id, model.WalletMarketGlobal, 3_000_000)) // -> $18
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketGlobal, ""))
	require.Len(t, sent, 3)
	require.Equal(t, "BeefAPI", sent[2].brand)
	require.Contains(t, sent[2].content, "$18.00")

	// 6) Opt-out suppresses notifications even below threshold.
	settingBytes, err := common.Marshal(dto.UserSetting{QuotaWarningDisabled: true, QuotaWarningThreshold: 10_000_000})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", string(settingBytes)).Error)
	require.NoError(t, model.ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.Len(t, sent, 3)
}

func TestWalletQuotaAlertReleasesSlotOnDeliveryErrorAndSkipsEmptyEmail(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault, prevBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() {
		sendTransactionalEmail = prevDefault
		sendBeefTVTransactionalEmail = prevBeefTV
	})

	var attempt int32
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		if atomic.AddInt32(&attempt, 1) == 1 {
			return errors.New("smtp temporary failure")
		}
		return nil
	}

	user := &model.User{
		Username: "alert-retry-" + common.GetUUID()[:8],
		Email:    "",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    5_000_000,
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 5_000_000))

	// Empty recipient skips without claiming the latch.
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	var wallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", user.Id, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Equal(t, int64(0), wallet.QuotaAlertNotifiedAt)

	// Once email is bound: first attempt fails SMTP -> slot released -> second attempt succeeds.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("email", "bound@example.invalid").Error)
	err := CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv")
	require.Error(t, err)
	require.NoError(t, db.Where("user_id = ? AND market = ?", user.Id, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Equal(t, int64(0), wallet.QuotaAlertNotifiedAt)

	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	require.NoError(t, db.Where("user_id = ? AND market = ?", user.Id, model.WalletMarketEnterprise).First(&wallet).Error)
	require.Greater(t, wallet.QuotaAlertNotifiedAt, int64(0))
}

func TestAsyncTaskSettlementTriggersLowBalanceAlertOnlyOnSuccess(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault, prevBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() {
		sendTransactionalEmail = prevDefault
		sendBeefTVTransactionalEmail = prevBeefTV
	})

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- "BeefAPI:" + to
		return nil
	}
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		mailCh <- "BeefTV:" + to + ":" + content
		return nil
	}

	user := &model.User{
		Username: "async-task-" + common.GetUUID()[:8],
		Email:    "video@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	// Start at ¥17.00 (8,500,000); after ¥1.00 refund from failedTask -> ¥18.00 (9,000,000 < ¥20.00).
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 8_500_000))

	failedTask := &model.Task{
		TaskID:    "task-fail-" + common.GetUUID()[:8],
		Platform:  constant.TaskPlatformSuno,
		UserId:    user.Id,
		ChannelId: 1,
		Quota:     500_000,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
		},
	}
	require.NoError(t, db.Create(failedTask).Error)

	// Failure refund must NOT send a low-balance warning.
	failedTask.Status = model.TaskStatusFailure
	won, err := FinalizeTaskBilling(context.Background(), failedTask, model.TaskStatusInProgress, 0, "provider failed")
	require.NoError(t, err)
	require.True(t, won)
	select {
	case msg := <-mailCh:
		t.Fatalf("unexpected alert on task refund: %s", msg)
	case <-time.After(80 * time.Millisecond):
	}

	// Success settlement DOES send the BeefTV low-balance warning.
	successTask := &model.Task{
		TaskID:    "task-ok-" + common.GetUUID()[:8],
		Platform:  constant.TaskPlatformSuno,
		UserId:    user.Id,
		ChannelId: 1,
		Quota:     500_000,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
		},
	}
	require.NoError(t, db.Create(successTask).Error)
	successTask.Status = model.TaskStatusSuccess
	won, err = FinalizeTaskBilling(context.Background(), successTask, model.TaskStatusInProgress, 500_000, "completed")
	require.NoError(t, err)
	require.True(t, won)

	select {
	case msg := <-mailCh:
		require.True(t, strings.HasPrefix(msg, "BeefTV:video@example.invalid:"))
		require.Contains(t, msg, "¥18.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected async task settlement to send low-balance alert")
	}
}

func TestSubscriptionQuotaNotifyCrossesThresholdWithoutSpammingSmallPlans(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- content
		return nil
	}

	user := &model.User{
		Username: "sub-small-" + common.GetUUID()[:8],
		Email:    "sub@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 5_000_000, // $10
		AmountUsed:  3_000_000, // $6 used -> $4 remaining
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)

	// $10/day subscription plan (< $20 default threshold): effective threshold caps at 20% ($2 = 1,000,000).
	// Remaining drops from $5 to $4 (not crossing $2) -> NO email.
	aboveThreshold := &relaycommon.RelayInfo{
		RelayMode:                             1,
		UserId:                                user.Id,
		UserEmail:                             user.Email,
		BillingSource:                         BillingSourceSubscription,
		SubscriptionId:                        sub.Id,
		SubscriptionAmountTotal:               5_000_000, // $10
		SubscriptionAmountUsedAfterPreConsume: 3_000_000, // $6 used -> $4 remaining
		SubscriptionPreConsumed:               500_000,   // $1
	}
	checkAndSendSubscriptionQuotaNotify(aboveThreshold)
	select {
	case msg := <-mailCh:
		t.Fatalf("unexpected alert before crossing 20%% threshold: %s", msg)
	case <-time.After(80 * time.Millisecond):
	}

	// Remaining drops from $2.50 down to $1.50 (< $2) -> sends once.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(4_250_000)).Error)
	crossing := &relaycommon.RelayInfo{
		RelayMode:                             1,
		UserId:                                user.Id,
		UserEmail:                             user.Email,
		BillingSource:                         BillingSourceSubscription,
		SubscriptionId:                        sub.Id,
		SubscriptionAmountTotal:               5_000_000, // $10
		SubscriptionAmountUsedAfterPreConsume: 4_250_000, // $8.50 used -> $1.50 remaining
		SubscriptionPreConsumed:               500_000,   // $1
	}
	checkAndSendSubscriptionQuotaNotify(crossing)
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$1.50")
	case <-time.After(2 * time.Second):
		t.Fatal("expected subscription threshold crossing email")
	}

	// Next call while already below $2 ($1.50 -> $0.50) does NOT spam.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(4_750_000)).Error)
	alreadyBelow := &relaycommon.RelayInfo{
		RelayMode:                             1,
		UserId:                                user.Id,
		UserEmail:                             user.Email,
		BillingSource:                         BillingSourceSubscription,
		SubscriptionId:                        sub.Id,
		SubscriptionAmountTotal:               5_000_000,
		SubscriptionAmountUsedAfterPreConsume: 4_750_000, // $0.50 remaining
		SubscriptionPreConsumed:               500_000,
	}
	checkAndSendSubscriptionQuotaNotify(alreadyBelow)
	select {
	case msg := <-mailCh:
		t.Fatalf("unexpected repeat alert while already below threshold: %s", msg)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestEffectiveQuotaWarningThresholdClampsLegacyAndZeroAndTracksQuotaPerUnit(t *testing.T) {
	setupQuotaAlertServiceTestDB(t)
	model.InitOptionMap()

	prevThreshold := common.QuotaRemindThreshold
	prevUnit := common.QuotaPerUnit
	t.Cleanup(func() {
		common.QuotaRemindThreshold = prevThreshold
		common.QuotaPerUnit = prevUnit
		common.OptionMap["QuotaRemindThreshold"] = "10000000"
	})

	// Legacy 1000 or 0 options clamp to 20 currency units.
	require.NoError(t, model.UpdateOption("QuotaRemindThreshold", "0"))
	require.Equal(t, 10_000_000, common.EffectiveDefaultQuotaRemindThreshold())
	require.Equal(t, 10_000_000, EffectiveQuotaWarningThreshold(dto.UserSetting{}))

	require.NoError(t, model.UpdateOption("QuotaRemindThreshold", "1000"))
	require.Equal(t, 10_000_000, common.EffectiveDefaultQuotaRemindThreshold())
	require.Equal(t, 10_000_000, EffectiveQuotaWarningThreshold(dto.UserSetting{}))

	//tracks QuotaPerUnit dynamically when changed
	common.QuotaPerUnit = 1000
	common.QuotaRemindThreshold = common.DefaultQuotaRemindThreshold
	require.Equal(t, 20_000, common.EffectiveDefaultQuotaRemindThreshold())
	require.Equal(t, 20_000, EffectiveQuotaWarningThreshold(dto.UserSetting{}))

	// User-customized threshold and disable flag still take precedence.
	require.Equal(t, 50_000, EffectiveQuotaWarningThreshold(dto.UserSetting{QuotaWarningThreshold: 50_000}))
	require.Equal(t, 0, EffectiveQuotaWarningThreshold(dto.UserSetting{QuotaWarningDisabled: true, QuotaWarningThreshold: 50_000}))
}

func TestRawCreditRecoveryReArmsForOnlineTaskDirectDomesticDebit(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- to + ":" + content
		return nil
	}

	user := &model.User{
		Username: "online-rearm-" + common.GetUUID()[:8],
		Email:    "rearm@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    9_000_000, // $18 < $20
	}
	require.NoError(t, db.Create(user).Error)

	// 1) Initial drop alerts once.
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketDomestic, ""))
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$18.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected initial low-balance alert")
	}

	// 2) Recover >= $20 through Redemption raw SQL credit (adds $5 -> $23 = 11,500,000).
	key := common.GetUUID()
	redemption := &model.Redemption{
		UserId: user.Id,
		Name:   "recover-pack",
		Key:    key,
		Status: common.RedemptionCodeStatusEnabled,
		Quota:  2_500_000,
	}
	require.NoError(t, db.Create(redemption).Error)
	credited, err := model.Redeem(key, user.Id)
	require.NoError(t, err)
	require.Equal(t, 2_500_000, credited)

	var recovered model.User
	require.NoError(t, db.First(&recovered, user.Id).Error)
	require.Equal(t, 11_500_000, recovered.Quota)
	require.Equal(t, int64(0), recovered.QuotaAlertNotifiedAt)
	require.Equal(t, 0, recovered.QuotaAlertNotifiedThreshold)

	// 3) Settlement overrun through online_task_worker direct domestic update drops to $19 (9,500,000).
	ledger := &model.OnlineTaskBillingLedger{
		TaskID:         "task-direct-" + common.GetUUID()[:8],
		UserId:         user.Id,
		State:          model.OnlineTaskBillingStateReserved,
		FundingSource:  model.OnlineTaskFundingSourceWallet,
		ReservedQuota:  1_000_000,
		WalletReserved: 1_000_000,
	}
	require.NoError(t, db.Create(ledger).Error)
	var applied int64
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var settleErr error
		applied, _, _, settleErr = settleOnlineExperienceReservationSnapshotWithDB(tx, ledger, 3_000_000, model.WalletMarketDomestic)
		return settleErr
	}))
	require.EqualValues(t, 2_000_000, applied)

	PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		Market:        model.WalletMarketDomestic,
		BillingSource: ledger.FundingSource,
	})
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$19.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected second alert after raw redemption recovery and online task overrun")
	}
}

func TestPreWssConsumeQuotaTriggersSingleLowBalanceAlert(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- content
		return nil
	}

	user := &model.User{
		Username: "wss-alert-" + common.GetUUID()[:8],
		Email:    "wss@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    11_000_000, // $22
	}
	require.NoError(t, db.Create(user).Error)
	tok := &model.Token{
		UserId:         user.Id,
		Key:            strings.Repeat("w", 48),
		Name:           "wss-tok",
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
	}
	require.NoError(t, db.Create(tok).Error)

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	relayInfo := &relaycommon.RelayInfo{
		UserId:          user.Id,
		UserEmail:       user.Email,
		TokenId:         tok.Id,
		TokenKey:        tok.Key,
		TokenUnlimited:  true,
		OriginModelName: "gpt-4o-realtime-preview",
		WalletMarket:    model.WalletMarketDomestic,
	}
	usage := &dto.RealtimeUsage{
		InputTokenDetails:  dto.InputTokenDetails{TextTokens: 40_000}, // 40,000 * 37.5 = 1,500,000 ($3) -> drops $22 -> $19
		OutputTokenDetails: dto.OutputTokenDetails{},
	}
	require.NoError(t, PreWssConsumeQuota(ctx, relayInfo, usage))
	select {
	case <-mailCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected realtime WSS consumption below threshold to send alert")
	}

	// Second chunk while already below threshold must not spam.
	require.NoError(t, PreWssConsumeQuota(ctx, relayInfo, &dto.RealtimeUsage{
		InputTokenDetails: dto.InputTokenDetails{TextTokens: 100},
	}))
	select {
	case msg := <-mailCh:
		t.Fatalf("unexpected duplicate alert on second WSS chunk: %s", msg)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestAsyncSubscriptionTaskSettlementAndEnterpriseCNYBranding(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault, prevBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() {
		sendTransactionalEmail = prevDefault
		sendBeefTVTransactionalEmail = prevBeefTV
	})

	type sentMsg struct {
		brand   string
		to      string
		content string
	}
	mailCh := make(chan sentMsg, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- sentMsg{brand: "BeefAPI", to: to, content: content}
		return nil
	}
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		mailCh <- sentMsg{brand: "BeefTV", to: to, content: content}
		return nil
	}

	user := &model.User{
		Username: "async-sub-" + common.GetUUID()[:8],
		Email:    "subtask@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 15_000_000, // 30 units (threshold = 20 units = 10,000,000)
		AmountUsed:  6_000_000,  // pre-consumed includes this task's 2,000,000: remaining 9M (< 10M), was 11M (>= 10M)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)
	epoch := int64(1)
	task := &model.Task{
		TaskID:    "task-sub-" + common.GetUUID()[:8],
		Platform:  constant.TaskPlatformSuno,
		UserId:    user.Id,
		ChannelId: 1,
		Quota:     2_000_000,
		Status:    model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			BillingSource:           "subscription",
			SubscriptionId:          sub.Id,
			SubscriptionPeriodEpoch: &epoch,
		},
	}
	require.NoError(t, db.Create(task).Error)

	task.Status = model.TaskStatusSuccess
	won, err := FinalizeTaskBilling(context.Background(), task, model.TaskStatusInProgress, 2_000_000, "completed")
	require.NoError(t, err)
	require.True(t, won)

	select {
	case msg := <-mailCh:
		require.Equal(t, "BeefAPI", msg.brand)
		require.Equal(t, "subtask@example.invalid", msg.to)
		require.Contains(t, msg.content, "$18.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected async subscription task settlement to trigger alert")
	}

	// Enterprise / BeefTV subscription below threshold renders ¥ and BeefTV console top-up link.
	entUser := &model.User{
		Username: "async-ent-sub-" + common.GetUUID()[:8],
		Email:    "ent-subtask@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(entUser).Error)
	entSub := &model.UserSubscription{
		UserId:      entUser.Id,
		AmountTotal: 15_000_000, // ¥30 (threshold ¥20 = 10,000,000)
		AmountUsed:  6_000_000,  // remaining ¥18.00
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(entSub).Error)

	PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
		UserID:        entUser.Id,
		Market:        SiteMarketEnterprise,
		SiteBrand:     "beeftv",
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: entSub.Id,
			AmountTotal:    15_000_000,
			UsedAfter:      6_000_000,
			Consumed:       2_000_000,
		},
	})
	select {
	case msg := <-mailCh:
		require.Equal(t, "BeefTV", msg.brand)
		require.Contains(t, msg.content, "¥18.00")
		require.Contains(t, msg.content, "https://beeftv.app/console/topup")
	case <-time.After(2 * time.Second):
		t.Fatal("expected enterprise subscription crossing to use BeefTV template and ¥")
	}
}

func TestHotPathShortCircuitSkipsDBWhenAboveThreshold(t *testing.T) {
	setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 1)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- content
		return nil
	}

	above := 12_000_000
	// Detach DB temporarily to prove PublishQuotaSettlementAlert short-circuits in memory
	// without issuing any DB query when WalletAfter >= threshold + safety margin.
	prevDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = prevDB })

	PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
		UserID:        999,
		UserEmail:     "fast@example.invalid",
		UserSetting:   &dto.UserSetting{},
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceWallet,
		WalletAfter:   &above,
	})
	select {
	case msg := <-mailCh:
		t.Fatalf("unexpected alert on above-threshold short-circuit: %s", msg)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestOverseasAndEnterpriseIgnoreDomesticWebhookSetting(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault, prevBeefTV := sendTransactionalEmail, sendBeefTVTransactionalEmail
	t.Cleanup(func() {
		sendTransactionalEmail = prevDefault
		sendBeefTVTransactionalEmail = prevBeefTV
	})

	type sentMail struct {
		brand   string
		to      string
		content string
	}
	mailCh := make(chan sentMail, 6)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- sentMail{brand: "BeefAPI", to: to, content: content}
		return nil
	}
	sendBeefTVTransactionalEmail = func(subject, to, content string) error {
		mailCh <- sentMail{brand: "BeefTV", to: to, content: content}
		return nil
	}

	domesticSetting := dto.UserSetting{
		NotifyType:        dto.NotifyTypeWebhook,
		WebhookUrl:        "http://127.0.0.1:9/unused-hook",
		NotificationEmail: "ops-cn@example.invalid",
	}
	settingBytes, err := common.Marshal(domesticSetting)
	require.NoError(t, err)

	user := &model.User{
		Username: "intl-email-only-" + common.GetUUID()[:8],
		Email:    "owner@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    5_000_000,
		Setting:  string(settingBytes),
	}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, 5_000_000))
	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketGlobal, 5_000_000))

	// Enterprise wallet ignores domestic webhook/ops-cn overrides and sends BeefTV email to user.Email.
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketEnterprise, "beeftv"))
	select {
	case msg := <-mailCh:
		require.Equal(t, "BeefTV", msg.brand)
		require.Equal(t, "owner@example.invalid", msg.to)
		require.Contains(t, msg.content, "¥10.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected enterprise alert to email owner despite domestic webhook setting")
	}

	// Global wallet also ignores domestic webhook/ops-cn overrides and sends BeefAPI email to user.Email.
	require.NoError(t, CheckAndSendWalletQuotaNotify(user.Id, model.WalletMarketGlobal, "beefapi"))
	select {
	case msg := <-mailCh:
		require.Equal(t, "BeefAPI", msg.brand)
		require.Equal(t, "owner@example.invalid", msg.to)
		require.Contains(t, msg.content, "$10.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected global alert to email owner despite domestic webhook setting")
	}

	// Enterprise subscription event carrying domestic UserSetting and blank UserEmail falls back to DB user.Email.
	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 15_000_000,
		AmountUsed:  6_000_000,
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)
	PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     "",
		UserSetting:   &domesticSetting,
		Market:        model.WalletMarketEnterprise,
		SiteBrand:     "beeftv",
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    15_000_000,
			UsedAfter:      6_000_000,
			Consumed:       2_000_000,
		},
	})
	select {
	case msg := <-mailCh:
		require.Equal(t, "BeefTV", msg.brand)
		require.Equal(t, "owner@example.invalid", msg.to)
		require.Contains(t, msg.content, "¥18.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected enterprise subscription alert to resolve owner email from DB")
	}
}

func TestConcurrentSubscriptionCrossingDeduplicatesAndRefundReArms(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 16)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- to + ":" + content
		return nil
	}

	user := &model.User{
		Username: "sub-concurrent-" + common.GetUUID()[:8],
		Email:    "sub-cas@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 20_000_000, // 40 units
		AmountUsed:  11_000_000, // 22 units used -> 18 units left (9M < 10M threshold)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
				UserID:        user.Id,
				UserEmail:     user.Email,
				Market:        model.WalletMarketDomestic,
				BillingSource: BillingSourceSubscription,
				Subscription: &model.SubscriptionSettlementSnapshot{
					SubscriptionID: sub.Id,
					AmountTotal:    20_000_000,
					UsedAfter:      11_000_000,
					Consumed:       2_000_000, // was 11M (>= 10M), now 9M (< 10M)
				},
			})
		}()
	}
	wg.Wait()

	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "sub-cas@example.invalid")
	case <-time.After(2 * time.Second):
		t.Fatal("expected initial subscription crossing to send one alert")
	}
	select {
	case extra := <-mailCh:
		t.Fatalf("expected concurrent subscription crossings to deduplicate, got extra: %s", extra)
	case <-time.After(80 * time.Millisecond):
	}

	// Refund brings remaining quota back to 13M (>= 10M threshold) and re-arms the latch.
	reqID := "refund-sub-rearm-" + common.GetUUID()[:8]
	require.NoError(t, db.Create(&model.SubscriptionPreConsumeRecord{
		RequestId:          reqID,
		UserId:             user.Id,
		UserSubscriptionId: sub.Id,
		PeriodEpoch:        1,
		PreConsumed:        4_000_000,
		Status:             "consumed",
	}).Error)
	require.NoError(t, model.RefundSubscriptionPreConsume(reqID))

	// Dropping back across 10M after refund sends a second alert.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", 11_000_000).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      11_000_000,
			Consumed:       4_000_000, // was 13M (>= 10M), now 9M (< 10M)
		},
	})
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "sub-cas@example.invalid")
	case <-time.After(2 * time.Second):
		t.Fatal("expected re-armed subscription crossing after refund to send a second alert")
	}
}

func TestNearThresholdConcurrentDropsVerifyAgainstDB(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- to + ":" + content
		return nil
	}

	user := &model.User{
		Username: "near-threshold-" + common.GetUUID()[:8],
		Email:    "near@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Quota:    9_500_000, // DB already dropped below 10M threshold
	}
	require.NoError(t, db.Create(user).Error)

	// Stale pre-request WalletAfter snapshots above 10M but within the safety margin must still verify against DB.
	staleAfter := 10_250_000
	setting := dto.UserSetting{}
	for i := 0; i < 2; i++ {
		PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
			UserID:        user.Id,
			UserEmail:     user.Email,
			UserSetting:   &setting,
			Market:        model.WalletMarketDomestic,
			BillingSource: BillingSourceWallet,
			WalletAfter:   &staleAfter,
		})
	}

	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "near@example.invalid")
		require.Contains(t, msg, "$19.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected near-threshold stale snapshot to verify against DB and send alert")
	}
	select {
	case extra := <-mailCh:
		t.Fatalf("expected duplicate near-threshold drop to be suppressed, got extra: %s", extra)
	case <-time.After(80 * time.Millisecond):
	}
}

func TestSubscriptionAlertReloadsUserStateAndVerifiesLiveBalanceAndOnlineRefund(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.OnlineTaskOperation{}, &model.Artifact{}, &model.VideoPoll{}))

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 6)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- to + ":" + content
		return nil
	}

	enabledBytes, err := common.Marshal(dto.UserSetting{})
	require.NoError(t, err)
	user := &model.User{
		Username: "sub-reload-" + common.GetUUID()[:8],
		Email:    "sub-reload@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
		Setting:  string(enabledBytes),
	}
	require.NoError(t, db.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 20_000_000,
		AmountUsed:  12_000_000, // 8M left (< 10M)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)

	// 1) Stale enabled snapshot on event must be rejected once user disables alerts in DB.
	disabledBytes, err := common.Marshal(dto.UserSetting{QuotaWarningDisabled: true})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", string(disabledBytes)).Error)
	staleEnabled := dto.UserSetting{}
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		UserSetting:   &staleEnabled,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      12_000_000,
			Consumed:       3_000_000,
		},
	})
	select {
	case unexpected := <-mailCh:
		t.Fatalf("unexpected alert after user disabled quota warnings in DB: %s", unexpected)
	case <-time.After(60 * time.Millisecond):
	}

	// 2) Re-enable alerts, but simulate a credit/refund restoring DB subscription above threshold before dispatch runs.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", string(enabledBytes)).Error)
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(5_000_000)).Error) // 15M left >= 10M
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		UserSetting:   &staleEnabled,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      12_000_000, // stale crossing snapshot
			Consumed:       3_000_000,
		},
	})
	select {
	case unexpected := <-mailCh:
		t.Fatalf("unexpected alert when live DB subscription balance already recovered: %s", unexpected)
	case <-time.After(60 * time.Millisecond):
	}
	var unlatched model.UserSubscriptionAlertState
	unlatchErr := db.Where("user_id = ?", user.Id).First(&unlatched).Error
	if !errors.Is(unlatchErr, gorm.ErrRecordNotFound) {
		require.NoError(t, unlatchErr)
		require.Zero(t, unlatched.NotifiedAt)
	}

	// 3) Disabled user account stops alert even with stale enabled event snapshot and low subscription DB balance.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(12_000_000)).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("status", common.UserStatusDisabled).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		UserSetting:   &staleEnabled,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      12_000_000,
			Consumed:       3_000_000,
		},
	})
	select {
	case unexpected := <-mailCh:
		t.Fatalf("unexpected alert for disabled user account: %s", unexpected)
	case <-time.After(60 * time.Millisecond):
	}

	// 4) Re-enable user, trigger alert, then fail an online task via terminalizeOnlineExperienceTaskFailure
	// to verify the subscription failure refund re-arms the latch and a subsequent drop sends a 2nd alert.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("status", common.UserStatusEnabled).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      12_000_000,
			Consumed:       3_000_000,
		},
	})
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$16.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected first alert on active low subscription")
	}

	taskID := "oe-sub-refund-" + common.GetUUID()[:8]
	artID := "art-" + common.GetUUID()[:8]
	reqID := "sub-req-" + common.GetUUID()[:8]
	require.NoError(t, db.Create(&model.SubscriptionPreConsumeRecord{
		RequestId:          reqID,
		UserId:             user.Id,
		UserSubscriptionId: sub.Id,
		PeriodEpoch:        1,
		PreConsumed:        5_000_000,
		Status:             "consumed",
	}).Error)
	require.NoError(t, db.Create(&model.Task{
		TaskID:   taskID,
		Platform: constant.TaskPlatformSyncImage,
		UserId:   user.Id,
		Status:   model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{
			WalletMarket:  model.WalletMarketDomestic,
			BillingSource: model.OnlineTaskFundingSourceSubscription,
		},
	}).Error)
	require.NoError(t, db.Create(&model.Artifact{
		PublicID: artID,
		UserId:   user.Id,
		TaskID:   taskID,
		Status:   model.ArtifactStatusUploading,
	}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{
		TaskID:                taskID,
		UserId:                user.Id,
		State:                 model.OnlineTaskBillingStateReserved,
		FundingSource:         model.OnlineTaskFundingSourceSubscription,
		ReservedQuota:         5_000_000,
		SubscriptionReserved:  5_000_000,
		SubscriptionRequestId: reqID,
		Version:               1,
	}).Error)
	require.NoError(t, db.Create(&model.OnlineTaskOperation{
		UserId:             user.Id,
		TaskID:             taskID,
		ArtifactPublicID:   artID,
		IdempotencyKeyHash: strings.Repeat("a", 64),
		RequestHash:        strings.Repeat("b", 64),
		Operation:          "image",
		Model:              "gpt-image-1",
		DispatchPhase:      model.OnlineTaskDispatchPhaseExecuting,
		LeaseVersion:       1,
		LeaseExpiresAt:     now + 10,
	}).Error)

	terminal, termErr := terminalizeOnlineExperienceTaskFailure(context.Background(), onlineExperienceTerminalFailureCommand{
		Mode:         onlineExperienceTerminalFailureStaleExecuting,
		UserID:       user.Id,
		TaskID:       taskID,
		Now:          now + 100,
		ErrorCode:    "worker_timeout",
		ErrorMessage: "timed out",
	})
	require.NoError(t, termErr)
	require.True(t, terminal.Changed)

	var rearmed model.UserSubscription
	require.NoError(t, db.First(&rearmed, sub.Id).Error)
	require.EqualValues(t, 7_000_000, rearmed.AmountUsed)
	var rearmedState model.UserSubscriptionAlertState
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&rearmedState).Error)
	require.Zero(t, rearmedState.NotifiedAt)

	// Next drop triggers a second alert.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(13_000_000)).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      13_000_000,
			Consumed:       6_000_000,
		},
	})
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$14.00") // verified live DB remaining (20M - 13M = 7M = $14.00)
	case <-time.After(2 * time.Second):
		t.Fatal("expected second alert after online-task subscription refund re-armed latch")
	}

	// 5) Raising user threshold while already below the new threshold clears & re-arms cleanly
	// without requiring a fresh top-down crossing.
	raisedBytes, err := common.Marshal(dto.UserSetting{QuotaWarningThreshold: 15_000_000})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", string(raisedBytes)).Error)
	require.NoError(t, model.ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(13_500_000)).Error) // 6.5M left (already below 10M & 15M)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      13_500_000,
			Consumed:       500_000,
		},
	})
	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "$13.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected alert after user raised threshold while already below new threshold")
	}
	// Following settlement at the raised threshold must not spam.
	require.NoError(t, db.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_used", int64(14_000_000)).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     user.Email,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      14_000_000,
			Consumed:       500_000,
		},
	})
	select {
	case extra := <-mailCh:
		t.Fatalf("unexpected duplicate alert after raised-threshold send: %s", extra)
	case <-time.After(60 * time.Millisecond):
	}

	// 6) Soft-deleted users must never receive subscription alerts even when event carries old contact fields.
	require.NoError(t, model.ResetAllWalletQuotaAlertsForUser(user.Id))
	require.NoError(t, db.Delete(&model.User{}, user.Id).Error)
	dispatchSubscriptionQuotaAlert(model.QuotaSettlementEvent{
		UserID:        user.Id,
		UserEmail:     "deleted@example.invalid",
		UserSetting:   &staleEnabled,
		Market:        model.WalletMarketDomestic,
		BillingSource: BillingSourceSubscription,
		Subscription: &model.SubscriptionSettlementSnapshot{
			SubscriptionID: sub.Id,
			AmountTotal:    20_000_000,
			UsedAfter:      14_000_000,
			Consumed:       500_000,
		},
	})
	select {
	case unexpected := <-mailCh:
		t.Fatalf("unexpected alert for soft-deleted user: %s", unexpected)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestNearThresholdSubscriptionSnapshotVerifiesAgainstDB(t *testing.T) {
	db := setupQuotaAlertServiceTestDB(t)

	prevDefault := sendTransactionalEmail
	t.Cleanup(func() { sendTransactionalEmail = prevDefault })

	mailCh := make(chan string, 4)
	sendTransactionalEmail = func(subject, to, content string) error {
		mailCh <- to + ":" + content
		return nil
	}

	user := &model.User{
		Username: "near-sub-" + common.GetUUID()[:8],
		Email:    "near-sub@example.invalid",
		AffCode:  common.GetUUID()[:8],
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:      user.Id,
		AmountTotal: 20_000_000,
		AmountUsed:  10_500_000, // live DB dropped to 9.5M ($19.00 < $20 threshold)
		ResetEpoch:  1,
		Status:      "active",
		StartTime:   now - 60,
		EndTime:     now + 3600,
	}
	require.NoError(t, db.Create(sub).Error)

	// Stale snapshots report 10.25M ($20.50, above $20 but inside 1-unit margin -> must reach DB claim).
	setting := dto.UserSetting{}
	for i := 0; i < 2; i++ {
		PublishQuotaSettlementAlert(model.QuotaSettlementEvent{
			UserID:        user.Id,
			UserEmail:     user.Email,
			UserSetting:   &setting,
			Market:        model.WalletMarketDomestic,
			BillingSource: BillingSourceSubscription,
			Subscription: &model.SubscriptionSettlementSnapshot{
				SubscriptionID: sub.Id,
				AmountTotal:    20_000_000,
				UsedAfter:      9_750_000, // stale $20.50 remaining
				Consumed:       250_000,
			},
		})
	}

	select {
	case msg := <-mailCh:
		require.Contains(t, msg, "near-sub@example.invalid")
		require.Contains(t, msg, "$19.00")
	case <-time.After(2 * time.Second):
		t.Fatal("expected near-threshold subscription snapshot to verify live DB balance and send alert")
	}
	select {
	case extra := <-mailCh:
		t.Fatalf("expected second near-threshold subscription event to deduplicate, got extra: %s", extra)
	case <-time.After(80 * time.Millisecond):
	}
}
