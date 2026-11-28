package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// PooledFunding is the service adapter for the durable request-level billing
// reservation. Unlike CompositeFunding, every wallet/subscription mutation is
// fenced by persistent request state and can span multiple memberships.
type PooledFunding struct {
	requestId    string
	userId       int
	modelName    string
	groupName    string
	preference   string
	consumeOrder string

	reservation *model.BillingReservation

	subPreConsumed       int64
	walletPreConsumed    int64
	subDeltaApplied      int64
	walletDeltaApplied   int64
	shortfall            int64
	subscriptionTotal    int64
	subscriptionUsed     int64
	walletRemaining      int
	allocationBreakdown  []relaycommon.BillingSubscriptionAllocation
	singleSubscriptionId int
	alertAnchorSubId     int

	refundReservation func(string) (*model.BillingReservation, error)
}

func (p *PooledFunding) Source() string {
	if p.reservation != nil && p.reservation.FundingSource != "" {
		return p.reservation.FundingSource
	}
	return BillingSourceComposite
}

func (p *PooledFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	reservation, err := model.ReserveBillingReservation(model.BillingReservationRequest{
		RequestId:    p.requestId,
		UserId:       p.userId,
		ModelName:    p.modelName,
		GroupName:    p.groupName,
		Preference:   p.preference,
		ConsumeOrder: p.consumeOrder,
		Amount:       int64(amount),
	})
	if err != nil {
		return err
	}
	p.reservation = reservation
	p.syncFromReservation()
	p.refreshBalances()
	return nil
}

func (p *PooledFunding) Settle(delta int) error {
	if p.reservation == nil {
		return fmt.Errorf("billing pool reservation missing for request %s", p.requestId)
	}
	finalAmount := p.reservation.ReservedAmount + int64(delta)
	if finalAmount < 0 {
		finalAmount = 0
	}
	reservation, err := model.SettleBillingReservation(p.requestId, finalAmount)
	if err != nil {
		return err
	}
	p.reservation = reservation
	p.syncFromReservation()
	p.refreshBalances()
	if p.shortfall > 0 {
		common.SysLog(fmt.Sprintf(
			"billing.pool.overrun_absorbed userId=%d model=%q group=%q request_id=%q actual=%d subscription=%d wallet=%d shortfall=%d",
			p.userId,
			p.modelName,
			p.groupName,
			p.requestId,
			reservation.ActualAmount,
			reservation.SubscriptionSettled,
			reservation.WalletSettled,
			reservation.ShortfallAmount,
		))
	}
	return nil
}

func (p *PooledFunding) Refund() error {
	if p.reservation == nil {
		return nil
	}
	refundReservation := p.refundReservation
	if refundReservation == nil {
		refundReservation = model.RefundBillingReservation
	}
	var reservation *model.BillingReservation
	err := refundWithRetry(func() error {
		var refundErr error
		reservation, refundErr = refundReservation(p.requestId)
		return refundErr
	})
	if err != nil {
		common.SysError(fmt.Sprintf(
			"billing.pool.refund_failed userId=%d request_id=%q reserved=%d err=%v",
			p.userId,
			p.requestId,
			p.reservation.ReservedAmount,
			err,
		))
		return err
	}
	p.reservation = reservation
	p.syncFromReservation()
	p.refreshBalances()
	return nil
}

func (p *PooledFunding) syncFromReservation() {
	if p.reservation == nil {
		return
	}
	p.subPreConsumed = p.reservation.SubscriptionReserved
	p.walletPreConsumed = p.reservation.WalletReserved
	p.subDeltaApplied = p.reservation.SubscriptionSettled - p.reservation.SubscriptionReserved
	p.walletDeltaApplied = p.reservation.WalletSettled - p.reservation.WalletReserved
	p.shortfall = p.reservation.ShortfallAmount
	p.singleSubscriptionId = 0
	p.allocationBreakdown = make([]relaycommon.BillingSubscriptionAllocation, 0, len(p.reservation.Allocations))
	for _, allocation := range p.reservation.Allocations {
		p.allocationBreakdown = append(p.allocationBreakdown, relaycommon.BillingSubscriptionAllocation{
			SubscriptionId: allocation.SubscriptionId,
			PeriodEpoch:    allocation.PeriodEpoch,
			PreConsumed:    allocation.ReservedAmount,
			SettledAmount:  allocation.SettledAmount,
			AppliedDelta:   allocation.AppliedDelta,
			AbsorbedAmount: allocation.AbsorbedAmount,
			AbsorbedReason: allocation.AbsorbedReason,
		})
	}
	if len(p.allocationBreakdown) == 1 {
		p.singleSubscriptionId = p.allocationBreakdown[0].SubscriptionId
	}
}

func (p *PooledFunding) refreshBalances() {
	p.subscriptionTotal = 0
	p.subscriptionUsed = 0
	p.alertAnchorSubId = 0
	if summaries, err := model.GetAllActiveUserSubscriptions(p.userId); err == nil {
		for _, summary := range summaries {
			if summary.Subscription == nil {
				continue
			}
			if summary.Subscription.AmountTotal <= 0 {
				p.subscriptionTotal = 0
				p.subscriptionUsed = 0
				p.alertAnchorSubId = 0
				break
			}
			p.subscriptionTotal += summary.Subscription.AmountTotal
			p.subscriptionUsed += summary.Subscription.AmountUsed
			if summary.Subscription.Id > p.alertAnchorSubId {
				p.alertAnchorSubId = summary.Subscription.Id
			}
		}
	}
	if quota, err := model.GetUserQuota(p.userId, false); err == nil {
		p.walletRemaining = quota
	}
}
