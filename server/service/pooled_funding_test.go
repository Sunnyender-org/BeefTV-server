package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestPooledFundingRefundRetriesTransientFailure(t *testing.T) {
	mcSetup(t)
	uid := mcCreateUser(t, 0)
	planID := mcCreateDailyPlan(t, 100)
	subscriptionID := mcCreateActiveSub(t, uid, planID, 100, 90, time.Now().Unix()+3600)

	reservation, err := model.ReserveBillingReservation(model.BillingReservationRequest{
		RequestId:    "pooled-refund-retry",
		UserId:       uid,
		ModelName:    "test-model",
		Preference:   "subscription_only",
		ConsumeOrder: "expires_first",
		Amount:       5,
	})
	require.NoError(t, err)
	require.EqualValues(t, 95, mcSub(t, subscriptionID).AmountUsed)

	attempts := 0
	funding := &PooledFunding{
		requestId:   reservation.RequestId,
		userId:      uid,
		reservation: reservation,
		refundReservation: func(requestID string) (*model.BillingReservation, error) {
			attempts++
			if attempts < 3 {
				return nil, errors.New("transient refund failure")
			}
			return model.RefundBillingReservation(requestID)
		},
	}

	require.NoError(t, funding.Refund())
	require.Equal(t, 3, attempts)
	require.Equal(t, model.BillingReservationStateRefunded, funding.reservation.State)
	require.EqualValues(t, 90, mcSub(t, subscriptionID).AmountUsed)
}

func TestHasSubscriptionBillingAttributionAcceptsPooledMultiMembership(t *testing.T) {
	info := &relaycommon.RelayInfo{
		SubscriptionId: 0,
		SubscriptionAllocations: []relaycommon.BillingSubscriptionAllocation{
			{SubscriptionId: 101, SettledAmount: 10},
			{SubscriptionId: 102, SettledAmount: 5},
		},
	}
	require.True(t, hasSubscriptionBillingAttribution(info))
	require.False(t, hasSubscriptionBillingAttribution(&relaycommon.RelayInfo{}))
	require.False(t, hasSubscriptionBillingAttribution(nil))
}
