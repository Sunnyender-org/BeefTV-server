package service

// Background task that scans active subscriptions expiring within the
// configured window (default 3 days) and dispatches the "subscription
// expiring soon" transactional email exactly once per subscription row.
//
// Dedup mechanism: each UserSubscription row has an `expiry_reminder_sent_at`
// timestamp column; we mark it atomically via
// model.MarkSubscriptionExpiryReminderSent BEFORE sending the email, so
// concurrent ticks (or a process restart inside the window) cannot
// double-send.

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	// Tick hourly — finer granularity is unnecessary (we only need to catch
	// the day a subscription crosses into the 3-day window) and coarser
	// would risk missing the window if a tick is skipped.
	subscriptionExpiryReminderTickInterval = 1 * time.Hour

	// Window: send the reminder once the subscription has 3 days or less
	// left, but more than 0 (expired subs are handled by ExpireDue cron).
	subscriptionExpiryReminderWindowSeconds = 3 * 24 * 3600

	// Batch cap per tick — bounds a single tick's email blast (and DB
	// pressure) for protection against runaway state.
	subscriptionExpiryReminderBatchSize = 100
)

var (
	subscriptionExpiryReminderOnce    sync.Once
	subscriptionExpiryReminderRunning atomic.Bool
)

// StartSubscriptionExpiryReminderTask spawns the hourly tick. Master-node
// guard mirrors StartSubscriptionQuotaResetTask so we only run on one
// replica when scaled out.
func StartSubscriptionExpiryReminderTask() {
	subscriptionExpiryReminderOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), fmt.Sprintf(
				"subscription expiry reminder task started: tick=%s window=%ds",
				subscriptionExpiryReminderTickInterval,
				subscriptionExpiryReminderWindowSeconds,
			))
			ticker := time.NewTicker(subscriptionExpiryReminderTickInterval)
			defer ticker.Stop()

			runSubscriptionExpiryReminderOnce()
			for range ticker.C {
				runSubscriptionExpiryReminderOnce()
			}
		})
	})
}

func runSubscriptionExpiryReminderOnce() {
	if !subscriptionExpiryReminderRunning.CompareAndSwap(false, true) {
		return
	}
	defer subscriptionExpiryReminderRunning.Store(false)

	ctx := context.Background()
	sent := 0
	scanned := 0

	subs, err := model.FindSubscriptionsForExpiryReminder(
		subscriptionExpiryReminderWindowSeconds,
		subscriptionExpiryReminderBatchSize,
	)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("expiry reminder task: find failed: %v", err))
		return
	}
	scanned = len(subs)

	for i := range subs {
		sub := subs[i] // copy
		if dispatchExpiryReminder(ctx, &sub) {
			sent++
		}
	}

	if common.DebugEnabled && (scanned > 0 || sent > 0) {
		logger.LogDebug(ctx, "expiry reminder task tick: scanned=%d sent=%d", scanned, sent)
	}
}

// dispatchExpiryReminder marks the row sent first (atomic claim), then loads
// the plan + user email and dispatches the email. Returns true iff this call
// actually claimed and sent.
//
// Order matters: claim FIRST so a concurrent tick can't double-send. If the
// claim succeeds but the email send fails downstream (SMTP), we accept a
// missed reminder — sending twice is worse than not sending once.
func dispatchExpiryReminder(ctx context.Context, sub *model.UserSubscription) bool {
	if sub == nil || sub.UserId <= 0 || sub.EndTime <= 0 {
		return false
	}
	now := common.GetTimestamp()
	if sub.EndTime <= now {
		// Already expired by the time we got here — ExpireDue cron will
		// handle status transition; nothing to remind about.
		return false
	}

	action, claimed, err := model.ClaimSubscriptionExpiryReminder(sub, now)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("expiry reminder task: mark failed sub=%d: %v", sub.Id, err))
		return false
	}
	if !claimed {
		// Another tick / replica won the race.
		return false
	}

	plan, err := model.GetSubscriptionPlanById(sub.PlanId)
	if err != nil || plan == nil {
		_ = model.MarkSubscriptionRenewalActionFailed(action.Id, "plan_lookup")
		logger.LogWarn(ctx, fmt.Sprintf("expiry reminder task: plan load failed sub=%d plan=%d: %v",
			sub.Id, sub.PlanId, err))
		return false
	}
	email, err := model.GetUserEmail(sub.UserId)
	if err != nil {
		_ = model.MarkSubscriptionRenewalActionFailed(action.Id, "recipient_lookup")
		auditTransactionalEmail("expiry", sub.UserId, email, "recipient_lookup_error", err)
		return false
	}
	if email == "" {
		_ = model.MarkSubscriptionRenewalActionFailed(action.Id, "empty_recipient")
		// User has no email — claim is still consumed so we don't keep
		// retrying every tick; this is intentional. Route through the sender so
		// the transactional email audit still records why nothing hit SMTP.
		SendExpiryReminderEmailForUser(sub.UserId, "", plan.Title, "", "")
		return false
	}

	secondsLeft := sub.EndTime - now
	daysLeft := (secondsLeft + 86399) / 86400 // round up
	if daysLeft < 1 {
		daysLeft = 1
	}
	expiresAt := time.Unix(sub.EndTime, 0).Format("2006-01-02")

	SendExpiryReminderEmailForAction(
		sub.UserId,
		email,
		plan.Title,
		expiresAt,
		fmt.Sprintf("%d", daysLeft),
		sub.Id,
		action.Id,
	)
	return true
}
