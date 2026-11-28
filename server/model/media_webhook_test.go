package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestMediaWebhookDeliveryLifecycleAndSecretWipe(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &MediaWebhookDelivery{})
	ctx := context.Background()

	subKey := MediaWebhookSubmissionKey("enterprise", 11, 22, "video", "ref-1")
	row := &MediaWebhookDelivery{
		SubmissionKey: subKey,
		UserID:        11,
		TokenID:       22,
		Market:        "enterprise",
		TaskRef:       "ref-1",
		MediaType:     "video",
		Lang:          "zh",
		WebhookURL:    "https://hooks.example.com/callback",
		WebhookSecret: "enc:v1:ciphertext",
	}
	require.NoError(t, StageMediaWebhookDelivery(ctx, row))
	require.NotEmpty(t, row.EventID)

	// Duplicate submission_key is ignored without overwriting the existing event_id or secret.
	dup := &MediaWebhookDelivery{
		SubmissionKey: subKey,
		UserID:        11,
		TokenID:       22,
		Market:        "enterprise",
		TaskRef:       "ref-1",
		MediaType:     "video",
		WebhookURL:    "https://attacker.example.com/hook",
		WebhookSecret: "other-secret-value-1234",
	}
	require.NoError(t, StageMediaWebhookDelivery(ctx, dup))
	var stored MediaWebhookDelivery
	require.NoError(t, DB.Where("submission_key = ?", subKey).First(&stored).Error)
	require.Equal(t, row.EventID, stored.EventID)
	require.Equal(t, "https://hooks.example.com/callback", stored.WebhookURL)
	require.Equal(t, MediaWebhookStatusStaging, stored.Status)

	// Not claimable while staging and fresh.
	claimed, err := ClaimDueMediaWebhookDelivery(DB, stored.CreatedAt+10)
	require.NoError(t, err)
	require.Nil(t, claimed)

	// Activate promotes staging -> waiting immediately.
	activateAt := stored.CreatedAt + 20
	require.NoError(t, ActivateMediaWebhookDelivery(ctx, subKey, activateAt))
	claimed, err = ClaimDueMediaWebhookDelivery(DB, activateAt)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, stored.ID, claimed.ID)
	require.NotEmpty(t, claimed.LeaseID)

	// Concurrent claim sees active lease and gets nil.
	claimedAgain, err := ClaimDueMediaWebhookDelivery(DB, activateAt+1)
	require.NoError(t, err)
	require.Nil(t, claimedAgain)

	// Defer releases lease and schedules next_attempt_at.
	require.NoError(t, DeferMediaWebhookDelivery(DB, claimed, activateAt+5, activateAt+1))
	notDue, err := ClaimDueMediaWebhookDelivery(DB, activateAt+4)
	require.NoError(t, err)
	require.Nil(t, notDue)

	claimed, err = ClaimDueMediaWebhookDelivery(DB, activateAt+5)
	require.NoError(t, err)
	require.NotNil(t, claimed)

	// Retryable 502 increments attempts and schedules backoff (10s).
	require.NoError(t, RetryOrFailMediaWebhookDelivery(DB, claimed, 502, "http_502", "media.task.completed", false, activateAt+6))
	require.NoError(t, DB.First(&stored, stored.ID).Error)
	require.Equal(t, MediaWebhookStatusWaiting, stored.Status)
	require.Equal(t, 1, stored.Attempts)
	require.Equal(t, 502, stored.LastHTTPStatus)
	require.Equal(t, activateAt+16, stored.NextAttemptAt)
	require.NotEmpty(t, stored.WebhookSecret)

	// Successful delivery wipes secret permanently and records delivered_at.
	claimed, err = ClaimDueMediaWebhookDelivery(DB, activateAt+16)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.NoError(t, MarkMediaWebhookDelivered(DB, claimed, 200, "media.task.completed", activateAt+17))
	require.NoError(t, DB.First(&stored, stored.ID).Error)
	require.Equal(t, MediaWebhookStatusDelivered, stored.Status)
	require.Equal(t, 2, stored.Attempts)
	require.Equal(t, 200, stored.LastHTTPStatus)
	require.Equal(t, activateAt+17, stored.DeliveredAt)
	require.Empty(t, stored.WebhookSecret)
}

