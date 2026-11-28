/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

package controller

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

type subscriptionPurchaseQuote struct {
	IsRenewal                bool
	RenewalSubscriptionId    int
	RenewalBaseEndTime       int64
	PriceAmount              float64
	AppliedDiscount          float64
	BillingCycle             string
	DurationMultiplier       int
	NewUserDiscountApplied   bool
	NewUserDiscountExpiresAt int64
}

type newUserSubscriptionDiscountState struct {
	Available    bool
	Discount     float64
	RegisteredAt int64
	ExpiresAt    int64
}

func evaluateNewUserSubscriptionDiscount(userId int) (newUserSubscriptionDiscountState, error) {
	setting := operation_setting.GetSubscriptionNewUserDiscountSetting().Normalized()
	state := newUserSubscriptionDiscountState{Discount: setting.Discount}
	if !setting.Enabled {
		return state, nil
	}
	if userId <= 0 {
		// Anonymous visitor (e.g. homepage plan preview): treat as a
		// prospective new user so the public /subscription/plans payload
		// surfaces the new-user discount tag. Real purchase re-evaluates
		// with the logged-in id, so this only affects display, not billing.
		state.Available = true
		return state, nil
	}
	registeredAt, err := model.GetUserAnalyticsRegisteredAt(userId)
	if err != nil {
		return state, err
	}
	if registeredAt <= 0 {
		return state, nil
	}
	state.RegisteredAt = registeredAt
	state.ExpiresAt = registeredAt + setting.WindowSeconds()
	if common.GetTimestamp() > state.ExpiresAt {
		return state, nil
	}
	subscriptionRecordCount, err := model.CountUserSubscriptionsByUser(userId)
	if err != nil {
		return state, err
	}
	if subscriptionRecordCount > 0 {
		return state, nil
	}
	successCount, err := model.CountSuccessfulSubscriptionOrdersByUser(userId)
	if err != nil {
		return state, err
	}
	state.Available = successCount == 0
	return state, nil
}

func buildSubscriptionPurchaseQuote(userId int, plan *model.SubscriptionPlan, billingCycle string, renewalSubscriptionId ...int) (*subscriptionPurchaseQuote, error) {
	if userId <= 0 || plan == nil || plan.Id <= 0 {
		return nil, errors.New("invalid subscription purchase quote args")
	}
	cycle := model.NormalizeSubscriptionBillingCycle(billingCycle)
	durationMultiplier := 1
	appliedDiscount := 1.0
	priceAmount := model.RoundSubscriptionMoney(plan.PriceAmount)
	if cycle == model.SubscriptionBillingCycleQuarterly {
		durationMultiplier = model.SubscriptionQuarterlyDurationMultiplier
		appliedDiscount = plan.NormalizedQuarterlyDiscount()
		priceAmount = model.CalculateSubscriptionQuarterlyPrice(plan)
	}
	var renewalSub *model.UserSubscription
	var err error
	if len(renewalSubscriptionId) > 0 && renewalSubscriptionId[0] > 0 {
		renewalSub, err = model.GetRenewableUserSubscriptionOfPlan(userId, plan.Id, renewalSubscriptionId[0])
	} else {
		renewalSub, err = model.GetActiveUserSubscriptionOfPlan(userId, plan.Id)
	}
	if err != nil {
		return nil, err
	}
	if renewalSub != nil {
		if cycle == model.SubscriptionBillingCycleMonthly {
			appliedDiscount = plan.NormalizedRenewalDiscount()
			priceAmount = model.CalculateSubscriptionRenewalPrice(plan)
		}
		return &subscriptionPurchaseQuote{
			IsRenewal:             true,
			RenewalSubscriptionId: renewalSub.Id,
			RenewalBaseEndTime:    renewalSub.EndTime,
			PriceAmount:           priceAmount,
			AppliedDiscount:       appliedDiscount,
			BillingCycle:          cycle,
			DurationMultiplier:    durationMultiplier,
		}, nil
	}
	if plan.MaxPurchasePerUser > 0 {
		count, err := model.CountActiveUserSubscriptionsByPlan(userId, plan.Id)
		if err != nil {
			return nil, err
		}
		if count >= int64(plan.MaxPurchasePerUser) {
			return nil, errors.New("已达到该套餐购买上限")
		}
	}
	newUserDiscount, err := evaluateNewUserSubscriptionDiscount(userId)
	if err != nil {
		return nil, err
	}
	newUserDiscountApplied := false
	if newUserDiscount.Available {
		appliedDiscount = appliedDiscount * newUserDiscount.Discount
		priceAmount = model.RoundSubscriptionMoney(priceAmount * newUserDiscount.Discount)
		newUserDiscountApplied = true
	}
	return &subscriptionPurchaseQuote{
		PriceAmount:              priceAmount,
		AppliedDiscount:          appliedDiscount,
		BillingCycle:             cycle,
		DurationMultiplier:       durationMultiplier,
		NewUserDiscountApplied:   newUserDiscountApplied,
		NewUserDiscountExpiresAt: newUserDiscount.ExpiresAt,
	}, nil
}

func subscriptionQuoteRequiresDynamicPricing(plan *model.SubscriptionPlan, quote *subscriptionPurchaseQuote) bool {
	if plan == nil || quote == nil {
		return false
	}
	return quote.DurationMultiplier != 1 || model.RoundSubscriptionMoney(quote.PriceAmount) != model.RoundSubscriptionMoney(plan.PriceAmount)
}
