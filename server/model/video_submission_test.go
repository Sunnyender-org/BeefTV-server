package model

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestVideoSubmissionClaimReplayConflictAndRestart(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmission{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}))
	ctx := context.Background()
	first := VideoSubmission{ID: "scope-key", RequestHash: "request", UserID: 1, TokenID: 2, Market: "enterprise", PublicTaskID: "task-one"}
	won, err := ClaimVideoSubmission(ctx, &first)
	require.NoError(t, err)
	require.True(t, won)
	var owners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := VideoSubmission{ID: "scope-key", RequestHash: "request"}
			ok, e := ClaimVideoSubmission(ctx, &row)
			require.NoError(t, e)
			if ok {
				owners.Add(1)
			}
			require.Equal(t, "task-one", row.PublicTaskID)
		}()
	}
	wg.Wait()
	require.Zero(t, owners.Load())
	mismatch := VideoSubmission{ID: "scope-key", RequestHash: "changed"}
	_, err = ClaimVideoSubmission(ctx, &mismatch)
	require.ErrorIs(t, err, ErrVideoSubmissionConflict)
	require.NoError(t, CompleteVideoSubmission(ctx, &first, "accepted", 200, `{"id":"task-one"}`, "application/json", "{}"))
	replay := VideoSubmission{ID: "scope-key", RequestHash: "request"}
	won, err = ClaimVideoSubmission(ctx, &replay)
	require.NoError(t, err)
	require.False(t, won)
	require.Equal(t, 200, replay.ResponseCode)
	require.Equal(t, `{"id":"task-one"}`, replay.ResponseBody)
	// The same client key under another scope is an independent operation.
	other := VideoSubmission{ID: "different-scope-key", RequestHash: "request"}
	won, err = ClaimVideoSubmission(ctx, &other)
	require.NoError(t, err)
	require.True(t, won)
}

func TestVideoAdmissionCountsGeneratingTasksAcrossKeys(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmission{}, &VideoAdmissionGate{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}, &VideoAdmissionGate{}))
	ctx := context.Background()
	claim := func(id string, user int, market string) *VideoSubmission {
		row := &VideoSubmission{ID: id, RequestHash: id, UserID: user, Market: market, PublicTaskID: "task-" + id}
		ok, err := ClaimVideoSubmission(ctx, row)
		require.NoError(t, err)
		require.True(t, ok)
		return row
	}
	first := claim("one", 1, "enterprise")
	require.NoError(t, AdmitVideoSubmission(ctx, first, 254, 1, 2))
	otherKey := claim("two", 1, "enterprise")
	require.ErrorIs(t, AdmitVideoSubmission(ctx, otherKey, 254, 1, 2), ErrVideoCapacity)
	second := claim("three", 2, "enterprise")
	require.NoError(t, AdmitVideoSubmission(ctx, second, 254, 1, 2))
	third := claim("four", 3, "enterprise")
	require.ErrorIs(t, AdmitVideoSubmission(ctx, third, 254, 1, 2), ErrVideoCapacity)
	task := Task{TaskID: first.PublicTaskID, UserId: 1, ChannelId: 254, Platform: "63", Status: TaskStatusInProgress, Progress: "20%", PrivateData: TaskPrivateData{WalletMarket: "enterprise"}}
	require.NoError(t, DB.Create(&task).Error)
	require.NoError(t, CompleteVideoSubmission(ctx, first, "accepted", 200, `{}`, "application/json", ""))
	require.ErrorIs(t, AdmitVideoSubmission(ctx, otherKey, 254, 1, 2), ErrVideoCapacity, "HTTP completion must not release a generation slot")
	require.NoError(t, DB.Model(&task).Update("status", TaskStatusSuccess).Error)
	require.NoError(t, AdmitVideoSubmission(ctx, otherKey, 254, 1, 2))
	// A separate channel can continue even while this channel is full.
	require.NoError(t, AdmitVideoSubmission(ctx, third, 343, 1, 2))
}

// A batch waiting for its tasks occupies one slot per video, not one per
// submission row: otherwise two concurrent n=4 requests pass a limit of six and
// land eight positions.
func TestAdmitVideoSubmissionCountsEveryRequestedVideo(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoAdmissionGate{}, &VideoSubmission{}, &Task{}))
	require.NoError(t, DB.AutoMigrate(&VideoAdmissionGate{}, &VideoSubmission{}, &Task{}))
	ctx := context.Background()

	first := &VideoSubmission{ID: "capacity-first", RequestHash: "hash", UserID: 1, TokenID: 1, Market: "domestic", PublicTaskID: "task-cap-0"}
	won, err := ClaimVideoSubmission(ctx, first)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoBatchSubmission(ctx, first, 254, 4, 0, 0, 6), "the first batch fits")

	second := &VideoSubmission{ID: "capacity-second", RequestHash: "hash", UserID: 1, TokenID: 1, Market: "domestic", PublicTaskID: "task-cap-1"}
	won, err = ClaimVideoSubmission(ctx, second)
	require.NoError(t, err)
	require.True(t, won)
	require.ErrorIs(t, AdmitVideoBatchSubmission(ctx, second, 254, 4, 0, 0, 6), ErrVideoCapacity,
		"four videos in flight leave only two slots, not five")

	// The same limit still accepts a request that fits.
	require.NoError(t, AdmitVideoBatchSubmission(ctx, second, 254, 2, 0, 0, 6))
}

