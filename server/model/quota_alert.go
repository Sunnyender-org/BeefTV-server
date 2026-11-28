package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SubscriptionSettlementSnapshot captures subscription usage right after a
// billable settlement commits so crossing checks work identically for sync and async paths.
type SubscriptionSettlementSnapshot struct {
	SubscriptionID int
	Pooled         bool
	AmountTotal    int64
	UsedAfter      int64
	Consumed       int64
}

// QuotaSettlementEvent is the single post-settlement notification payload
// emitted by sync relays, realtime WebSocket debits, async task workers, and polling settlement.
type QuotaSettlementEvent struct {
	UserID        int
	UserEmail     string
	UserSetting   *dto.UserSetting
	Market        string
	SiteBrand     string
	BillingSource string
	WalletAfter   *int
	Subscription  *SubscriptionSettlementSnapshot
}

// UserQuotaAlertContext holds the minimal user + market-wallet columns needed
// to evaluate and claim a low-balance alert without loading the entire user row.
type UserQuotaAlertContext struct {
	UserID            int
	Email             string
	Status            int
	Setting           dto.UserSetting
	Market            string
	Quota             int
	NotifiedAt        int64
	NotifiedThreshold int
}

// UserSubscriptionAlertState persists each user's subscription low-balance
// alert latch and post-claim recovery watermarks in a dedicated row locked
// after user_subscriptions so subscription credits/refunds never contend with
// users or invert canonical billing lock order.
type UserSubscriptionAlertState struct {
	UserID            int    `gorm:"primaryKey;column:user_id;autoIncrement:false"`
	NotifiedAt        int64  `gorm:"column:notified_at;type:bigint;not null;default:0"`
	NotifiedThreshold int    `gorm:"column:notified_threshold;not null;default:0"`
	EffThreshold      int64  `gorm:"column:eff_threshold;type:bigint;not null;default:0"`
	SubID             int    `gorm:"column:sub_id;not null;default:0"`
	PeriodKey         string `gorm:"column:period_key;type:varchar(255);not null;default:''"`
	RunningPool       int64  `gorm:"column:running_pool;type:bigint;not null;default:0"`
	PeakPool          int64  `gorm:"column:peak_pool;type:bigint;not null;default:0"`
	PeakPoolSeq       int64  `gorm:"column:peak_pool_seq;type:bigint;not null;default:0"`
	PeakCardsJSON     string `gorm:"column:peak_cards_json;type:text"`
}

func (UserSubscriptionAlertState) TableName() string {
	return "user_subscription_alert_states"
}

var (
	quotaAlertClaimSeq             atomic.Int64
	testQuotaAlertResetHook        func(userID int, market string) error
	testSubWatermarkHook           func(tx *gorm.DB) error
	testBeforeSubWatermarkReadHook func()
	subAlertStateTableMu           sync.Mutex
	lastMigratedSubAlertDB         *gorm.DB
)

func isSubAlertTableCachedForDB(targetDB *gorm.DB) bool {
	subAlertStateTableMu.Lock()
	defer subAlertStateTableMu.Unlock()
	return !common.UsingSQLite && targetDB != nil && lastMigratedSubAlertDB == targetDB
}

func ensureSubscriptionAlertStateTable() error {
	targetDB := DB
	if targetDB == nil {
		return nil
	}
	subAlertStateTableMu.Lock()
	defer subAlertStateTableMu.Unlock()
	if !common.UsingSQLite && lastMigratedSubAlertDB == targetDB {
		return nil
	}
	if targetDB.Migrator().HasTable(&UserSubscriptionAlertState{}) {
		lastMigratedSubAlertDB = targetDB
		return nil
	}
	if err := targetDB.AutoMigrate(&UserSubscriptionAlertState{}); err != nil {
		return err
	}
	lastMigratedSubAlertDB = targetDB
	return nil
}

func subAlertStateTableExistsTx(tx *gorm.DB) bool {
	if isSubAlertTableCachedForDB(DB) {
		return true
	}
	return tx != nil && tx.Migrator().HasTable(&UserSubscriptionAlertState{})
}

func ensureUserSubscriptionAlertStateRow(db *gorm.DB, userID int) error {
	if db == nil || userID <= 0 {
		return nil
	}
	row := UserSubscriptionAlertState{
		UserID:        userID,
		PeakCardsJSON: "{}",
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoNothing: true,
	}).Create(&row).Error
}

