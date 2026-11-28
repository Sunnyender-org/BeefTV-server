package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BillingReservationStateReserved = "reserved"
	BillingReservationStateSettled  = "settled"
	BillingReservationStateRefunded = "refunded"
)

var (
	ErrBillingReservationRefunded = errors.New("billing reservation already refunded")
	ErrBillingReservationConflict = errors.New("billing reservation request conflict")
)

type BillingReservationInsufficientError struct {
	Preference            string
	SubscriptionAvailable int64
	WalletAvailable       int64
	Required              int64
	Shortfall             int64
}

func (e *BillingReservationInsufficientError) Error() string {
	if e == nil {
		return ErrSubscriptionQuotaInsufficient.Error()
	}
	return fmt.Sprintf(
		"%s: preference=%s subscriptions=%d wallet=%d need=%d shortfall=%d",
		ErrSubscriptionQuotaInsufficient.Error(),
		e.Preference,
		e.SubscriptionAvailable,
		e.WalletAvailable,
		e.Required,
		e.Shortfall,
	)
}

func (e *BillingReservationInsufficientError) Unwrap() error {
	return ErrSubscriptionQuotaInsufficient
}

// BillingSubscriptionCandidate is the immutable input used to plan one
// request's subscription allocation. Database-backed reservation code builds
// this slice only after locking and applying due period resets.
type BillingSubscriptionCandidate struct {
	SubscriptionId int   `json:"subscription_id"`
	PeriodEpoch    int64 `json:"period_epoch"`
	AmountTotal    int64 `json:"amount_total"`
	AmountUsed     int64 `json:"amount_used"`
	EndTime        int64 `json:"end_time"`
}

// BillingSubscriptionAllocation is one non-zero subscription segment selected
// by PlanBillingAllocation.
type BillingSubscriptionAllocation struct {
	SubscriptionId int   `json:"subscription_id"`
	Amount         int64 `json:"amount"`
}

// BillingAllocationPlan is a pure decision result. A non-zero Shortfall means
// callers must reject the reservation without applying any segment.
type BillingAllocationPlan struct {
	SubscriptionAllocations []BillingSubscriptionAllocation `json:"subscription_allocations"`
	WalletAmount            int64                           `json:"wallet_amount"`
	Shortfall               int64                           `json:"shortfall"`
	CandidateSnapshot       []BillingSubscriptionCandidate  `json:"candidate_snapshot"`
}

// PlanBillingAllocation is the production policy owner for splitting one
// estimated charge across active subscriptions and the wallet.
func PlanBillingAllocation(
	amount int64,
	walletAvailable int64,
	preference string,
	consumeOrder string,
	candidates []BillingSubscriptionCandidate,
) BillingAllocationPlan {
	if amount <= 0 {
		return BillingAllocationPlan{}
	}
	if walletAvailable < 0 {
		walletAvailable = 0
	}
	preference = common.NormalizeBillingPreference(preference)
	consumeOrder = common.NormalizeSubscriptionConsumeOrder(consumeOrder)

	ordered := append([]BillingSubscriptionCandidate(nil), candidates...)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		switch consumeOrder {
		case "high_first":
			leftUnlimited := left.AmountTotal <= 0
			rightUnlimited := right.AmountTotal <= 0
			if leftUnlimited != rightUnlimited {
				return leftUnlimited
			}
			if left.AmountTotal != right.AmountTotal {
				return left.AmountTotal > right.AmountTotal
			}
		case "low_first":
			leftUnlimited := left.AmountTotal <= 0
			rightUnlimited := right.AmountTotal <= 0
			if leftUnlimited != rightUnlimited {
				return !leftUnlimited
			}
			if left.AmountTotal != right.AmountTotal {
				return left.AmountTotal < right.AmountTotal
			}
		}
		if left.EndTime != right.EndTime {
			return left.EndTime < right.EndTime
		}
		return left.SubscriptionId < right.SubscriptionId
	})

	allocateSubscriptions := func(need int64) ([]BillingSubscriptionAllocation, int64) {
		allocations := make([]BillingSubscriptionAllocation, 0, len(ordered))
		remaining := need
		for _, candidate := range ordered {
			if remaining <= 0 {
				break
			}
			available := remaining
			if candidate.AmountTotal > 0 {
				available = candidate.AmountTotal - candidate.AmountUsed
				if available <= 0 {
					continue
				}
				if available > remaining {
					available = remaining
				}
			}
			allocations = append(allocations, BillingSubscriptionAllocation{
				SubscriptionId: candidate.SubscriptionId,
				Amount:         available,
			})
			remaining -= available
		}
		return allocations, remaining
	}

	plan := BillingAllocationPlan{
		SubscriptionAllocations: make([]BillingSubscriptionAllocation, 0),
		CandidateSnapshot:       ordered,
	}
	switch preference {
	case "wallet_only":
		plan.WalletAmount = minInt64(amount, walletAvailable)
		plan.Shortfall = amount - plan.WalletAmount
	case "wallet_first":
		if walletAvailable >= amount {
			plan.WalletAmount = amount
			return plan
		}
		plan.SubscriptionAllocations, plan.Shortfall = allocateSubscriptions(amount)
	case "subscription_only":
		plan.SubscriptionAllocations, plan.Shortfall = allocateSubscriptions(amount)
	case "subscription_first":
		fallthrough
	default:
		var remaining int64
		plan.SubscriptionAllocations, remaining = allocateSubscriptions(amount)
		plan.WalletAmount = minInt64(remaining, walletAvailable)
		plan.Shortfall = remaining - plan.WalletAmount
	}
	return plan
}