func TestCloseStaleUnfundedVideoSubmissionsFencesLateOwners(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}, &VideoAdmissionGate{}))
	now := time.Now().Unix()
	rows := []VideoSubmission{
		{ID: "orphan", PublicTaskID: "orphan-public", State: "submitting"},
		{ID: "admitted", PublicTaskID: "admitted-public", State: "submitting", ChannelID: 343},
		{ID: "funded", State: "submitting", TaskID: 999, ReservedQuota: 100},
		{ID: "reserved", State: "submitting", ReservedQuota: 100},
		{ID: "accepted", State: "submitting", AcceptedQuota: 100},
		{ID: "unknown", State: "unknown"},
		{ID: "linked-public", PublicTaskID: "existing-public", State: "submitting"},
		{ID: "fresh", State: "submitting"},
	}
	for i := range rows {
		rows[i].CreatedAt, rows[i].UpdatedAt = now-3600, now-3600
		if rows[i].ID == "fresh" {
			rows[i].UpdatedAt = now
		}
	}
	require.NoError(t, DB.Create(&rows).Error)
	require.NoError(t, DB.Create(&Task{TaskID: "existing-public", Status: TaskStatusInProgress}).Error)
	closed, err := CloseStaleUnfundedVideoSubmissions(context.Background(), now-600)
	require.NoError(t, err)
	require.EqualValues(t, 2, closed)
	for _, row := range rows {
		var current VideoSubmission
		require.NoError(t, DB.First(&current, "id = ?", row.ID).Error)
		if row.ID == "orphan" || row.ID == "admitted" {
			require.Equal(t, "rejected", current.State)
			require.Equal(t, 503, current.ResponseCode)
			require.Contains(t, current.ResponseBody, "video_submission_not_started")
		} else {
			require.Equal(t, row.State, current.State)
		}
	}
	require.Error(t, AdmitVideoSubmission(context.Background(), &rows[0], 343, 0, 0))
	require.Error(t, ReserveVideoTask(context.Background(), "orphan", &Task{TaskID: "orphan-public"}, "", ""))
	require.Error(t, ReserveVideoBatch(context.Background(), "orphan", &VideoBatch{}, []*Task{{TaskID: "orphan-public"}}, []VideoBatchItem{{PublicTaskID: "orphan-public"}}, "", ""))
	replay := VideoSubmission{ID: "orphan"}
	owned, replayErr := ClaimVideoSubmission(context.Background(), &replay)
	require.NoError(t, replayErr)
	require.False(t, owned)
	require.Equal(t, "rejected", replay.State)
	require.Contains(t, replay.ResponseBody, "video_submission_not_started")

	closed, err = CloseStaleUnfundedVideoSubmissions(context.Background(), now-600)
	require.NoError(t, err)
	require.Zero(t, closed)
}