func decodeSubscriptionPeakCards(raw string) map[string]int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return make(map[string]int64)
	}
	var cards map[string]int64
	if err := common.Unmarshal([]byte(trimmed), &cards); err != nil || cards == nil {
		return make(map[string]int64)
	}
	return cards
}

func encodeSubscriptionPeakCards(cards map[string]int64) string {
	if len(cards) == 0 {
		return "{}"
	}
	b, err := common.Marshal(cards)
	if err != nil || len(b) == 0 {
		return "{}"
	}
	return string(b)
}

func clearedSubscriptionAlertUpdates() map[string]interface{} {
	return map[string]interface{}{
		"notified_at":        int64(0),
		"notified_threshold": 0,
		"eff_threshold":      int64(0),
		"sub_id":             0,
		"period_key":         "",
		"running_pool":       int64(0),
		"peak_pool":          int64(0),
		"peak_pool_seq":      int64(0),
		"peak_cards_json":    "{}",
	}
}

func nextQuotaAlertClaimToken() int64 {
	candidate := time.Now().UnixNano()
	if candidate <= 0 {
		candidate = 1
	}
	for {
		prev := quotaAlertClaimSeq.Load()
		next := candidate
		if next <= prev {
			next = prev + 1
		}
		if quotaAlertClaimSeq.CompareAndSwap(prev, next) {
			return next
		}
	}
}

// ResetWalletQuotaAlertIfRecovered clears a wallet's low-balance alert latch
// once its balance has recovered at or above the threshold that triggered the
// last alert. Strictly post-commit and best-effort: never fail a credit/refund
// transaction because of notification bookkeeping.
func ResetWalletQuotaAlertIfRecovered(userID int, market string) {
	if DB == nil || userID <= 0 {
		return
	}
	market = normalizeWalletMarket(market)
	if hook := testQuotaAlertResetHook; hook != nil {
		if err := hook(userID, market); err != nil {
			common.SysLog(fmt.Sprintf("failed to reset quota alert latch for user %d market %s: %s", userID, market, err.Error()))
			return
		}
	}
	updates := map[string]interface{}{
		"quota_alert_notified_at":        int64(0),
		"quota_alert_notified_threshold": 0,
	}
	var err error
	if market == WalletMarketDomestic {
		err = DB.Model(&User{}).
			Where("id = ? AND quota_alert_notified_threshold > 0 AND quota >= quota_alert_notified_threshold", userID).
			Updates(updates).Error
	} else {
		err = DB.Model(&UserWallet{}).
			Where("user_id = ? AND market = ? AND quota_alert_notified_threshold > 0 AND quota >= quota_alert_notified_threshold", userID, market).
			Updates(updates).Error
	}
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to reset quota alert latch for user %d market %s: %s", userID, market, err.Error()))
	}
}

// GetUserQuotaAlertContext reads only the minimal alert columns for userID + market.
// Domestic reads require a single SELECT against users; global/enterprise add one narrow wallet SELECT.
func GetUserQuotaAlertContext(userID int, market string) (*UserQuotaAlertContext, error) {
	if DB == nil || userID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	market = normalizeWalletMarket(market)
	var user User
	if err := DB.Select("id", "email", "status", "setting", "quota", "quota_alert_notified_at", "quota_alert_notified_threshold").
		First(&user, userID).Error; err != nil {
		return nil, err
	}
	ctx := &UserQuotaAlertContext{
		UserID:            user.Id,
		Email:             user.Email,
		Status:            user.Status,
		Setting:           user.GetSetting(),
		Market:            market,
		Quota:             user.Quota,
		NotifiedAt:        user.QuotaAlertNotifiedAt,
		NotifiedThreshold: user.QuotaAlertNotifiedThreshold,
	}
	if market != WalletMarketDomestic {
		var wallet UserWallet
		err := DB.Select("quota", "quota_alert_notified_at", "quota_alert_notified_threshold").
			Where("user_id = ? AND market = ?", userID, market).
			First(&wallet).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			ctx.Quota = 0
			ctx.NotifiedAt = 0
			ctx.NotifiedThreshold = 0
			return ctx, nil
		}
		if err != nil {
			return nil, err
		}
		ctx.Quota = wallet.Quota
		ctx.NotifiedAt = wallet.QuotaAlertNotifiedAt
		ctx.NotifiedThreshold = wallet.QuotaAlertNotifiedThreshold
	}
	return ctx, nil
}