// BillingReservation is the durable request-level billing truth. It owns the
// idempotent reserved -> settled/refunded transition for both subscription and
// wallet segments.
type BillingReservation struct {
	Id                    int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	RequestId             string `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_bill_res_request"`
	UserId                int    `json:"user_id" gorm:"not null;index:idx_bill_res_user_state,priority:1"`
	State                 string `json:"state" gorm:"type:varchar(32);not null;default:'reserved';index:idx_bill_res_user_state,priority:2;index:idx_bill_res_state_updated,priority:1"`
	FundingSource         string `json:"funding_source" gorm:"type:varchar(32);not null"`
	BillingPreference     string `json:"billing_preference" gorm:"type:varchar(32);not null"`
	SubscriptionOrder     string `json:"subscription_order" gorm:"type:varchar(32);not null"`
	ModelName             string `json:"model_name" gorm:"type:varchar(191);not null;default:''"`
	GroupName             string `json:"group_name" gorm:"type:varchar(64);not null;default:''"`
	EstimatedAmount       int64  `json:"estimated_amount" gorm:"type:bigint;not null;default:0"`
	ReservedAmount        int64  `json:"reserved_amount" gorm:"type:bigint;not null;default:0"`
	ActualAmount          int64  `json:"actual_amount" gorm:"type:bigint;not null;default:0"`
	SubscriptionReserved  int64  `json:"subscription_reserved" gorm:"type:bigint;not null;default:0"`
	SubscriptionSettled   int64  `json:"subscription_settled" gorm:"type:bigint;not null;default:0"`
	WalletReserved        int64  `json:"wallet_reserved" gorm:"type:bigint;not null;default:0"`
	WalletSettled         int64  `json:"wallet_settled" gorm:"type:bigint;not null;default:0"`
	ShortfallAmount       int64  `json:"shortfall_amount" gorm:"type:bigint;not null;default:0"`
	CandidateSnapshotJSON string `json:"-" gorm:"type:text;not null"`
	Version               int64  `json:"version" gorm:"type:bigint;not null;default:0"`
	TerminalAt            int64  `json:"terminal_at" gorm:"type:bigint;not null;default:0"`
	CreatedAt             int64  `json:"created_at" gorm:"type:bigint;autoCreateTime"`
	UpdatedAt             int64  `json:"updated_at" gorm:"type:bigint;autoUpdateTime;index:idx_bill_res_user_state,priority:3;index:idx_bill_res_state_updated,priority:2"`

	Allocations []BillingReservationAllocation `json:"allocations" gorm:"-"`
}

func (BillingReservation) TableName() string {
	return "billing_reservations"
}

// BillingReservationAllocation stores every subscription that actually owns a
// non-zero reserved or settled segment for a request.
type BillingReservationAllocation struct {
	Id             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ReservationId  int64  `json:"reservation_id" gorm:"not null;uniqueIndex:ux_bill_alloc_res_sub,priority:1;index:idx_bill_alloc_res_seq,priority:1"`
	Sequence       int    `json:"sequence" gorm:"type:int;not null;default:0;index:idx_bill_alloc_res_seq,priority:2"`
	SubscriptionId int    `json:"subscription_id" gorm:"type:int;not null;uniqueIndex:ux_bill_alloc_res_sub,priority:2;index"`
	PeriodEpoch    int64  `json:"period_epoch" gorm:"type:bigint;not null;default:0"`
	ReservedAmount int64  `json:"reserved_amount" gorm:"type:bigint;not null;default:0"`
	SettledAmount  int64  `json:"settled_amount" gorm:"type:bigint;not null;default:0"`
	AppliedDelta   int64  `json:"applied_delta" gorm:"type:bigint;not null;default:0"`
	AbsorbedAmount int64  `json:"absorbed_amount" gorm:"type:bigint;not null;default:0"`
	AbsorbedReason string `json:"absorbed_reason" gorm:"type:varchar(64);not null;default:''"`
	CreatedAt      int64  `json:"created_at" gorm:"type:bigint;autoCreateTime"`
	UpdatedAt      int64  `json:"updated_at" gorm:"type:bigint;autoUpdateTime"`
}

func (BillingReservationAllocation) TableName() string {
	return "billing_reservation_allocations"
}

type BillingReservationRequest struct {
	RequestId    string
	UserId       int
	ModelName    string
	GroupName    string
	Preference   string
	ConsumeOrder string
	Amount       int64
}

// ReserveBillingReservation atomically reserves every selected subscription
// segment, the optional wallet segment, and the durable request ledger.
func ReserveBillingReservation(request BillingReservationRequest) (*BillingReservation, error) {
	var reservation *BillingReservation
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reserveErr error
		reservation, reserveErr = ReserveBillingReservationWithDB(tx, request)
		return reserveErr
	})
	if err != nil {
		return nil, err
	}
	if reservation != nil && reservation.WalletReserved > 0 {
		_ = InvalidateUserCache(request.UserId)
	}
	return reservation, nil
}

