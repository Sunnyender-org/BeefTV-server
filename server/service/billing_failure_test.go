package service

import (
	"errors"
	"github.com/QuantumNous/new-api/dto"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type failureBillingSettler struct {
	preConsumed int
	settled     []int
	refunded    int
	settleErr   error
	isSettled   bool
	isRefunded  bool
}

func (s *failureBillingSettler) Settle(quota int) error {
	s.settled = append(s.settled, quota)
	return s.settleErr
}

func (s *failureBillingSettler) Refund(_ *gin.Context) { s.refunded++ }
func (s *failureBillingSettler) NeedsRefund() bool     { return true }
func (s *failureBillingSettler) IsSettled() bool       { return s.isSettled }
func (s *failureBillingSettler) IsRefunded() bool      { return s.isRefunded }
func (s *failureBillingSettler) GetPreConsumedQuota() int {
	return s.preConsumed
}

type failureBillingRecorder struct {
	quotas   []int
	observed []*dto.Usage
}

func (r *failureBillingRecorder) RecordEstimatedSettlement(_ *gin.Context, _ *relaycommon.RelayInfo, quota int) {
	r.quotas = append(r.quotas, quota)
}

func newFailedBillingTestContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(nil)
	return ctx
}

func TestFinalizeFailedRelayBillingPreservesOrdinaryRefundPolicy(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 10}
	info := &relaycommon.RelayInfo{Billing: settler}
	recorder := &failureBillingRecorder{}

	require.False(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Empty(t, settler.settled)
	require.Empty(t, recorder.quotas)
}

func TestFinalizeFailedRelayBillingPreservesPreSemanticRefundPolicy(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 10}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.EnableUpstreamDrainAfterClientDisconnect()
	recorder := &failureBillingRecorder{}

	require.False(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Empty(t, settler.settled)
	require.Empty(t, recorder.quotas)
}

func TestFinalizeFailedRelayBillingCommitsEstimateAfterSemanticOutput(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 10}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.PriceData.QuotaToPreConsume = 25
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{25}, settler.settled)
	require.Equal(t, []int{25}, recorder.quotas)

	// Cleanup paths may race, but the billing projection and log are single-shot.
	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{25}, settler.settled)
	require.Equal(t, []int{25}, recorder.quotas)
}

func TestFinalizeFailedRelayBillingChargesTrustedRequestEstimate(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 0}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.PriceData.QuotaToPreConsume = 31
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{31}, settler.settled)
	require.Equal(t, []int{31}, recorder.quotas)
}

func TestFinalizeFailedRelayBillingDoesNotProjectEstimateAfterExactSettlement(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 10, isSettled: true}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.PriceData.QuotaToPreConsume = 31
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Empty(t, settler.settled)
	require.Empty(t, recorder.quotas)
}

func TestFinalizeFailedRelayBillingDoesNotSettleAfterReceiptReplayRefund(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 10, isRefunded: true}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.EnableUpstreamDrainImmediately()
	info.MarkUpstreamSemanticOutput()
	info.MarkBillingDeferredUntilTerminalUsage()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Empty(t, settler.settled)
	require.Empty(t, recorder.quotas)
}

func TestFinalizeFailedRelayBillingDefersInterruptedToolTurn(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 23}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.PriceData.QuotaToPreConsume = 31
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	info.MarkBillingDeferredUntilTerminalUsage()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{0}, settler.settled)
	require.Empty(t, recorder.quotas)
}

func TestFinalizeFailedRelayBillingDoesNotRefundOnSettlementError(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 19, settleErr: errors.New("settle failed")}
	info := &relaycommon.RelayInfo{Billing: settler}
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	recorder := &failureBillingRecorder{}

	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{19}, settler.settled)
	require.Empty(t, recorder.quotas)
	require.Zero(t, settler.refunded)
}

func (r *failureBillingRecorder) RecordObservedSettlement(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	r.observed = append(r.observed, usage)
	_ = info.Billing.Settle(usage.PromptTokens + usage.CompletionTokens)
}
func TestFailedRelayPrefersObservedCompactionUsage(t *testing.T) {
	ctx := newFailedBillingTestContext()
	settler := &failureBillingSettler{preConsumed: 9000}
	info := &relaycommon.RelayInfo{Billing: settler, FailedUsage: &dto.Usage{PromptTokens: 100, CompletionTokens: 9}}
	info.EnableUpstreamDrainAfterClientDisconnect()
	info.MarkUpstreamSemanticOutput()
	recorder := &failureBillingRecorder{}
	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Equal(t, []int{109}, settler.settled)
	require.Len(t, recorder.observed, 1)
	require.Empty(t, recorder.quotas)
	require.True(t, finalizeFailedRelayBilling(ctx, info, recorder))
	require.Len(t, settler.settled, 1)
}