// ClaimWalletQuotaAlert atomically claims the per-cycle low-balance alert slot for
// (userID, market) when the current wallet quota is strictly below threshold.
func ClaimWalletQuotaAlert(
	userID int,
	market string,
	threshold int,
	currentQuota int,
	currentNotifiedAt int64,
	currentNotifiedThreshold int,
) (claimed bool, claimToken int64, latestQuota int, err error) {
	if DB == nil || userID <= 0 || threshold <= 0 {
		return false, 0, currentQuota, nil
	}
	market = normalizeWalletMarket(market)
	if currentQuota >= threshold {
		if currentNotifiedAt != 0 || currentNotifiedThreshold != 0 {
			ResetWalletQuotaAlertIfRecovered(userID, market)
		}
		return false, 0, currentQuota, nil
	}
	if currentNotifiedAt != 0 && currentNotifiedThreshold == threshold {
		return false, 0, currentQuota, nil
	}

	claimToken = nextQuotaAlertClaimToken()
	updates := map[string]interface{}{
		"quota_alert_notified_at":        claimToken,
		"quota_alert_notified_threshold": threshold,
	}
	var rowsAffected int64
	if market == WalletMarketDomestic {
		res := DB.Model(&User{}).
			Where("id = ? AND quota < ? AND (quota_alert_notified_at = 0 OR quota_alert_notified_threshold <> ?)", userID, threshold, threshold).
			Updates(updates)
		if res.Error != nil {
			return false, 0, currentQuota, res.Error
		}
		rowsAffected = res.RowsAffected
	} else {
		if err := ensureUserWalletWithDB(DB, userID, market); err != nil {
			return false, 0, currentQuota, err
		}
		res := DB.Model(&UserWallet{}).
			Where("user_id = ? AND market = ? AND quota < ? AND (quota_alert_notified_at = 0 OR quota_alert_notified_threshold <> ?)", userID, market, threshold, threshold).
			Updates(updates)
		if res.Error != nil {
			return false, 0, currentQuota, res.Error
		}
		rowsAffected = res.RowsAffected
	}
	if rowsAffected != 1 {
		return false, 0, currentQuota, nil
	}

	if market == WalletMarketDomestic {
		var u User
		if readErr := DB.Select("quota").Where("id = ?", userID).First(&u).Error; readErr == nil {
			return true, claimToken, u.Quota, nil
		}
	} else {
		var w UserWallet
		if readErr := DB.Select("quota").Where("user_id = ? AND market = ?", userID, market).First(&w).Error; readErr == nil {
			return true, claimToken, w.Quota, nil
		}
	}
	return true, claimToken, currentQuota, nil
}

// ReleaseWalletQuotaAlert rolls back a claimed alert slot when delivery fails
// before reaching the user, matching on both the monotonic claimToken and threshold.
func ReleaseWalletQuotaAlert(userID int, market string, claimToken int64, threshold int) error {
	if DB == nil || userID <= 0 || claimToken <= 0 {
		return nil
	}
	market = normalizeWalletMarket(market)
	updates := map[string]interface{}{
		"quota_alert_notified_at":        int64(0),
		"quota_alert_notified_threshold": 0,
	}
	if market == WalletMarketDomestic {
		return DB.Model(&User{}).
			Where("id = ? AND quota_alert_notified_at = ? AND quota_alert_notified_threshold = ?", userID, claimToken, threshold).
			Updates(updates).Error
	}
	return DB.Model(&UserWallet{}).
		Where("user_id = ? AND market = ? AND quota_alert_notified_at = ? AND quota_alert_notified_threshold = ?", userID, market, claimToken, threshold).
		Updates(updates).Error
}

