package model

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func fundedFaceFallbackTask(t *testing.T, market string, funding ...string) (*Task, *VideoSubmitPlan) {
	t.Helper()
	videoFundingDB(t)
	require.NoError(t, DB.Migrator().DropTable(&Ability{}, &VideoBatchItem{}, &VideoBatch{}))
	require.NoError(t, DB.AutoMigrate(&Ability{}, &VideoBatch{}, &VideoBatchItem{}))
	if market != WalletMarketDomestic {
		require.NoError(t, DB.Create(&UserWallet{UserID: 1, Market: market, Quota: 5000}).Error)
	}
	row, task := videoReservation(t, "face-fallback", market, 1000, 3000)
	task.Platform, task.Group = "54", "seedance"
	task.Properties = Properties{OriginModelName: "seedance-2.5", UpstreamModelName: "doubao-seedance-2-5-260628"}
	task.PrivateData.BillingContext = &TaskBillingContext{OriginModelName: "seedance-2.5", PricingVersion: "frozen-v1", ModelRatio: 2, GroupRatio: 1, PreConsumed: true}
	preference := "wallet_only"
	if len(funding) > 0 {
		preference = funding[0]
		plan := SubscriptionPlan{Title: "face-plan", Enabled: true, TotalAmount: 5000, QuotaResetPeriod: SubscriptionResetNever}
		require.NoError(t, DB.Create(&plan).Error)
		now := time.Now().Unix()
		require.NoError(t, DB.Create(&UserSubscription{UserId: 1, PlanId: plan.Id, AmountTotal: 5000, Status: "active", StartTime: now - 60, EndTime: now + 3600, LastResetTime: now - 60, NextResetTime: now + 3600}).Error)
	}
	require.NoError(t, ReserveVideoTask(context.Background(), row.ID, task, preference, ""))
	task.PrivateData.UpstreamTaskID = "cgt-original"
	require.NoError(t, AttachVideoTaskAcceptance(context.Background(), row.ID, task, 1000))
	settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{"seedance-2.5": {FacesVerified: true, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 88, WithReferenceVideo: 54}}}}})
	require.NoError(t, err)
	s := string(settings)
	require.NoError(t, DB.Create(&Channel{Id: 255, Type: 54, Key: "target-key", Status: 1, Setting: &s}).Error)
	require.NoError(t, DB.Create(&Ability{Group: "seedance", Model: "seedance-2.5", ChannelId: 255, Enabled: true}).Error)
	return task, &VideoSubmitPlan{TaskID: task.ID, SubmissionID: row.ID, UserID: 1, TokenID: task.PrivateData.TokenId, Market: market, ChannelID: 255, Platform: "54", RoutingGroup: "seedance", ModelName: "seedance-2.5", UpstreamModelName: "seedance-2.5", Payload: []byte(`{"model":"seedance-2.5"}`)}
}

func TestFaceFallbackKeepsFundingAndFencesStaleAttempts(t *testing.T) {
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal, WalletMarketEnterprise} {
		t.Run(market, func(t *testing.T) {
			task, plan := fundedFaceFallbackTask(t, market)
			ctx := context.Background()
			old := *task
			won, err := QueueVideoFaceFallback(ctx, task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
			require.NoError(t, err)
			require.True(t, won)
			require.Equal(t, old.TaskID, task.TaskID)
			require.Equal(t, old.PrivateData.BillingContext, task.PrivateData.BillingContext)
			require.Equal(t, 1000, task.Quota)
			require.Equal(t, 1, task.PrivateData.VideoSubmitAttempt)
			oldTerminal := old
			oldTerminal.Status = TaskStatusFailure
			result, err := CompleteTaskBillingContext(ctx, &oldTerminal, TaskStatusSubmitting, 0, true)
			require.NoError(t, err)
			require.False(t, result.Won, "old failure cannot refund a new SUBMITTING attempt")
			err = PersistVideoSubmissionUnknown(ctx, &old)
			require.NoError(t, err)
			_, _, err = AttachVideoCallbackAcceptance(ctx, task.TaskID, "cgt-original", "old callback")
			require.ErrorIs(t, err, ErrVideoCallbackIdentityMismatch)
			won, claimed, fresh, err := ClaimVideoSubmitPlan(ctx, task.ID)
			require.NoError(t, err)
			require.True(t, won)
			require.Equal(t, 1, claimed.Attempt)
			fresh.PrivateData.UpstreamTaskID = "cgt-target"
			require.NoError(t, AttachVideoFaceFallbackAcceptance(ctx, fresh))
			require.NoError(t, DB.Model(&Task{}).Where("id = ?", task.ID).Update("status", TaskStatusNotStart).Error)
			oldProgress := old
			oldProgress.Status = TaskStatusInProgress
			won, err = UpdatePolledTask(ctx, &oldProgress, TaskStatusNotStart)
			require.NoError(t, err)
			require.False(t, won, "matching status is insufficient across attempts")
			fresh.Status, fresh.Progress = TaskStatusFailure, "100%"
			result, err = CompleteTaskBillingContext(ctx, fresh, TaskStatusNotStart, 0, true)
			require.NoError(t, err)
			require.True(t, result.Won)
			result, err = CompleteTaskBillingContext(ctx, fresh, TaskStatusNotStart, 0, true)
			require.NoError(t, err)
			require.False(t, result.Won)
			var token Token
			require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
			require.Equal(t, 3000, token.RemainQuota)
			if market == WalletMarketDomestic {
				var user User
				require.NoError(t, DB.First(&user, 1).Error)
				require.Equal(t, 5000, user.Quota)
			} else {
				var wallet UserWallet
				require.NoError(t, DB.Where("user_id = ? AND market = ?", 1, market).First(&wallet).Error)
				require.Equal(t, 5000, wallet.Quota)
			}
			var target Channel
			require.NoError(t, DB.First(&target, 255).Error)
			_, column := channelUsedQuotaColumn(market)
			var used int64
			require.NoError(t, DB.Model(&target).Select(column).Scan(&used).Error)
			require.Zero(t, used)
		})
	}
}