// ReserveBillingReservationWithDB performs the same reservation through the
// caller's transaction and intentionally has no cache side effects.
func ReserveBillingReservationWithDB(tx *gorm.DB, request BillingReservationRequest) (*BillingReservation, error) {
	if tx == nil {
		return nil, errors.New("database transaction is nil")
	}
	request.RequestId = strings.TrimSpace(request.RequestId)
	if request.RequestId == "" {
		return nil, errors.New("requestId is empty")
	}
	if len(request.RequestId) > 64 {
		return nil, errors.New("requestId exceeds 64 characters")
	}
	if request.UserId <= 0 {
		return nil, errors.New("invalid userId")
	}
	if request.Amount <= 0 {
		return nil, errors.New("amount must be > 0")
	}
	request.Preference = common.NormalizeBillingPreference(request.Preference)
	request.ConsumeOrder = common.NormalizeSubscriptionConsumeOrder(request.ConsumeOrder)

	var reservation *BillingReservation
	err := func() error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "quota").
			Where("id = ?", request.UserId).
			First(&user).Error; err != nil {
			return err
		}

		var existing BillingReservation
		existingQuery := tx.Where("request_id = ?", request.RequestId).Limit(1).Find(&existing)
		if existingQuery.Error != nil {
			return existingQuery.Error
		}
		if existingQuery.RowsAffected > 0 {
			if existing.UserId != request.UserId ||
				existing.EstimatedAmount != request.Amount ||
				existing.BillingPreference != request.Preference ||
				existing.SubscriptionOrder != request.ConsumeOrder {
				return fmt.Errorf("%w: request=%s", ErrBillingReservationConflict, request.RequestId)
			}
			if existing.State == BillingReservationStateRefunded {
				return ErrBillingReservationRefunded
			}
			if err := loadBillingReservationAllocations(tx, &existing); err != nil {
				return err
			}
			reservation = &existing
			return nil
		}

		now := getDBTimestampTx(tx)
		var subscriptions []UserSubscription
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND status = ? AND end_time > ?", request.UserId, "active", now).
			Order("id ASC").
			Find(&subscriptions).Error; err != nil {
			return err
		}

		candidates := make([]BillingSubscriptionCandidate, 0, len(subscriptions))
		for index := range subscriptions {
			subscription := &subscriptions[index]
			plan, err := getSubscriptionPlanByIdTx(tx, subscription.PlanId)
			if err != nil {
				return err
			}
			if err := maybeResetUserSubscriptionWithPlanTx(tx, subscription, plan, now); err != nil {
				return err
			}
			candidates = append(candidates, BillingSubscriptionCandidate{
				SubscriptionId: subscription.Id,
				PeriodEpoch:    subscription.ResetEpoch,
				AmountTotal:    subscription.AmountTotal,
				AmountUsed:     subscription.AmountUsed,
				EndTime:        subscription.EndTime,
			})
		}

		allocationPlan := PlanBillingAllocation(
			request.Amount,
			int64(user.Quota),
			request.Preference,
			request.ConsumeOrder,
			candidates,
		)
		if allocationPlan.Shortfall > 0 {
			subscriptionAvailable := int64(0)
			for _, allocation := range allocationPlan.SubscriptionAllocations {
				subscriptionAvailable += allocation.Amount
			}
			return &BillingReservationInsufficientError{
				Preference:            request.Preference,
				SubscriptionAvailable: subscriptionAvailable,
				WalletAvailable:       int64(user.Quota),
				Required:              request.Amount,
				Shortfall:             allocationPlan.Shortfall,
			}
		}

		snapshotJSON, err := common.Marshal(allocationPlan.CandidateSnapshot)
		if err != nil {
			return err
		}
		subscriptionReserved := int64(0)
		for _, allocation := range allocationPlan.SubscriptionAllocations {
			subscriptionReserved += allocation.Amount
		}
		record := &BillingReservation{
			RequestId:             request.RequestId,
			UserId:                request.UserId,
			State:                 BillingReservationStateReserved,
			FundingSource:         billingFundingSource(subscriptionReserved, allocationPlan.WalletAmount),
			BillingPreference:     request.Preference,
			SubscriptionOrder:     request.ConsumeOrder,
			ModelName:             strings.TrimSpace(request.ModelName),
			GroupName:             strings.TrimSpace(request.GroupName),
			EstimatedAmount:       request.Amount,
			ReservedAmount:        subscriptionReserved + allocationPlan.WalletAmount,
			SubscriptionReserved:  subscriptionReserved,
			SubscriptionSettled:   subscriptionReserved,
			WalletReserved:        allocationPlan.WalletAmount,
			WalletSettled:         allocationPlan.WalletAmount,
			CandidateSnapshotJSON: string(snapshotJSON),
		}
		if err := tx.Create(record).Error; err != nil {
			return err
		}

		candidateByID := make(map[int]BillingSubscriptionCandidate, len(candidates))
		for _, candidate := range candidates {
			candidateByID[candidate.SubscriptionId] = candidate
		}
		candidateSequence := make(map[int]int, len(allocationPlan.CandidateSnapshot))
		for index, candidate := range allocationPlan.CandidateSnapshot {
			candidateSequence[candidate.SubscriptionId] = index + 1
		}
		record.Allocations = make([]BillingReservationAllocation, 0, len(allocationPlan.SubscriptionAllocations))
		var boundedSubReserved int64
		for _, allocation := range allocationPlan.SubscriptionAllocations {
			candidate, ok := candidateByID[allocation.SubscriptionId]
			if !ok {
				return fmt.Errorf("%w: missing candidate subscription=%d", ErrBillingReservationConflict, allocation.SubscriptionId)
			}
			reserve := tx.Model(&UserSubscription{}).
				Where("id = ? AND reset_epoch = ? AND status = ? AND end_time > ?",
					allocation.SubscriptionId, candidate.PeriodEpoch, "active", now).
				Where("(amount_total <= ? OR amount_used <= amount_total - ?)", 0, allocation.Amount).
				Updates(map[string]interface{}{
					"amount_used": gorm.Expr("amount_used + ?", allocation.Amount),
					"updated_at":  common.GetTimestamp(),
				})
			if reserve.Error != nil {
				return reserve.Error
			}
			if reserve.RowsAffected != 1 {
				return fmt.Errorf("%w: subscription=%d", ErrSubscriptionReservationConflict, allocation.SubscriptionId)
			}
			if candidate.AmountTotal > 0 && allocation.Amount > 0 {
				boundedSubReserved += allocation.Amount
			}
			allocationRecord := BillingReservationAllocation{
				ReservationId:  record.Id,
				Sequence:       candidateSequence[allocation.SubscriptionId],
				SubscriptionId: allocation.SubscriptionId,
				PeriodEpoch:    candidate.PeriodEpoch,
				ReservedAmount: allocation.Amount,
				SettledAmount:  allocation.Amount,
			}
			if err := tx.Create(&allocationRecord).Error; err != nil {
				return err
			}
			record.Allocations = append(record.Allocations, allocationRecord)
		}
		if boundedSubReserved > 0 {
			recordSubscriptionDebitWatermarkBestEffortWithDB(tx, request.UserId, boundedSubReserved)
		}

		if err := DecreaseUserQuotaStrictWithDB(tx, request.UserId, int(allocationPlan.WalletAmount)); err != nil {
			return err
		}
		reservation = record
		return nil
	}()
	if err != nil {
		return nil, err
	}
	return reservation, nil
}