// ResetAllWalletQuotaAlertsForUser clears low-balance alert latches across all markets
// and subscriptions for userID so an updated threshold or re-enabled alert takes effect immediately.
func ResetAllWalletQuotaAlertsForUser(userID int) error {
	if DB == nil || userID <= 0 {
		return nil
	}
	if err := ensureSubscriptionAlertStateTable(); err != nil {
		return err
	}
	userUpdates := map[string]interface{}{
		"quota_alert_notified_at":        int64(0),
		"quota_alert_notified_threshold": 0,
	}
	walletUpdates := map[string]interface{}{
		"quota_alert_notified_at":        int64(0),
		"quota_alert_notified_threshold": 0,
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&User{}).Where("id = ?", userID).Updates(userUpdates).Error; err != nil {
			return err
		}
		if err := tx.Model(&UserWallet{}).Where("user_id = ?", userID).Updates(walletUpdates).Error; err != nil {
			return err
		}
		if err := tx.Model(&UserSubscriptionAlertState{}).Where("user_id = ?", userID).Updates(clearedSubscriptionAlertUpdates()).Error; err != nil {
			return err
		}
		return nil
	})
}

func buildSubscriptionAlertPeriodKey(subs []UserSubscription) string {
	if len(subs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(subs))
	for _, s := range subs {
		parts = append(parts, fmt.Sprintf("%d:%d", s.Id, s.ResetEpoch))
	}
	raw := strings.Join(parts, ",")
	if len(raw) <= 240 {
		return raw
	}
	sum := sha256.Sum256([]byte(raw))
	return "sha256:" + hex.EncodeToString(sum[:])
}

type subCreditWatermarkEntry struct {
	SubID         int
	CreditedQuota int64
	CardRemAfter  int64
	BoundedActive bool
}

func makeSubCreditWatermarkEntry(sub UserSubscription, usedAfter int64, creditedQuota int64, now int64) subCreditWatermarkEntry {
	rem := sub.AmountTotal - usedAfter
	if rem < 0 {
		rem = 0
	}
	return subCreditWatermarkEntry{
		SubID:         sub.Id,
		CreditedQuota: creditedQuota,
		CardRemAfter:  rem,
		BoundedActive: sub.Status == "active" && sub.EndTime > now && sub.AmountTotal > 0,
	}
}

// recordSubscriptionDebitWatermarkBestEffortWithDB keeps UserSubscriptionAlertState.RunningPool
// synchronized when an active bounded subscription is debited, using a single-row update
// on user_subscription_alert_states without acquiring extra subscription row locks.
func recordSubscriptionDebitWatermarkBestEffortWithDB(tx *gorm.DB, userID int, debitedQuota int64) {
	if tx == nil || userID <= 0 || debitedQuota <= 0 {
		return
	}
	wmErr := tx.Transaction(func(inner *gorm.DB) error {
		if testSubWatermarkHook != nil {
			if err := testSubWatermarkHook(inner); err != nil {
				return err
			}
		}
		if !subAlertStateTableExistsTx(inner) {
			return nil
		}
		return inner.Model(&UserSubscriptionAlertState{}).
			Where("user_id = ? AND notified_at > 0", userID).
			Update("running_pool", gorm.Expr("running_pool - ?", debitedQuota)).Error
	})
	if wmErr != nil {
		common.SysLog(fmt.Sprintf("failed to record subscription debit watermark for user %d: %s", userID, wmErr.Error()))
	}
}