func TestFaceFallbackQueueRollsBackAndConcurrentRequestsWinOnce(t *testing.T) {
	task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
	ctx := context.Background()
	original := *task
	injected := errors.New("injected poll write failure")
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("face-test-failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "video_polls" {
			tx.AddError(injected)
		}
	}))
	won, err := QueueVideoFaceFallback(ctx, task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
	require.ErrorIs(t, err, injected)
	require.False(t, won)
	require.Equal(t, original.ChannelId, task.ChannelId)
	require.NoError(t, DB.Callback().Update().Remove("face-test-failure"))
	var fresh Task
	require.NoError(t, DB.First(&fresh, task.ID).Error)
	require.Equal(t, 0, fresh.PrivateData.VideoSubmitAttempt)
	var count int64
	require.NoError(t, DB.Model(&VideoSubmitPlan{}).Count(&count).Error)
	require.Zero(t, count)
	if DB.Dialector.Name() == "sqlite" {
		sqlDB, err := DB.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
	}
	var wg sync.WaitGroup
	wins := make(chan bool, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			copyTask, copyPlan := original, *plan
			won, err := QueueVideoFaceFallback(ctx, &copyTask, &copyPlan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
			wins <- won
			errs <- err
		}()
	}
	wg.Wait()
	close(wins)
	close(errs)
	n := 0
	for won := range wins {
		if won {
			n++
		}
	}
	for err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, 1, n)
}

func TestFaceFallbackPreservesSubscriptionAndRecoversUnknownAcceptance(t *testing.T) {
	task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic, "subscription_only")
	ctx := context.Background()
	before := task.PrivateData
	won, err := QueueVideoFaceFallback(ctx, task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
	require.NoError(t, err)
	require.True(t, won)
	require.Equal(t, before.FundingRequestID, task.PrivateData.FundingRequestID)
	require.Equal(t, before.SubscriptionId, task.PrivateData.SubscriptionId)
	won, _, task, err = ClaimVideoSubmitPlan(ctx, task.ID)
	require.NoError(t, err)
	require.True(t, won)
	task.PrivateData.VideoDispatchStarted = true
	require.NoError(t, MarkVideoTaskDispatched(ctx, task))
	require.NoError(t, PersistVideoSubmissionUnknown(ctx, task))
	// Support discovers the accepted target ID. A previous acceptance must not
	// force a new hold or block the same task's recovered fallback identity.
	fresh, _, err := ReconcileVideoTask(ctx, task.TaskID, "cgt-target", "confirmed provider accepted cgt-target", 1, false)
	require.NoError(t, err)
	require.EqualValues(t, TaskStatusNotStart, fresh.Status)
	var sub UserSubscription
	require.NoError(t, DB.First(&sub, before.SubscriptionId).Error)
	require.EqualValues(t, 1000, sub.AmountUsed)
	fresh.Status = TaskStatusFailure
	result, err := CompleteTaskBillingContext(ctx, &fresh, TaskStatusNotStart, 0, true)
	require.NoError(t, err)
	require.True(t, result.Won)
	require.NoError(t, DB.First(&sub, before.SubscriptionId).Error)
	require.Zero(t, sub.AmountUsed)
	var user User
	require.NoError(t, DB.First(&user, 1).Error)
	require.Equal(t, 5000, user.Quota)
	var token Token
	require.NoError(t, DB.First(&token, task.PrivateData.TokenId).Error)
	require.Equal(t, 3000, token.RemainQuota)
}

func TestBalanceFallbackCannotReplayAcceptedTaskOrVisitedChannel(t *testing.T) {
	task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
	won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", SeedanceInsufficientBalanceCode, 0)
	require.NoError(t, err)
	require.False(t, won, "polling balance failures cannot regenerate accepted tasks")
	task.PrivateData.UpstreamTaskID = ""
	task.Status = TaskStatusSubmitting
	task.PrivateData.VideoSubmitAttempt = 2
	task.PrivateData.VideoFallbackHistory = []VideoFaceFallback{{ChannelID: 255, ErrorCode: SeedanceInsufficientBalanceCode}}
	require.NoError(t, DB.Save(task).Error)
	won, err = QueueVideoFaceFallback(context.Background(), task, plan, "target-key", SeedanceInsufficientBalanceCode, 0)
	require.ErrorIs(t, err, ErrVideoCapacity)
	require.False(t, won)
}