// SettleBillingReservation converts a durable reservation into its final
// charge. Negative deltas release wallet first and subscription allocations in
// reverse order. Positive deltas may use only the captured candidate snapshot;
// subscription_only never falls through to the wallet.
func SettleBillingReservation(requestId string, finalAmount int64) (*BillingReservation, error) {
	var settledReservation *BillingReservation
	var walletChanged bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var settleErr error
		settledReservation, walletChanged, settleErr = SettleBillingReservationWithDB(tx, requestId, finalAmount)
		return settleErr
	})
	if err != nil {
		return nil, err
	}
	if walletChanged && settledReservation != nil {
		_ = InvalidateUserCache(settledReservation.UserId)
		if settledReservation.WalletSettled < settledReservation.WalletReserved {
			ResetWalletQuotaAlertIfRecovered(settledReservation.UserId, WalletMarketDomestic)
		}
	}
	if settledReservation != nil && settledReservation.SubscriptionSettled < settledReservation.SubscriptionReserved {
		ResetUserSubscriptionQuotaAlertsIfRecovered(settledReservation.UserId)
	}
	return settledReservation, nil
}

// SettleBillingReservationWithDB settles through the caller's transaction and
// reports whether the wallet cache must be invalidated after commit.
func SettleBillingReservationWithDB(tx *gorm.DB, requestId string, finalAmount int64) (*BillingReservation, bool, error) {
	if tx == nil {
		return nil, false, errors.New("database transaction is nil")
	}
	requestId = strings.TrimSpace(requestId)
	if requestId == "" {
		return nil, false, errors.New("requestId is empty")
	}
	if finalAmount < 0 {
		return nil, false, errors.New("final amount must be non-negative")
	}

	var settledReservation *BillingReservation
	walletChanged := false
	err := func() error {
		reservation, user, err := lockBillingReservationForTerminal(tx, requestId)
		if err != nil {
			return err
		}
		if err := loadBillingReservationAllocations(tx, reservation); err != nil {
			return err
		}
		switch reservation.State {
		case BillingReservationStateSettled:
			if reservation.ActualAmount != finalAmount {
				return fmt.Errorf(
					"%w: request=%s settled=%d actual=%d",
					ErrBillingReservationConflict,
					requestId,
					reservation.ActualAmount,
					finalAmount,
				)
			}
			settledReservation = reservation
			return nil
		case BillingReservationStateRefunded:
			return ErrBillingReservationRefunded
		case BillingReservationStateReserved:
			// continue
		default:
			return fmt.Errorf("%w: invalid state=%s", ErrBillingReservationConflict, reservation.State)
		}

		var snapshot []BillingSubscriptionCandidate
		if err := common.UnmarshalJsonStr(reservation.CandidateSnapshotJSON, &snapshot); err != nil {
			return err
		}
		now := getDBTimestampTx(tx)
		subscriptions, err := lockBillingReservationSubscriptions(tx, snapshot, reservation.Allocations)
		if err != nil {
			return err
		}
		subscriptionByID := make(map[int]*UserSubscription, len(subscriptions))
		for index := range subscriptions {
			subscriptionByID[subscriptions[index].Id] = &subscriptions[index]
		}
		allocationIndexBySubscriptionID := make(map[int]int, len(reservation.Allocations))
		for index := range reservation.Allocations {
			allocationIndexBySubscriptionID[reservation.Allocations[index].SubscriptionId] = index
		}

		subscriptionSettled := reservation.SubscriptionReserved
		walletSettled := reservation.WalletReserved
		shortfall := int64(0)
		delta := finalAmount - reservation.ReservedAmount

		if delta < 0 {
			refundRemaining := -delta
			walletRefund := minInt64(refundRemaining, walletSettled)
			if walletRefund > 0 {
				if err := increaseUserQuotaWithDB(tx, reservation.UserId, walletRefund); err != nil {
					return err
				}
				user.Quota += int(walletRefund)
				walletSettled -= walletRefund
				refundRemaining -= walletRefund
				walletChanged = true
			}

			var creditEntries []subCreditWatermarkEntry
			for index := len(reservation.Allocations) - 1; index >= 0 && refundRemaining > 0; index-- {
				allocation := &reservation.Allocations[index]
				release := minInt64(refundRemaining, allocation.SettledAmount)
				if release <= 0 {
					continue
				}
				subscription := subscriptionByID[allocation.SubscriptionId]
				if subscription == nil {
					return fmt.Errorf("%w: missing subscription=%d", ErrBillingReservationConflict, allocation.SubscriptionId)
				}
				allocation.SettledAmount -= release
				subscriptionSettled -= release
				refundRemaining -= release
				if subscription.ResetEpoch != allocation.PeriodEpoch {
					allocation.AbsorbedAmount += release
					allocation.AbsorbedReason = "period_reset"
					continue
				}
				refund := tx.Model(&UserSubscription{}).
					Where("id = ? AND reset_epoch = ? AND amount_used >= ?",
						subscription.Id, allocation.PeriodEpoch, release).
					Updates(map[string]interface{}{
						"amount_used": gorm.Expr("amount_used - ?", release),
						"updated_at":  common.GetTimestamp(),
					})
				if refund.Error != nil {
					return refund.Error
				}
				if refund.RowsAffected != 1 {
					return fmt.Errorf(
						"%w: subscription=%d refund=%d",
						ErrSubscriptionReservationConflict,
						subscription.Id,
						release,
					)
				}
				subscription.AmountUsed -= release
				allocation.AppliedDelta -= release
				creditEntries = append(creditEntries, makeSubCreditWatermarkEntry(*subscription, subscription.AmountUsed, release, now))
			}
			if refundRemaining > 0 {
				return fmt.Errorf("%w: unallocated refund=%d", ErrBillingReservationConflict, refundRemaining)
			}
			if len(creditEntries) > 0 {
				recordSubscriptionCreditDeltaBestEffortWithDB(tx, reservation.UserId, creditEntries...)
			}
		} else if delta > 0 {
			remaining := delta
			var boundedSubCharged int64
			chargeWallet := func() error {
				if remaining <= 0 {
					return nil
				}
				walletCharge := remaining
				if err := decreaseUserQuotaUnboundedWithDB(tx, reservation.UserId, walletCharge); err != nil {
					return err
				}
				user.Quota -= int(walletCharge)
				walletSettled += walletCharge
				remaining = 0
				walletChanged = true
				return nil
			}
			chargeSubscriptions := func() error {
				for sequence, candidate := range snapshot {
					if remaining <= 0 {
						break
					}
					subscription := subscriptionByID[candidate.SubscriptionId]
					if subscription == nil ||
						subscription.Status != "active" ||
						subscription.EndTime <= now ||
						subscription.ResetEpoch != candidate.PeriodEpoch {
						continue
					}
					headroom := remaining
					if subscription.AmountTotal > 0 {
						headroom = subscription.AmountTotal - subscription.AmountUsed
						if headroom <= 0 {
							continue
						}
						if headroom > remaining {
							headroom = remaining
						}
					}
					charge := tx.Model(&UserSubscription{}).
						Where("id = ? AND reset_epoch = ? AND status = ? AND end_time > ?",
							subscription.Id, candidate.PeriodEpoch, "active", now).
						Where("(amount_total <= ? OR amount_used <= amount_total - ?)", 0, headroom).
						Updates(map[string]interface{}{
							"amount_used": gorm.Expr("amount_used + ?", headroom),
							"updated_at":  common.GetTimestamp(),
						})
					if charge.Error != nil {
						return charge.Error
					}
					if charge.RowsAffected != 1 {
						return fmt.Errorf("%w: subscription=%d", ErrSubscriptionReservationConflict, subscription.Id)
					}
					subscription.AmountUsed += headroom
					if subscription.AmountTotal > 0 && headroom > 0 {
						boundedSubCharged += headroom
					}
					allocationIndex, ok := allocationIndexBySubscriptionID[subscription.Id]
					if !ok {
						reservation.Allocations = append(reservation.Allocations, BillingReservationAllocation{
							ReservationId:  reservation.Id,
							Sequence:       sequence + 1,
							SubscriptionId: subscription.Id,
							PeriodEpoch:    candidate.PeriodEpoch,
						})
						allocationIndex = len(reservation.Allocations) - 1
						allocationIndexBySubscriptionID[subscription.Id] = allocationIndex
					}
					allocation := &reservation.Allocations[allocationIndex]
					allocation.SettledAmount += headroom
					allocation.AppliedDelta += headroom
					subscriptionSettled += headroom
					remaining -= headroom
				}
				return nil
			}

			switch reservation.BillingPreference {
			case "wallet_only":
				if err := chargeWallet(); err != nil {
					return err
				}
			case "wallet_first":
				if err := chargeWallet(); err != nil {
					return err
				}
				if err := chargeSubscriptions(); err != nil {
					return err
				}
			case "subscription_only":
				if err := chargeSubscriptions(); err != nil {
					return err
				}
			default:
				if err := chargeSubscriptions(); err != nil {
					return err
				}
				if err := chargeWallet(); err != nil {
					return err
				}
			}
			if boundedSubCharged > 0 {
				recordSubscriptionDebitWatermarkBestEffortWithDB(tx, reservation.UserId, boundedSubCharged)
			}
			shortfall = remaining
		}

		sort.SliceStable(reservation.Allocations, func(i, j int) bool {
			if reservation.Allocations[i].Sequence != reservation.Allocations[j].Sequence {
				return reservation.Allocations[i].Sequence < reservation.Allocations[j].Sequence
			}
			return reservation.Allocations[i].SubscriptionId < reservation.Allocations[j].SubscriptionId
		})
		for index := range reservation.Allocations {
			allocation := &reservation.Allocations[index]
			if allocation.Id == 0 {
				if err := tx.Create(allocation).Error; err != nil {
					return err
				}
				continue
			}
			if err := tx.Model(&BillingReservationAllocation{}).
				Where("id = ?", allocation.Id).
				Updates(map[string]interface{}{
					"settled_amount":  allocation.SettledAmount,
					"applied_delta":   allocation.AppliedDelta,
					"absorbed_amount": allocation.AbsorbedAmount,
					"absorbed_reason": allocation.AbsorbedReason,
					"updated_at":      common.GetTimestamp(),
				}).Error; err != nil {
				return err
			}
		}

		terminalAt := common.GetTimestamp()
		fundingSource := billingFundingSource(subscriptionSettled, walletSettled)
		if subscriptionSettled == 0 && walletSettled == 0 {
			fundingSource = reservation.FundingSource
		}
		update := tx.Model(&BillingReservation{}).
			Where("id = ? AND state = ? AND version = ?",
				reservation.Id, BillingReservationStateReserved, reservation.Version).
			Updates(map[string]interface{}{
				"state":                BillingReservationStateSettled,
				"funding_source":       fundingSource,
				"actual_amount":        finalAmount,
				"subscription_settled": subscriptionSettled,
				"wallet_settled":       walletSettled,
				"shortfall_amount":     shortfall,
				"version":              gorm.Expr("version + 1"),
				"terminal_at":          terminalAt,
				"updated_at":           terminalAt,
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("%w: settlement fence lost request=%s", ErrBillingReservationConflict, requestId)
		}
		reservation.State = BillingReservationStateSettled
		reservation.FundingSource = fundingSource
		reservation.ActualAmount = finalAmount
		reservation.SubscriptionSettled = subscriptionSettled
		reservation.WalletSettled = walletSettled
		reservation.ShortfallAmount = shortfall
		reservation.Version++
		reservation.TerminalAt = terminalAt
		settledReservation = reservation
		return nil
	}()
	if err != nil {
		return nil, false, err
	}
	return settledReservation, walletChanged, nil
}

// RefundBillingReservation releases an un-settled reservation exactly once.
// A period reset absorbs the old subscription reservation without touching the
// new period, while the persistent state transition prevents double wallet
// credit across retries or process restarts.
func RefundBillingReservation(requestId string) (*BillingReservation, error) {
	var refundedReservation *BillingReservation
	var walletChanged bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var refundErr error
		refundedReservation, walletChanged, refundErr = RefundBillingReservationWithDB(tx, requestId)
		return refundErr
	})
	if err != nil {
		return nil, err
	}
	if walletChanged && refundedReservation != nil {
		_ = InvalidateUserCache(refundedReservation.UserId)
		ResetWalletQuotaAlertIfRecovered(refundedReservation.UserId, WalletMarketDomestic)
	}
	if refundedReservation != nil && refundedReservation.SubscriptionReserved > 0 {
		ResetUserSubscriptionQuotaAlertsIfRecovered(refundedReservation.UserId)
	}
	return refundedReservation, nil
}