// recordSubscriptionCreditDeltaBestEffortWithDB records both per-card and aggregate
// pool recovery watermarks inside a savepoint on user_subscription_alert_states using
// the transaction's committed delta without reading or locking other subscription rows.
func recordSubscriptionCreditDeltaBestEffortWithDB(tx *gorm.DB, userID int, entries ...subCreditWatermarkEntry) {
	if tx == nil || userID <= 0 || len(entries) == 0 {
		return
	}
	hasWork := false
	for _, entry := range entries {
		if entry.BoundedActive && entry.SubID > 0 && (entry.CreditedQuota > 0 || entry.CardRemAfter > 0) {
			hasWork = true
			break
		}
	}
	if !hasWork {
		return
	}

	wmErr := tx.Transaction(func(inner *gorm.DB) error {
		if testSubWatermarkHook != nil {
			if err := testSubWatermarkHook(inner); err != nil {
				return err
			}
		}
		if !subAlertStateTableExistsTx(inner) {
			return nil
		}

		var state UserSubscriptionAlertState
		if err := forUpdateTx(inner).Where("user_id = ?", userID).First(&state).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if state.NotifiedAt == 0 && state.NotifiedThreshold == 0 && state.PeriodKey == "" {
			return nil
		}
		if testBeforeSubWatermarkReadHook != nil {
			testBeforeSubWatermarkReadHook()
		}

		cards := decodeSubscriptionPeakCards(state.PeakCardsJSON)
		cardsChanged := false
		var totalPoolCredit int64
		for _, entry := range entries {
			if !entry.BoundedActive || entry.SubID <= 0 {
				continue
			}
			if entry.CreditedQuota > 0 {
				totalPoolCredit += entry.CreditedQuota
			}
			key := strconv.Itoa(entry.SubID)
			if entry.CardRemAfter > cards[key] {
				cards[key] = entry.CardRemAfter
				cardsChanged = true
			}
		}

		updates := make(map[string]interface{}, 4)
		if cardsChanged {
			updates["peak_cards_json"] = encodeSubscriptionPeakCards(cards)
		}
		if totalPoolCredit > 0 {
			newRunningPool := state.RunningPool + totalPoolCredit
			updates["running_pool"] = newRunningPool
			if state.PeakPoolSeq <= state.NotifiedAt || newRunningPool > state.PeakPool {
				updates["peak_pool"] = newRunningPool
				updates["peak_pool_seq"] = nextQuotaAlertClaimToken()
			}
		}
		if len(updates) == 0 {
			return nil
		}
		return inner.Model(&UserSubscriptionAlertState{}).
			Where("user_id = ? AND notified_at = ?", userID, state.NotifiedAt).
			Updates(updates).Error
	})
	if wmErr != nil {
		common.SysLog(fmt.Sprintf("failed to record subscription credit watermark for user %d: %s", userID, wmErr.Error()))
	}
}

func hasSubscriptionRecoveredByWatermark(state UserSubscriptionAlertState, subs []UserSubscription) bool {
	if state.EffThreshold <= 0 {
		return true
	}
	if state.SubID == 0 {
		return state.PeakPoolSeq > state.NotifiedAt && state.PeakPool >= state.EffThreshold
	}
	found := false
	for _, s := range subs {
		if s.Id == state.SubID {
			found = true
			break
		}
	}
	if !found {
		return true
	}
	cards := decodeSubscriptionPeakCards(state.PeakCardsJSON)
	return cards[strconv.Itoa(state.SubID)] >= state.EffThreshold
}

// ResetSubscriptionQuotaAlertIfRecovered clears a user's latched subscription
// alert once recovery is confirmed post-commit.
func ResetSubscriptionQuotaAlertIfRecovered(subID int, userID int) {
	if userID <= 0 && subID > 0 && DB != nil && DB.Migrator().HasTable(&UserSubscription{}) {
		var sub UserSubscription
		if err := DB.Select("user_id").Where("id = ?", subID).First(&sub).Error; err == nil {
			userID = sub.UserId
		}
	}
	ResetUserSubscriptionQuotaAlertsIfRecovered(userID)
}