func TestFaceFallbackDirectVideoDeliveryPreservedOnlyOnOfficialArk(t *testing.T) {
	t.Run("official byteplus fallback preserves direct delivery", func(t *testing.T) {
		task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
		task.PrivateData.DirectVideoDelivery = true
		require.NoError(t, DB.Save(task).Error)
		bpURL := "https://ark.ap-southeast.bytepluses.com/api/v3"
		require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 255).Updates(map[string]any{"type": 54, "base_url": &bpURL}).Error)

		won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
		require.NoError(t, err)
		require.True(t, won)
		require.True(t, task.PrivateData.DirectVideoDelivery)

		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		require.True(t, saved.PrivateData.DirectVideoDelivery)
	})

	t.Run("non-official fallback clears direct delivery", func(t *testing.T) {
		task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
		task.PrivateData.DirectVideoDelivery = true
		require.NoError(t, DB.Save(task).Error)
		proxyURL := "https://proxy.example/v1"
		require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 255).Updates(map[string]any{"type": 54, "base_url": &proxyURL}).Error)

		won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
		require.NoError(t, err)
		require.True(t, won)
		require.False(t, task.PrivateData.DirectVideoDelivery)

		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		require.False(t, saved.PrivateData.DirectVideoDelivery)
	})

	t.Run("target channel configured direct enables direct delivery unless caller forced managed", func(t *testing.T) {
		task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
		task.PrivateData.DirectVideoDelivery = false
		require.NoError(t, DB.Save(task).Error)
		wandURL := "https://wand.example/v1"
		settingsBytes, err := common.Marshal(dto.ChannelSettings{
			MediaDeliveryMode: dto.MediaDeliveryModeDirect,
			SeedanceRoutes: map[string]dto.SeedanceRouteSettings{
				"seedance-2.5": {FacesVerified: true, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 88, WithReferenceVideo: 54}}},
			},
		})
		require.NoError(t, err)
		directSetting := string(settingsBytes)
		require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 255).Updates(map[string]any{"type": 54, "base_url": &wandURL, "setting": &directSetting}).Error)

		won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
		require.NoError(t, err)
		require.True(t, won)
		require.True(t, task.PrivateData.DirectVideoDelivery)

		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		require.True(t, saved.PrivateData.DirectVideoDelivery)
	})

	t.Run("explicit caller managed override blocks target channel direct delivery", func(t *testing.T) {
		task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
		task.PrivateData.DirectVideoDelivery = false
		task.PrivateData.VideoDeliveryManaged = true
		require.NoError(t, DB.Save(task).Error)
		wandURL := "https://wand.example/v1"
		settingsBytes, err := common.Marshal(dto.ChannelSettings{
			MediaDeliveryMode: dto.MediaDeliveryModeDirect,
			SeedanceRoutes: map[string]dto.SeedanceRouteSettings{
				"seedance-2.5": {FacesVerified: true, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 88, WithReferenceVideo: 54}}},
			},
		})
		require.NoError(t, err)
		directSetting := string(settingsBytes)
		require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 255).Updates(map[string]any{"type": 54, "base_url": &wandURL, "setting": &directSetting}).Error)

		won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
		require.NoError(t, err)
		require.True(t, won)
		require.False(t, task.PrivateData.DirectVideoDelivery)

		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		require.False(t, saved.PrivateData.DirectVideoDelivery)
	})

	t.Run("channel-imposed direct clears when falling back to cos official byteplus channel", func(t *testing.T) {
		task, plan := fundedFaceFallbackTask(t, WalletMarketDomestic)
		task.PrivateData.DirectVideoDelivery = true
		task.PrivateData.DirectVideoDeliveryByChannel = true
		require.NoError(t, DB.Save(task).Error)
		bpURL := "https://ark.ap-southeast.bytepluses.com/api/v3"
		require.NoError(t, DB.Model(&Channel{}).Where("id = ?", 255).Updates(map[string]any{"type": 54, "base_url": &bpURL}).Error)

		won, err := QueueVideoFaceFallback(context.Background(), task, plan, "target-key", "InputImageSensitiveContentDetected.PrivacyInformation", 0)
		require.NoError(t, err)
		require.True(t, won)
		require.False(t, task.PrivateData.DirectVideoDelivery)
		require.False(t, task.PrivateData.DirectVideoDeliveryByChannel)

		var saved Task
		require.NoError(t, DB.First(&saved, task.ID).Error)
		require.False(t, saved.PrivateData.DirectVideoDelivery)
		require.False(t, saved.PrivateData.DirectVideoDeliveryByChannel)
	})
}