// RefundBillingReservationWithDB refunds through the caller's transaction and
// reports whether the wallet cache must be invalidated after commit.
func RefundBillingReservationWithDB(tx *gorm.DB, requestId string) (*BillingReservation, bool, error) {
	if tx == nil {
		return nil, false, errors.New("database transaction is nil")
	}
	requestId = strings.TrimSpace(requestId)
	if requestId == "" {
		return nil, false, errors.New("requestId is empty")
	}

	var refundedReservation *BillingReservation
	walletChanged := false
	err := func() error {
		reservation, _, err := lockBillingReservationForTerminal(tx, requestId)
		if err != nil {
			return err
		}
		if err := loadBillingReservationAllocations(tx, reservation); err != nil {
			return err
		}
		switch reservation.State {
		case BillingReservationStateRefunded:
			refundedReservation = reservation
			return nil
		case BillingReservationStateSettled:
			return fmt.Errorf(
				"%w: request=%s already settled",
				ErrBillingReservationConflict,
				requestId,
			)
		case BillingReservationStateReserved:
			// continue
		default:
			return fmt.Errorf("%w: invalid state=%s", ErrBillingReservationConflict, reservation.State)
		}

		var snapshot []BillingSubscriptionCandidate
		if err := common.UnmarshalJsonStr(reservation.CandidateSnapshotJSON, &snapshot); err != nil {
			return err
		}
		now := getDBTimestampTx(tx)
		subscriptions, err := lockBillingReservationSubscriptions(tx, snapshot, reservation.Allocations)
		if err != nil {
			return err
		}
		subscriptionByID := make(map[int]*UserSubscription, len(subscriptions))
		for index := range subscriptions {
			subscriptionByID[subscriptions[index].Id] = &subscriptions[index]
		}

		if reservation.WalletSettled > 0 {
			if err := increaseUserQuotaWithDB(tx, reservation.UserId, reservation.WalletSettled); err != nil {
				return err
			}
			walletChanged = true
		}
		var creditEntries []subCreditWatermarkEntry
		for index := len(reservation.Allocations) - 1; index >= 0; index-- {
			allocation := &reservation.Allocations[index]
			release := allocation.SettledAmount
			if release <= 0 {
				continue
			}
			subscription := subscriptionByID[allocation.SubscriptionId]
			if subscription == nil {
				return fmt.Errorf("%w: missing subscription=%d", ErrBillingReservationConflict, allocation.SubscriptionId)
			}
			allocation.SettledAmount = 0
			if subscription.ResetEpoch != allocation.PeriodEpoch {
				allocation.AbsorbedAmount += release
				allocation.AbsorbedReason = "period_reset"
			} else {
				refund := tx.Model(&UserSubscription{}).
					Where("id = ? AND reset_epoch = ? AND amount_used >= ?",
						subscription.Id, allocation.PeriodEpoch, release).
					Updates(map[string]interface{}{
						"amount_used": gorm.Expr("amount_used - ?", release),
						"updated_at":  common.GetTimestamp(),
					})
				if refund.Error != nil {
					return refund.Error
				}
				if refund.RowsAffected != 1 {
					return fmt.Errorf(
						"%w: subscription=%d refund=%d",
						ErrSubscriptionReservationConflict,
						subscription.Id,
						release,
					)
				}
				subscription.AmountUsed -= release
				allocation.AppliedDelta -= release
				creditEntries = append(creditEntries, makeSubCreditWatermarkEntry(*subscription, subscription.AmountUsed, release, now))
			}
			if err := tx.Model(&BillingReservationAllocation{}).
				Where("id = ?", allocation.Id).
				Updates(map[string]interface{}{
					"settled_amount":  allocation.SettledAmount,
					"applied_delta":   allocation.AppliedDelta,
					"absorbed_amount": allocation.AbsorbedAmount,
					"absorbed_reason": allocation.AbsorbedReason,
					"updated_at":      common.GetTimestamp(),
				}).Error; err != nil {
				return err
			}
		}
		if len(creditEntries) > 0 {
			recordSubscriptionCreditDeltaBestEffortWithDB(tx, reservation.UserId, creditEntries...)
		}

		terminalAt := common.GetTimestamp()
		update := tx.Model(&BillingReservation{}).
			Where("id = ? AND state = ? AND version = ?",
				reservation.Id, BillingReservationStateReserved, reservation.Version).
			Updates(map[string]interface{}{
				"state":                BillingReservationStateRefunded,
				"actual_amount":        0,
				"subscription_settled": 0,
				"wallet_settled":       0,
				"shortfall_amount":     0,
				"version":              gorm.Expr("version + 1"),
				"terminal_at":          terminalAt,
				"updated_at":           terminalAt,
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return fmt.Errorf("%w: refund fence lost request=%s", ErrBillingReservationConflict, requestId)
		}
		reservation.State = BillingReservationStateRefunded
		reservation.ActualAmount = 0
		reservation.SubscriptionSettled = 0
		reservation.WalletSettled = 0
		reservation.ShortfallAmount = 0
		reservation.Version++
		reservation.TerminalAt = terminalAt
		refundedReservation = reservation
		return nil
	}()
	if err != nil {
		return nil, false, err
	}
	return refundedReservation, walletChanged, nil
}

func GetBillingReservation(requestId string) (*BillingReservation, error) {
	requestId = strings.TrimSpace(requestId)
	if requestId == "" {
		return nil, errors.New("requestId is empty")
	}
	var reservation BillingReservation
	if err := DB.Where("request_id = ?", requestId).First(&reservation).Error; err != nil {
		return nil, err
	}
	if err := loadBillingReservationAllocations(DB, &reservation); err != nil {
		return nil, err
	}
	return &reservation, nil
}

func loadBillingReservationAllocations(tx *gorm.DB, reservation *BillingReservation) error {
	if tx == nil || reservation == nil {
		return errors.New("invalid billing reservation allocation query")
	}
	return tx.Where("reservation_id = ?", reservation.Id).
		Order("sequence ASC, id ASC").
		Find(&reservation.Allocations).Error
}

func lockBillingReservationForTerminal(tx *gorm.DB, requestId string) (*BillingReservation, *User, error) {
	if tx == nil {
		return nil, nil, errors.New("database transaction is nil")
	}
	var lookup BillingReservation
	if err := tx.Select("id", "user_id").
		Where("request_id = ?", requestId).
		First(&lookup).Error; err != nil {
		return nil, nil, err
	}
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "quota").
		Where("id = ?", lookup.UserId).
		First(&user).Error; err != nil {
		return nil, nil, err
	}
	var reservation BillingReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", lookup.Id).
		First(&reservation).Error; err != nil {
		return nil, nil, err
	}
	if reservation.UserId != user.Id {
		return nil, nil, fmt.Errorf("%w: reservation owner changed request=%s", ErrBillingReservationConflict, requestId)
	}
	return &reservation, &user, nil
}