func TestMediaWebhookStaleStagingPromotionAndPermanentFailure(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &MediaWebhookDelivery{})
	ctx := context.Background()

	// Abandoned staging row auto-promotes after MediaWebhookStagingTimeoutSeconds.
	abandonedKey := MediaWebhookSubmissionKey("enterprise", 11, 22, "image", "ref-crash")
	row := &MediaWebhookDelivery{
		SubmissionKey: abandonedKey,
		UserID:        11,
		TokenID:       22,
		Market:        "enterprise",
		TaskRef:       "ref-crash",
		MediaType:     "image",
		WebhookURL:    "https://hooks.example.com/crash",
		WebhookSecret: "secret-should-wipe-on-fail",
	}
	require.NoError(t, StageMediaWebhookDelivery(ctx, row))

	promotedAt := row.CreatedAt + MediaWebhookStagingTimeoutSeconds + 1
	claimed, err := ClaimDueMediaWebhookDelivery(DB, promotedAt)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, MediaWebhookStatusWaiting, claimed.Status)

	// Permanent failure wipes secret and redacts URL immediately even on attempt 1.
	require.NoError(t, RetryOrFailMediaWebhookDelivery(DB, claimed, 400, "http_400", "media.task.failed", true, promotedAt+1))
	var stored MediaWebhookDelivery
	require.NoError(t, DB.First(&stored, claimed.ID).Error)
	require.Equal(t, MediaWebhookStatusFailed, stored.Status)
	require.Equal(t, 1, stored.Attempts)
	require.Empty(t, stored.WebhookSecret)
	require.Equal(t, "https://hooks.example.com/[redacted]", stored.WebhookURL)

	// CleanupTerminalMediaWebhookDeliveries prunes old terminal rows while keeping active rows.
	activeKey := MediaWebhookSubmissionKey("enterprise", 11, 22, "video", "ref-active")
	require.NoError(t, StageMediaWebhookDelivery(ctx, &MediaWebhookDelivery{
		SubmissionKey: activeKey,
		UserID:        11,
		TokenID:       22,
		Market:        "enterprise",
		TaskRef:       "ref-active",
		MediaType:     "video",
		WebhookURL:    "https://hooks.example.com/active?token=keep",
		WebhookSecret: "secret-active-12345678",
	}))
	deleted, err := CleanupTerminalMediaWebhookDeliveries(DB, promotedAt+100, 50)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	var remaining int64
	require.NoError(t, DB.Model(&MediaWebhookDelivery{}).Where("submission_key = ?", activeKey).Count(&remaining).Error)
	require.EqualValues(t, 1, remaining)
}

func TestGetKeyBalanceAppliesPendingBatchTokenDelta(t *testing.T) {
	setupOnlineExperienceModelTestDB(t, &UserWallet{}, &Token{})
	require.NoError(t, DB.Create(&UserWallet{
		UserID: 77, Market: WalletMarketEnterprise, Quota: 1000000, UsedQuota: 200000, RequestCount: 5,
	}).Error)
	tok := &Token{
		UserId: 77, Key: "batchbalancetestkey", Status: common.TokenStatusEnabled, Name: "batch-key",
		RemainQuota: 500000, UsedQuota: 100000, UnlimitedQuota: false, ExpiredTime: -1, SiteScope: WalletMarketEnterprise,
	}
	require.NoError(t, DB.Create(tok).Error)

	prevBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() {
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		delete(batchUpdateStores[BatchUpdateTypeTokenQuota], tok.Id)
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
		common.BatchUpdateEnabled = prevBatch
	})
	addNewRecord(BatchUpdateTypeTokenQuota, tok.Id, -125000)

	summary, err := GetKeyBalance(context.Background(), 77, tok.Id, WalletMarketEnterprise)
	require.NoError(t, err)
	require.NotNil(t, summary.Key.RemainingQuota)
	require.EqualValues(t, 375000, *summary.Key.RemainingQuota)
	require.EqualValues(t, 225000, summary.Key.UsedQuota)
}