// ResetUserSubscriptionQuotaAlertsIfRecovered atomically clears the user-level subscription
// alert latch when the active subscription set/epoch changes, an unlimited subscription is active,
// or individual/aggregate subscription remaining quota recovers at or above the prior threshold.
func ResetUserSubscriptionQuotaAlertsIfRecovered(userID int) {
	if DB == nil || userID <= 0 || !DB.Migrator().HasTable(&UserSubscription{}) {
		return
	}
	if err := ensureSubscriptionAlertStateTable(); err != nil {
		common.SysLog(fmt.Sprintf("failed to ensure subscription alert state table for user %d: %s", userID, err.Error()))
		return
	}
	var probe UserSubscriptionAlertState
	if err := DB.Where("user_id = ?", userID).First(&probe).Error; err != nil {
		return
	}
	if probe.NotifiedAt == 0 && probe.NotifiedThreshold == 0 && probe.PeriodKey == "" {
		return
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		now := getDBTimestampTx(tx)
		var subs []UserSubscription
		if err := forUpdateTx(tx).
			Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now).
			Order("id ASC").
			Find(&subs).Error; err != nil {
			return err
		}

		var state UserSubscriptionAlertState
		if err := forUpdateTx(tx).Where("user_id = ?", userID).First(&state).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if state.NotifiedAt == 0 && state.NotifiedThreshold == 0 && state.PeriodKey == "" {
			return nil
		}

		currentPeriodKey := buildSubscriptionAlertPeriodKey(subs)
		hasUnlimited := false
		var aggRem, idSum, epochSum int64
		targetFound := false
		var targetRem int64
		for _, s := range subs {
			idSum += int64(s.Id)
			epochSum += s.ResetEpoch
			if s.AmountTotal <= 0 {
				hasUnlimited = true
			} else {
				rem := s.AmountTotal - s.AmountUsed
				aggRem += rem
				if s.Id == state.SubID {
					targetFound = true
					targetRem = rem
				}
			}
		}

		clearUpdates := clearedSubscriptionAlertUpdates()
		q := tx.Model(&UserSubscriptionAlertState{}).Where(
			"user_id = ? AND notified_at = ? AND notified_threshold = ? AND eff_threshold = ? AND sub_id = ? AND period_key = ?",
			userID,
			state.NotifiedAt,
			state.NotifiedThreshold,
			state.EffThreshold,
			state.SubID,
			state.PeriodKey,
		)
		wmRecovered := hasSubscriptionRecoveredByWatermark(state, subs)

		switch {
		case state.EffThreshold <= 0:
			return q.Updates(clearUpdates).Error
		case hasUnlimited:
			return q.Where(
				"EXISTS (SELECT 1 FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ? AND amount_total <= 0)",
				userID, "active", now,
			).Updates(clearUpdates).Error
		case currentPeriodKey != state.PeriodKey:
			return q.Where(
				"(SELECT COUNT(*) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ? AND "+
					"(SELECT COALESCE(SUM(id), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ? AND "+
					"(SELECT COALESCE(SUM(reset_epoch), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ?",
				userID, "active", now, int64(len(subs)),
				userID, "active", now, idSum,
				userID, "active", now, epochSum,
			).Updates(clearUpdates).Error
		case state.SubID == 0 && aggRem >= state.EffThreshold:
			return q.Where(
				"(SELECT COALESCE(SUM(amount_total - amount_used), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ? AND amount_total > 0) >= ?",
				userID, "active", now, state.EffThreshold,
			).Updates(clearUpdates).Error
		case state.SubID == 0 && wmRecovered:
			return q.Where("peak_pool_seq > notified_at AND peak_pool >= ?", state.EffThreshold).
				Updates(clearUpdates).Error
		case state.SubID > 0 && (!targetFound || targetRem >= state.EffThreshold):
			return q.Where(
				"NOT EXISTS (SELECT 1 FROM user_subscriptions WHERE id = ? AND user_id = ? AND status = ? AND end_time > ? AND amount_total > 0 AND amount_total - amount_used < ?)",
				state.SubID, userID, "active", now, state.EffThreshold,
			).Updates(clearUpdates).Error
		case state.SubID > 0 && wmRecovered:
			return q.Where("peak_cards_json = ?", state.PeakCardsJSON).
				Updates(clearUpdates).Error
		default:
			return nil
		}
	})
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to reset subscription quota alert latch for user %d: %s", userID, err.Error()))
	}
}