func lockBillingReservationSubscriptions(
	tx *gorm.DB,
	snapshot []BillingSubscriptionCandidate,
	allocations []BillingReservationAllocation,
) ([]UserSubscription, error) {
	ids := make(map[int]struct{}, len(snapshot)+len(allocations))
	for _, candidate := range snapshot {
		if candidate.SubscriptionId > 0 {
			ids[candidate.SubscriptionId] = struct{}{}
		}
	}
	for _, allocation := range allocations {
		if allocation.SubscriptionId > 0 {
			ids[allocation.SubscriptionId] = struct{}{}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	orderedIDs := make([]int, 0, len(ids))
	for id := range ids {
		orderedIDs = append(orderedIDs, id)
	}
	sort.Ints(orderedIDs)
	var subscriptions []UserSubscription
	if err := forUpdateTx(tx).
		Where("id IN ?", orderedIDs).
		Order("id ASC").
		Find(&subscriptions).Error; err != nil {
		return nil, err
	}
	return subscriptions, nil
}

func increaseUserQuotaWithDB(tx *gorm.DB, userId int, amount int64) error {
	if amount <= 0 {
		return nil
	}
	return tx.Model(&User{}).
		Where("id = ?", userId).
		Update("quota", gorm.Expr("quota + ?", amount)).Error
}

func decreaseUserQuotaWithDB(tx *gorm.DB, userId int, amount int64) error {
	if amount <= 0 {
		return nil
	}
	result := tx.Model(&User{}).
		Where("id = ? AND quota >= ?", userId, amount).
		Update("quota", gorm.Expr("quota - ?", amount))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInsufficientWalletQuota
	}
	return nil
}

func decreaseUserQuotaUnboundedWithDB(tx *gorm.DB, userId int, amount int64) error {
	if amount <= 0 {
		return nil
	}
	return tx.Model(&User{}).
		Where("id = ?", userId).
		Update("quota", gorm.Expr("quota - ?", amount)).Error
}

func billingFundingSource(subscriptionAmount, walletAmount int64) string {
	switch {
	case subscriptionAmount > 0 && walletAmount > 0:
		return "composite"
	case subscriptionAmount > 0:
		return "subscription"
	default:
		return "wallet"
	}
}

func CountOpenBillingReservations() (int64, error) {
	var count int64
	err := DB.Model(&BillingReservation{}).
		Where("state = ?", BillingReservationStateReserved).
		Count(&count).Error
	return count, err
}

// CleanupBillingReservations removes only old terminal ledgers and their
// allocation rows. Open reservations are never eligible because they are the
// recovery and rollback drain truth.
func CleanupBillingReservations(olderThanSeconds int64) (int64, error) {
	if olderThanSeconds <= 0 {
		olderThanSeconds = 30 * 24 * 3600
	}
	cutoff := GetDBTimestamp() - olderThanSeconds
	var deleted int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reservations []BillingReservation
		reservationQuery := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id").
			Where("state IN ? AND updated_at < ?",
				[]string{BillingReservationStateSettled, BillingReservationStateRefunded},
				cutoff,
			)
		if tx.Migrator().HasTable(&OnlineTaskBillingLedger{}) {
			pendingUsageLogs := tx.Model(&OnlineTaskBillingLedger{}).
				Select("billing_reservation_request_id").
				Where("state = ?", OnlineTaskBillingStateSettled).
				Where("billing_reservation_request_id <> ?", "").
				Where("usage_log_state IN ?", []string{
					OnlineTaskUsageLogStatePending,
					OnlineTaskUsageLogStateEmitting,
				})
			reservationQuery = reservationQuery.Where("request_id NOT IN (?)", pendingUsageLogs)
		}
		if err := reservationQuery.Find(&reservations).Error; err != nil {
			return err
		}
		if len(reservations) == 0 {
			return nil
		}
		ids := make([]int64, 0, len(reservations))
		for _, reservation := range reservations {
			ids = append(ids, reservation.Id)
		}
		if err := tx.Where("reservation_id IN ?", ids).
			Delete(&BillingReservationAllocation{}).Error; err != nil {
			return err
		}
		result := tx.Where("id IN ? AND state IN ? AND updated_at < ?",
			ids,
			[]string{BillingReservationStateSettled, BillingReservationStateRefunded},
			cutoff,
		).Delete(&BillingReservation{})
		if result.Error != nil {
			return result.Error
		}
		deleted = result.RowsAffected
		return nil
	})
	return deleted, err
}
