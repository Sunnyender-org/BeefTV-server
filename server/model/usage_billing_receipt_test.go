package model

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaimUsageBillingReceiptAppliesOnce(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	receipt := UsageBillingReceipt{
		Provider:    "cursor-sdk",
		ReceiptId:   "cursor-sdk:receipt-one",
		Fingerprint: "fingerprint-one",
		RequestId:   "request-one",
		UserId:      42,
		TokenId:     7,
		ChannelId:   253,
		ModelName:   "claude-fable-5",
		Quota:       1234,
	}

	first, err := ClaimUsageBillingReceipt(receipt)
	require.NoError(t, err)
	require.True(t, first.Applied)

	duplicate := receipt
	duplicate.RequestId = "request-two"
	second, err := ClaimUsageBillingReceipt(duplicate)
	require.NoError(t, err)
	require.False(t, second.Applied)
	require.Equal(t, first.Receipt.Id, second.Receipt.Id)

	var count int64
	require.NoError(t, db.Model(&UsageBillingReceipt{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestClaimUsageBillingReceiptRejectsFingerprintConflict(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	receipt := UsageBillingReceipt{
		Provider:    "cursor-sdk",
		ReceiptId:   "cursor-sdk:receipt-conflict",
		Fingerprint: "fingerprint-one",
		UserId:      42,
	}
	_, err := ClaimUsageBillingReceipt(receipt)
	require.NoError(t, err)
	receipt.Fingerprint = "fingerprint-two"
	_, err = ClaimUsageBillingReceipt(receipt)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrUsageBillingReceiptConflict))
}

func TestClaimUsageBillingReceiptConcurrentSingleWinner(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	const workers = 8
	results := make(chan bool, workers)
	errorsByWorker := make(chan error, workers)
	var wait sync.WaitGroup
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			claim, err := ClaimUsageBillingReceipt(UsageBillingReceipt{
				Provider:    "cursor-sdk",
				ReceiptId:   "cursor-sdk:receipt-concurrent",
				Fingerprint: "fingerprint-concurrent",
				UserId:      42,
			})
			if err != nil {
				errorsByWorker <- err
				return
			}
			results <- claim.Applied
		}()
	}
	wait.Wait()
	close(results)
	close(errorsByWorker)
	for err := range errorsByWorker {
		require.NoError(t, err)
	}
	winners := 0
	for applied := range results {
		if applied {
			winners++
		}
	}
	require.Equal(t, 1, winners)
	var count int64
	require.NoError(t, db.Model(&UsageBillingReceipt{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAdvanceUsageBillingReceiptReconcilesProvisionalToFinal(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	provisional := UsageBillingReceipt{
		Provider: "cursor-sdk", ReceiptId: "cursor-sdk:run-reconcile",
		Fingerprint: "estimate", UserId: 42, TokenId: 7,
		ModelName: "claude-sonnet-4-6", Quota: 5,
		State: UsageBillingReceiptStateProvisional,
	}
	first, err := AdvanceUsageBillingReceipt(provisional)
	require.NoError(t, err)
	require.True(t, first.Applied)
	require.True(t, first.Created)
	require.EqualValues(t, 5, first.Delta)

	final := provisional
	final.Fingerprint = "authoritative"
	final.Quota = 23
	final.State = UsageBillingReceiptStateFinal
	second, err := AdvanceUsageBillingReceipt(final)
	require.NoError(t, err)
	require.True(t, second.Applied)
	require.False(t, second.Created)
	require.EqualValues(t, 18, second.Delta)

	replay, err := AdvanceUsageBillingReceipt(final)
	require.NoError(t, err)
	require.False(t, replay.Applied)
	require.Zero(t, replay.Delta)
}

func TestAdvanceUsageBillingReceiptKeepsProvisionalFloor(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	provisional := UsageBillingReceipt{
		Provider: "cursor-sdk", ReceiptId: "cursor-sdk:run-floor",
		Fingerprint: "estimate", UserId: 42, TokenId: 7,
		ModelName: "claude-sonnet-4-6", Quota: 20,
		State: UsageBillingReceiptStateProvisional,
	}
	_, err := AdvanceUsageBillingReceipt(provisional)
	require.NoError(t, err)
	final := provisional
	final.Fingerprint = "authoritative-lower"
	final.Quota = 8
	final.State = UsageBillingReceiptStateFinal
	claim, err := AdvanceUsageBillingReceipt(final)
	require.NoError(t, err)
	require.True(t, claim.Applied)
	require.True(t, claim.FloorApplied)
	require.Zero(t, claim.Delta)
	require.EqualValues(t, 20, claim.Receipt.Quota)
}

func TestAdvanceUsageBillingReceiptMultipleToolRoundsKeepFirstEstimate(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	first := UsageBillingReceipt{
		Provider: "cursor-sdk", ReceiptId: "cursor-sdk:multi-tool-round",
		Fingerprint: "estimate-one", UserId: 42, TokenId: 7,
		ModelName: "claude-sonnet-4-6", Quota: 5,
		State: UsageBillingReceiptStateProvisional,
	}
	claim, err := AdvanceUsageBillingReceipt(first)
	require.NoError(t, err)
	require.True(t, claim.Applied)

	second := first
	second.Fingerprint = "estimate-two"
	second.Quota = 9
	claim, err = AdvanceUsageBillingReceipt(second)
	require.NoError(t, err)
	require.False(t, claim.Applied)
	require.EqualValues(t, 5, claim.Receipt.Quota)
}

func TestAdvanceUsageBillingReceiptRejectsIdentityChange(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	receipt := UsageBillingReceipt{
		Provider: "cursor-sdk", ReceiptId: "cursor-sdk:identity",
		Fingerprint: "estimate", UserId: 42, TokenId: 7,
		ModelName: "claude-sonnet-4-6", Quota: 5,
		State: UsageBillingReceiptStateProvisional,
	}
	_, err := AdvanceUsageBillingReceipt(receipt)
	require.NoError(t, err)
	receipt.State = UsageBillingReceiptStateFinal
	receipt.Fingerprint = "authoritative"
	receipt.UserId = 99
	_, err = AdvanceUsageBillingReceipt(receipt)
	require.ErrorIs(t, err, ErrUsageBillingReceiptConflict)
}

func TestAdvanceUsageBillingReceiptConcurrentFinalHasOneWinner(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	base := UsageBillingReceipt{
		Provider: "cursor-sdk", ReceiptId: "cursor-sdk:concurrent-final",
		Fingerprint: "estimate", UserId: 42, TokenId: 7,
		ModelName: "claude-sonnet-4-6", Quota: 5,
		State: UsageBillingReceiptStateProvisional,
	}
	_, err := AdvanceUsageBillingReceipt(base)
	require.NoError(t, err)

	const workers = 8
	results := make(chan bool, workers)
	errorsByWorker := make(chan error, workers)
	var wait sync.WaitGroup
	for index := 0; index < workers; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			final := base
			final.Fingerprint = "authoritative"
			final.Quota = 23
			final.State = UsageBillingReceiptStateFinal
			claim, advanceErr := AdvanceUsageBillingReceipt(final)
			if advanceErr != nil {
				errorsByWorker <- advanceErr
				return
			}
			results <- claim.Applied
		}()
	}
	wait.Wait()
	close(results)
	close(errorsByWorker)
	for advanceErr := range errorsByWorker {
		require.NoError(t, advanceErr)
	}
	winners := 0
	for applied := range results {
		if applied {
			winners++
		}
	}
	require.Equal(t, 1, winners)
}

func TestFinalizeUsageBillingReceiptAtFloorClosesRuntimeLostProvisional(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UsageBillingReceipt{})
	_, err := AdvanceUsageBillingReceipt(UsageBillingReceipt{
		Provider: "cursor-sdk-bridge", ReceiptId: "runtime-lost", Fingerprint: "floor", UserId: 1, TokenId: 1, ChannelId: 1, ModelName: "composer-2", Quota: 10,
		State: UsageBillingReceiptStateProvisional,
	})
	require.NoError(t, err)
	applied, err := FinalizeUsageBillingReceiptAtFloor("cursor-sdk-bridge", "runtime-lost")
	require.NoError(t, err)
	require.True(t, applied)
	var receipt UsageBillingReceipt
	require.NoError(t, DB.Where("provider = ? AND receipt_id = ?", "cursor-sdk-bridge", "runtime-lost").First(&receipt).Error)
	require.Equal(t, UsageBillingReceiptStateFinal, receipt.State)
	require.EqualValues(t, 10, receipt.Quota)
}