// ClaimSubscriptionQuotaAlert verifies live subscription balance and active period under
// row locks plus cross-DB SQL CAS and atomically claims the user-level subscription alert slot.
func ClaimSubscriptionQuotaAlert(subID int, userID int, pooled bool, userThreshold int) (claimed bool, claimToken int64, periodKey string, verifiedRemaining int64, err error) {
	if DB == nil || userID <= 0 || userThreshold <= 0 || (!pooled && subID <= 0) || !DB.Migrator().HasTable(&UserSubscription{}) {
		return false, 0, "", 0, nil
	}
	if tblErr := ensureSubscriptionAlertStateTable(); tblErr != nil {
		return false, 0, "", 0, tblErr
	}

	// Fast pre-check when already latched on the same active period and user threshold
	// with no recorded post-claim recovery watermark.
	var fastUser User
	if fastErr := DB.Select("id", "status").First(&fastUser, userID).Error; fastErr != nil {
		if errors.Is(fastErr, gorm.ErrRecordNotFound) {
			return false, 0, "", 0, nil
		}
		return false, 0, "", 0, fastErr
	}
	if fastUser.Status != common.UserStatusEnabled {
		return false, 0, "", 0, nil
	}
	nowFast := common.GetTimestamp()
	var fastSubs []UserSubscription
	if fastErr := DB.Select("id", "amount_total", "reset_epoch").
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", nowFast).
		Order("id ASC").
		Find(&fastSubs).Error; fastErr != nil {
		return false, 0, "", 0, fastErr
	}
	if len(fastSubs) == 0 {
		return false, 0, "", 0, nil
	}
	for _, s := range fastSubs {
		if s.AmountTotal <= 0 {
			return false, 0, "", 0, nil
		}
	}
	fastKey := buildSubscriptionAlertPeriodKey(fastSubs)
	var fastState UserSubscriptionAlertState
	fastStateErr := DB.Where("user_id = ?", userID).First(&fastState).Error
	if fastStateErr == nil {
		if fastState.NotifiedAt != 0 &&
			fastState.PeriodKey == fastKey &&
			fastState.NotifiedThreshold == userThreshold &&
			!hasSubscriptionRecoveredByWatermark(fastState, fastSubs) {
			return false, 0, "", 0, nil
		}
	} else if !errors.Is(fastStateErr, gorm.ErrRecordNotFound) {
		return false, 0, "", 0, fastStateErr
	}

	if rowErr := ensureUserSubscriptionAlertStateRow(DB, userID); rowErr != nil {
		return false, 0, "", 0, rowErr
	}

	txErr := DB.Transaction(func(tx *gorm.DB) error {
		var u User
		if readErr := tx.Select("id", "status").First(&u, userID).Error; readErr != nil {
			if errors.Is(readErr, gorm.ErrRecordNotFound) {
				return nil
			}
			return readErr
		}
		if u.Status != common.UserStatusEnabled {
			return nil
		}

		now := getDBTimestampTx(tx)
		var subs []UserSubscription
		if readErr := forUpdateTx(tx).
			Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now).
			Order("id ASC").
			Find(&subs).Error; readErr != nil {
			return readErr
		}
		if len(subs) == 0 {
			return nil
		}

		var state UserSubscriptionAlertState
		if readErr := forUpdateTx(tx).Where("user_id = ?", userID).First(&state).Error; readErr != nil {
			if errors.Is(readErr, gorm.ErrRecordNotFound) {
				if insErr := ensureUserSubscriptionAlertStateRow(tx, userID); insErr != nil {
					return insErr
				}
				if readErr = forUpdateTx(tx).Where("user_id = ?", userID).First(&state).Error; readErr != nil {
					return readErr
				}
			} else {
				return readErr
			}
		}

		var aggTotal, aggUsed, idSum, epochSum int64
		var target UserSubscription
		foundTarget := false
		for _, s := range subs {
			if s.AmountTotal <= 0 {
				return nil
			}
			aggTotal += s.AmountTotal
			aggUsed += s.AmountUsed
			idSum += int64(s.Id)
			epochSum += s.ResetEpoch
			if s.Id == subID {
				target = s
				foundTarget = true
			}
		}
		if aggTotal <= 0 {
			return nil
		}

		pKey := buildSubscriptionAlertPeriodKey(subs)
		if state.NotifiedAt != 0 &&
			state.PeriodKey == pKey &&
			state.NotifiedThreshold == userThreshold &&
			!hasSubscriptionRecoveredByWatermark(state, subs) {
			return nil
		}

		var eff, rem int64
		latchSubID := 0
		if pooled {
			eff = int64(userThreshold)
			if eff >= aggTotal {
				eff = aggTotal / 5
			}
			rem = aggTotal - aggUsed
		} else {
			if !foundTarget {
				return nil
			}
			eff = int64(userThreshold)
			if eff >= target.AmountTotal {
				eff = target.AmountTotal / 5
			}
			rem = target.AmountTotal - target.AmountUsed
			latchSubID = target.Id
		}
		if eff <= 0 || rem >= eff {
			return nil
		}
		if rem < 0 {
			rem = 0
		}

		token := nextQuotaAlertClaimToken()
		aggLiveRem := aggTotal - aggUsed
		if aggLiveRem < 0 {
			aggLiveRem = 0
		}
		q := tx.Model(&UserSubscriptionAlertState{}).Where("user_id = ?", userID)
		if state.NotifiedAt == 0 {
			q = q.Where("notified_at = 0")
		} else {
			q = q.Where("(notified_at = 0 OR notified_at = ?)", state.NotifiedAt)
		}
		q = q.Where(
			"EXISTS (SELECT 1 FROM users WHERE id = ? AND status = ? AND deleted_at IS NULL) AND "+
				"NOT EXISTS (SELECT 1 FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ? AND amount_total <= 0) AND "+
				"(SELECT COUNT(*) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ? AND "+
				"(SELECT COALESCE(SUM(id), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ? AND "+
				"(SELECT COALESCE(SUM(reset_epoch), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ?) = ?",
			userID, common.UserStatusEnabled,
			userID, "active", now,
			userID, "active", now, int64(len(subs)),
			userID, "active", now, idSum,
			userID, "active", now, epochSum,
		)
		if pooled {
			q = q.Where(
				"(SELECT COALESCE(SUM(amount_total - amount_used), 0) FROM user_subscriptions WHERE user_id = ? AND status = ? AND end_time > ? AND amount_total > 0) < ?",
				userID, "active", now, eff,
			)
		} else {
			q = q.Where(
				"EXISTS (SELECT 1 FROM user_subscriptions WHERE id = ? AND user_id = ? AND status = ? AND end_time > ? AND reset_epoch = ? AND amount_total > 0 AND amount_total - amount_used < ?)",
				target.Id, userID, "active", now, target.ResetEpoch, eff,
			)
		}

		res := q.Updates(map[string]interface{}{
			"notified_at":        token,
			"notified_threshold": userThreshold,
			"eff_threshold":      eff,
			"sub_id":             latchSubID,
			"period_key":         pKey,
			"running_pool":       aggLiveRem,
			"peak_pool":          aggLiveRem,
			"peak_pool_seq":      int64(0),
			"peak_cards_json":    "{}",
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 1 {
			claimed = true
			claimToken = token
			periodKey = pKey
			verifiedRemaining = rem
		}
		return nil
	})
	if txErr != nil {
		return false, 0, "", 0, txErr
	}
	return claimed, claimToken, periodKey, verifiedRemaining, nil
}

// ReleaseSubscriptionQuotaAlert rolls back a claimed subscription alert slot when
// delivery fails before reaching the customer.
func ReleaseSubscriptionQuotaAlert(userID int, claimToken int64, periodKey string, userThreshold int) error {
	if DB == nil || userID <= 0 || claimToken <= 0 {
		return nil
	}
	if err := ensureSubscriptionAlertStateTable(); err != nil {
		return err
	}
	return DB.Model(&UserSubscriptionAlertState{}).
		Where("user_id = ? AND notified_at = ? AND period_key = ? AND notified_threshold = ?",
			userID, claimToken, periodKey, userThreshold).
		Updates(clearedSubscriptionAlertUpdates()).Error
}

// ActiveSubscriptionsAlertSnapshotWithDB returns the aggregate bounded active
// subscription total/used snapshot inside an active transaction, or nil when any
// active subscription is unlimited.
func ActiveSubscriptionsAlertSnapshotWithDB(tx *gorm.DB, userID int, consumed int64) *SubscriptionSettlementSnapshot {
	if tx == nil || userID <= 0 || consumed <= 0 {
		return nil
	}
	now := common.GetTimestamp()
	var subs []UserSubscription
	if err := tx.Select("id", "amount_total", "amount_used", "reset_epoch").
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now).
		Order("id ASC").
		Find(&subs).Error; err != nil {
		return nil
	}
	var total, used int64
	anchorSubID := 0
	for _, sub := range subs {
		if sub.AmountTotal <= 0 {
			return nil
		}
		total += sub.AmountTotal
		used += sub.AmountUsed
		anchorSubID = sub.Id
	}
	if total <= 0 {
		return nil
	}
	return &SubscriptionSettlementSnapshot{
		SubscriptionID: anchorSubID,
		Pooled:         true,
		AmountTotal:    total,
		UsedAfter:      used,
		Consumed:       consumed,
	}
}