func TestUnfundedSubmissionHealthDoesNotPromiseSupplierReconciliation(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}, &VideoAdmissionGate{}))
	now := time.Now()
	require.NoError(t, DB.Create(&VideoSubmission{ID: "unfunded", PublicTaskID: "not-started", State: "submitting", CreatedAt: now.Add(-4 * time.Hour).Unix(), UpdatedAt: now.Add(-4 * time.Hour).Unix()}).Error)
	h, err := ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, h.UnfundedSubmissionBacklog)
	require.Zero(t, h.UnresolvedSubmissions)
	require.Empty(t, h.UnresolvedSubmissionExamples)
	_, err = CloseStaleUnfundedVideoSubmissions(context.Background(), now.Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	h, err = ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.Zero(t, h.UnfundedSubmissionBacklog)
	require.Zero(t, h.UnresolvedSubmissions)
	require.NoError(t, DB.Create(&VideoSubmission{ID: "recent-touch", PublicTaskID: "recent-public", State: "submitting", CreatedAt: now.Add(-4 * time.Hour).Unix(), UpdatedAt: now.Unix()}).Error)
	h, err = ReadVideoHealth(context.Background(), now)
	require.NoError(t, err)
	require.Zero(t, h.UnfundedSubmissionBacklog)
	require.Zero(t, h.UnresolvedSubmissions)
	n, err := CloseStaleUnfundedVideoSubmissions(context.Background(), now.Add(-10*time.Minute).Unix())
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestVideoUnfundedCleanupRacesFundingWithoutLosingMoney(t *testing.T) {
	videoFundingDB(t)
	row, task := videoReservation(t, "cleanup-race", WalletMarketDomestic, 1000, 3000)
	now := time.Now().Unix()
	require.NoError(t, DB.Model(&VideoSubmission{}).Where("id = ?", row.ID).Updates(map[string]any{"created_at": now - 3600, "updated_at": now - 3600}).Error)
	start := make(chan struct{})
	funding := make(chan error, 1)
	type cleanupResult struct {
		count int64
		err   error
	}
	cleanup := make(chan cleanupResult, 1)
	go func() { <-start; funding <- ReserveVideoTask(context.Background(), row.ID, task, "wallet_only", "") }()
	go func() {
		<-start
		n, err := CloseStaleUnfundedVideoSubmissions(context.Background(), now-600)
		cleanup <- cleanupResult{n, err}
	}()
	close(start)
	fundingErr, result := <-funding, <-cleanup
	require.NoError(t, result.err)
	var current VideoSubmission
	require.NoError(t, DB.First(&current, "id = ?", row.ID).Error)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	var token Token
	require.NoError(t, DB.First(&token, row.TokenID).Error)
	var count int64
	require.NoError(t, DB.Model(&Task{}).Where("task_id = ?", row.PublicTaskID).Count(&count).Error)
	if fundingErr == nil {
		require.Zero(t, result.count)
		require.EqualValues(t, 1, count)
		require.NotZero(t, current.TaskID)
		require.Equal(t, 4000, user.Quota)
		require.Equal(t, 2000, token.RemainQuota)
	} else {
		require.EqualValues(t, 1, result.count)
		require.Equal(t, "rejected", current.State)
		require.Zero(t, count)
		require.Equal(t, 5000, user.Quota)
		require.Equal(t, 3000, token.RemainQuota)
	}
}

func TestPurgedHistoricalSubmissionsDoNotLeakConcurrencySlots(t *testing.T) {
	pollDB(t)
	require.NoError(t, DB.Migrator().DropTable(&VideoSubmission{}, &VideoAdmissionGate{}, &DesktopAuthDevice{}))
	require.NoError(t, DB.AutoMigrate(&VideoSubmission{}, &VideoAdmissionGate{}, &DesktopAuthDevice{}))
	ctx := context.Background()
	stale := time.Now().Add(-2 * time.Hour).Unix()

	historical := []VideoSubmission{
		// Purged linked tasks (TaskID > 0, no matching row in tasks):
		{ID: "hist-linked-billed", PublicTaskID: "task-hist-1", UserID: 7, TokenID: 11, Market: "domestic", TaskID: 9001, ChannelID: 254, State: "submitting", RequestedCount: 3, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
		{ID: "hist-linked-unknown", PublicTaskID: "task-hist-2", UserID: 7, TokenID: 11, Market: "domestic", TaskID: 9002, ChannelID: 254, State: "unknown", RequestedCount: 2, PublishedLogVersion: 0, CreatedAt: stale, UpdatedAt: stale},
		// Terminally billed receipt must never occupy slots either:
		{ID: "hist-unlinked-billed", PublicTaskID: "task-hist-3", UserID: 7, TokenID: 11, Market: "domestic", TaskID: 0, ChannelID: 254, State: "unknown", RequestedCount: 2, PublishedLogVersion: 3, CreatedAt: stale, UpdatedAt: stale},
	}
	require.NoError(t, DB.Create(&historical).Error)

	channelSlots, err := CountChannelInflightVideoSlots(ctx, 254)
	require.NoError(t, err)
	require.Zero(t, channelSlots)
	require.Zero(t, CountUserExternalInflightVideos(ctx, 7))

	fresh := &VideoSubmission{ID: "fresh-1", RequestHash: "h1", UserID: 7, TokenID: 11, Market: "domestic", PublicTaskID: "task-fresh-1"}
	won, err := ClaimVideoSubmission(ctx, fresh)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, AdmitVideoBatchSubmissionWithExternalLimit(ctx, fresh, 254, 1, 1, 1, 1, 1, 0))

	// A genuine unlinked pre-task submission still holds its slot and blocks over-admission.
	channelSlots, err = CountChannelInflightVideoSlots(ctx, 254)
	require.NoError(t, err)
	require.EqualValues(t, 1, channelSlots)
	require.Equal(t, 1, CountUserExternalInflightVideos(ctx, 7))

	blocked := &VideoSubmission{ID: "fresh-2", RequestHash: "h2", UserID: 7, TokenID: 11, Market: "domestic", PublicTaskID: "task-fresh-2"}
	won, err = ClaimVideoSubmission(ctx, blocked)
	require.NoError(t, err)
	require.True(t, won)
	require.ErrorIs(t, AdmitVideoSubmission(ctx, blocked, 254, 1, 1, 1), ErrVideoCapacity)
}
