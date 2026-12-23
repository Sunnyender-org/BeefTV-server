package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupVideoSubmitSchedulerDB(t *testing.T) *gorm.DB {
	t.Helper()
	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevRedis, prevSQLite := common.RedisEnabled, common.UsingSQLite
	common.RedisEnabled = false
	common.UsingSQLite = true
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	service.InitHttpClient()
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{},
		&model.DesktopAuthDevice{}, &model.WebAuthCode{},
		&model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoSubmitPlan{},
		&model.VideoQuotaProjection{}, &model.QuotaData{},
	))
	resetSchedulerState := func() {
		videoSubmitDispatchMu.Lock()
		if videoSubmitPumpTimer != nil {
			videoSubmitPumpTimer.Stop()
			videoSubmitPumpTimer = nil
		}
		videoSubmitLastUserByBucket = map[submitDispatchBucket]int{}
		videoSubmitBackoffUntil = map[int64]time.Time{}
		videoSubmitClaimingTasks = map[int64]int{}
		videoSubmitTokenExternalCache = map[int]cachedTokenExternalEntry{}
		videoSubmitPumpRunning = false
		videoSubmitPumpDirty = false
		videoSubmitPlanTableReady.Store(false)
		videoSubmitHasParked.Store(true)
		videoSubmitDispatchMu.Unlock()
	}
	resetSchedulerState()
	t.Cleanup(func() {
		resetSchedulerState()
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.RedisEnabled, common.UsingSQLite = prevRedis, prevSQLite
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestClassifyVideoSubmitPriority(t *testing.T) {
	isExternal := func(tokenID int) bool { return tokenID == 200 }

	require.Equal(t, VideoSubmitPriorityHigh, classifyVideoSubmitPriorityWithLookup(0, "video-depth-anything-small-beeftv", "", "", isExternal))
	require.Equal(t, VideoSubmitPriorityHigh, classifyVideoSubmitPriorityWithLookup(100, "video-depth-anything-small-beeftv", "", "", isExternal))
	require.Equal(t, VideoSubmitPriorityLow, classifyVideoSubmitPriorityWithLookup(100, "minimax-h3-beeftv", "", "low", isExternal))
	require.Equal(t, VideoSubmitPriorityNormal, classifyVideoSubmitPriorityWithLookup(200, "minimax-h3-beeftv", "", "high", isExternal))
	require.Equal(t, VideoSubmitPriorityLow, classifyVideoSubmitPriorityWithLookup(200, "minimax-h3-beeftv", "", "batch", isExternal))
	require.Equal(t, VideoSubmitPriorityLow, classifyVideoSubmitPriorityWithLookup(200, "video-depth-anything-small-beeftv", "", "high", isExternal))
	require.Equal(t, VideoSubmitPriorityLow, classifyVideoSubmitPriorityWithLookup(200, "flashvsr-plus-beeftv", "", "", isExternal))
	require.Equal(t, VideoSubmitPriorityLow, classifyVideoSubmitPriorityWithLookup(200, "seedvr2-beeftv", "", "", isExternal))
}

func TestExtractRequestedSubmitPriorityOnlyDowngrades(t *testing.T) {
	require.Equal(t, VideoSubmitPriorityLow, extractRequestedSubmitPriority("low", nil))
	require.Equal(t, VideoSubmitPriorityLow, extractRequestedSubmitPriority("BATCH", nil))
	require.Equal(t, VideoSubmitPriorityLow, extractRequestedSubmitPriority("", []byte(`{"priority":"low"}`)))
	require.Equal(t, "", extractRequestedSubmitPriority("high", []byte(`{"priority":"high"}`)))
}

func TestResolveVideoDispatchMaxInflightPrecedence(t *testing.T) {
	selfHostedURL := "http://139.199.9.183:18090"
	ch := &model.Channel{Id: 533, Type: constant.ChannelTypeFal, BaseURL: &selfHostedURL, Models: "minimax-h3-beeftv,video-depth-anything-small-beeftv"}

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", "{}")
	limit, err := ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, DefaultSelfHostedDispatchMaxInflight, limit)

	settingRaw, _ := json.Marshal(dto.ChannelSettings{VideoDispatchMaxInflight: 4})
	ch.Setting = common.GetPointer(string(settingRaw))
	limit, err = ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, 4, limit)

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", `{"533":0}`)
	limit, err = ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, 0, limit)

	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", `{"533":5}`)
	limit, err = ResolveVideoDispatchMaxInflight(ch)
	require.NoError(t, err)
	require.Equal(t, 5, limit)

	officialURL := "https://queue.fal.run"
	officialCh := &model.Channel{Id: 500, Type: constant.ChannelTypeFal, BaseURL: &officialURL, Models: "fal-ai/topaz"}
	t.Setenv("VIDEO_DISPATCH_CHANNEL_LIMITS", "{}")
	limit, err = ResolveVideoDispatchMaxInflight(officialCh)
	require.NoError(t, err)
	require.Equal(t, 0, limit)
}

func TestCanDispatchForWatermark(t *testing.T) {
	require.True(t, canDispatchForWatermark(VideoSubmitPriorityLow, 5, 6))
	require.False(t, canDispatchForWatermark(VideoSubmitPriorityLow, 6, 6))
	require.True(t, canDispatchForWatermark(VideoSubmitPriorityNormal, 6, 6))
	require.True(t, canDispatchForWatermark(VideoSubmitPriorityNormal, 9, 6))
	require.False(t, canDispatchForWatermark(VideoSubmitPriorityNormal, 10, 6))
	require.True(t, canDispatchForWatermark(VideoSubmitPriorityHigh, 99, 6))
	require.True(t, canDispatchForWatermark(VideoSubmitPriorityLow, 99, 0))
}

func TestOrderVideoSubmitPlansPriorityAndRotatingRoundRobin(t *testing.T) {
	mk := func(id int64, userID int, prio string, created int64) classifiedSubmitPlan {
		return classifiedSubmitPlan{
			VideoSubmitPlanSummary: model.VideoSubmitPlanSummary{
				TaskID:    id,
				ChannelID: 533,
				UserID:    userID,
				CreatedAt: created,
			},
			priority: prio,
			tier:     submitPriorityTier(prio),
		}
	}
	plans := []classifiedSubmitPlan{
		mk(1, 10, VideoSubmitPriorityLow, 1),
		mk(2, 10, VideoSubmitPriorityLow, 2),
		mk(3, 10, VideoSubmitPriorityLow, 3),
		mk(4, 20, VideoSubmitPriorityLow, 4),
		mk(5, 30, VideoSubmitPriorityLow, 5),
		mk(6, 40, VideoSubmitPriorityNormal, 6),
		mk(7, 50, VideoSubmitPriorityHigh, 7),
	}
	ordered := orderVideoSubmitPlans(plans, map[submitDispatchBucket]int{})
	gotIDs := make([]int64, 0, len(ordered))
	for _, p := range ordered {
		gotIDs = append(gotIDs, p.TaskID)
	}
	require.Equal(t, []int64{7, 6, 1, 4, 5, 2, 3}, gotIDs)

	// After dispatching user 10, next rotation starts at user 20 (then 30, then 10).
	rotated := orderVideoSubmitPlans(plans[:5], map[submitDispatchBucket]int{
		{channelID: 533, tier: 2}: 10,
	})
	gotRotated := make([]int64, 0, len(rotated))
	for _, p := range rotated {
		gotRotated = append(gotRotated, p.TaskID)
	}
	require.Equal(t, []int64{4, 5, 1, 2, 3}, gotRotated)
}

func TestUndispatchedVideoSubmitPlansFairAcrossLargeBatch(t *testing.T) {
	db := setupVideoSubmitSchedulerDB(t)
	now := time.Now().Unix()

	// User 10 queues 120 older items; User 20 queues 2 newer items.
	for i := 1; i <= 120; i++ {
		task := &model.Task{
			ID:        int64(i),
			TaskID:    fmt.Sprintf("t-a-%d", i),
			Platform:  constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
			UserId:    10,
			ChannelId: 533,
			Status:    model.TaskStatusSubmitting,
		}
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, db.Create(&model.VideoSubmitPlan{
			TaskID:    task.ID,
			ChannelID: 533,
			UserID:    10,
			TokenID:   201,
			ModelName: "video-depth-anything-small-beeftv",
			CreatedAt: now + int64(i),
		}).Error)
	}
	for i := 1; i <= 2; i++ {
		task := &model.Task{
			ID:        int64(1000 + i),
			TaskID:    fmt.Sprintf("t-b-%d", i),
			Platform:  constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
			UserId:    20,
			ChannelId: 533,
			Status:    model.TaskStatusSubmitting,
		}
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, db.Create(&model.VideoSubmitPlan{
			TaskID:    task.ID,
			ChannelID: 533,
			UserID:    20,
			TokenID:   202,
			ModelName: "video-depth-anything-small-beeftv",
			CreatedAt: now + 500 + int64(i),
		}).Error)
	}

	// Even with maxRows=6, User 20's newer tasks appear in the very first slice!
	slice, err := model.UndispatchedVideoSubmitPlans(context.Background(), 2, 6, []string{"video-depth-anything-small-beeftv", "flashvsr-plus-beeftv", "seedvr2-beeftv"})
	require.NoError(t, err)
	require.Len(t, slice, 4)
	userIDs := map[int]int{}
	for _, row := range slice {
		userIDs[row.UserID]++
	}
	require.Equal(t, 2, userIDs[10])
	require.Equal(t, 2, userIDs[20])

	// Regression: same user/token with 4+ older low-downgraded H3 tasks must NOT hide a newer real-time H3 task,
	// and t.private_data.submit_priority must decode cleanly from the window query.
	for i := 1; i <= 5; i++ {
		task := &model.Task{
			ID:        int64(2000 + i),
			TaskID:    fmt.Sprintf("t-low-h3-%d", i),
			Platform:  constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
			UserId:    10,
			ChannelId: 533,
			Status:    model.TaskStatusSubmitting,
			PrivateData: model.TaskPrivateData{
				SubmitPriority: "low",
			},
		}
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, db.Create(&model.VideoSubmitPlan{
			TaskID:    task.ID,
			ChannelID: 533,
			UserID:    10,
			TokenID:   201,
			ModelName: "minimax-h3-beeftv",
			CreatedAt: now + int64(10+i),
		}).Error)
	}
	rtTask := &model.Task{
		ID:        3001,
		TaskID:    "t-rt-h3-same-user",
		Platform:  constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
		UserId:    10,
		ChannelId: 533,
		Status:    model.TaskStatusSubmitting,
	}
	require.NoError(t, db.Create(rtTask).Error)
	require.NoError(t, db.Create(&model.VideoSubmitPlan{
		TaskID:    rtTask.ID,
		ChannelID: 533,
		UserID:    10,
		TokenID:   201,
		ModelName: "minimax-h3-beeftv",
		CreatedAt: now + 999,
	}).Error)
	mixed, err := model.UndispatchedVideoSubmitPlans(context.Background(), 2, 10, []string{"video-depth-anything-small-beeftv", "flashvsr-plus-beeftv", "seedvr2-beeftv"})
	require.NoError(t, err)
	var sawRT, sawLow bool
	for _, row := range mixed {
		if row.TaskID == rtTask.ID {
			sawRT = true
		}
		if row.TaskID == 2001 && row.SubmitPriority == "low" {
			sawLow = true
		}
	}
	require.True(t, sawRT, "same-user real-time H3 must not be hidden behind older low-downgraded H3 rows")
	require.True(t, sawLow, "submit_priority must decode from private_data in UndispatchedVideoSubmitPlans")
}

func TestPumpFailsClosedWhenChannelMissing(t *testing.T) {
	db := setupVideoSubmitSchedulerDB(t)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.User{Id: 10, Username: "u10", AffCode: "aff-m10", Quota: 1000}).Error)
	require.NoError(t, db.Create(&model.VideoSubmission{
		ID: "sub-orphan", RequestHash: "sub-orphan", UserID: 10, TokenID: 201,
		Market: model.WalletMarketEnterprise, PublicTaskID: "orphan-task", TaskID: 9001,
		State: "submitting", ChannelID: 9999, RequestedCount: 1,
	}).Error)
	require.NoError(t, db.Create(&model.Task{
		ID: 9001, TaskID: "orphan-task", Platform: constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
		UserId: 10, ChannelId: 9999, Status: model.TaskStatusSubmitting,
		SiteMarket: model.WalletMarketEnterprise,
		PrivateData: model.TaskPrivateData{
			TokenId:           201,
			VideoSubmissionID: "sub-orphan",
			WalletMarket:      model.WalletMarketEnterprise,
		},
	}).Error)
	require.NoError(t, db.Create(&model.VideoSubmitPlan{
		TaskID: 9001, SubmissionID: "sub-orphan", ChannelID: 9999, UserID: 10, TokenID: 201,
		Market: model.WalletMarketEnterprise, ModelName: "video-depth-anything-small-beeftv",
		RequestMethod: http.MethodPost, RequestPath: "/v1/videos", ContentType: "application/json",
		Payload: []byte(`{"video_url":"https://cos.example.com/a.mp4"}`), CreatedAt: now,
	}).Error)
	require.True(t, pumpVideoSubmitDispatchSync())
	require.Eventually(t, func() bool {
		var task model.Task
		if err := db.First(&task, 9001).Error; err != nil {
			return false
		}
		return task.Status == model.TaskStatusFailure
	}, 2*time.Second, 20*time.Millisecond, "confirmed missing channel must fail/refund instead of hanging in SUBMITTING forever")
}

func TestPumpWatermarkPriorityAndTerminalWakeup(t *testing.T) {
	db := setupVideoSubmitSchedulerDB(t)
	var mu sync.Mutex
	var received []string
	var return429Once atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		received = append(received, r.Header.Get(constant.HeaderBeefTVPriority)+"|"+r.URL.Path)
		mu.Unlock()
		if return429Once.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"queue_full","message":"full"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"request_id":"up_` + fmt.Sprint(time.Now().UnixNano()) + `","status":"IN_QUEUE"}`))
	}))
	defer srv.Close()

	baseURL := srv.URL
	settingRaw, _ := json.Marshal(dto.ChannelSettings{VideoDispatchMaxInflight: 2})
	require.NoError(t, db.Create(&model.Channel{
		Id: 533, Type: constant.ChannelTypeFal, Name: "selfhosted-h3", Key: "sk-gw", Status: 1,
		BaseURL: &baseURL, Models: "minimax-h3-beeftv,video-depth-anything-small-beeftv",
		Group: "企业", Setting: common.GetPointer(string(settingRaw)),
	}).Error)
	require.NoError(t, db.Create(&model.User{Id: 10, Username: "ext-u", AffCode: "aff-10", Quota: 10000}).Error)
	require.NoError(t, db.Create(&model.User{Id: 11, Username: "desk-u", AffCode: "aff-11", Quota: 10000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 201, UserId: 10, Name: "ext-key", Key: "sk-ext", Status: 1, Group: "企业", RemainQuota: 10000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 101, UserId: 11, Name: "desk-key", Key: "sk-desk", Status: 1, Group: "企业", RemainQuota: 10000}).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "hash-101", UserCode: "UC101", ClientId: model.DesktopAuthBeefTVClientID,
		UserId: 11, TokenId: 101, Status: model.DesktopAuthStatusConsumed, Market: model.WalletMarketEnterprise,
	}).Error)

	mkTask := func(id int64, userID, tokenID int, modelName string, payload string) {
		pub := fmt.Sprintf("task-%d", id)
		subID := fmt.Sprintf("sub-%d", id)
		require.NoError(t, db.Create(&model.VideoSubmission{
			ID: subID, RequestHash: subID, UserID: userID, TokenID: tokenID,
			Market: model.WalletMarketEnterprise, PublicTaskID: pub, TaskID: id,
			State: "submitting", ChannelID: 533, RequestedCount: 1,
		}).Error)
		require.NoError(t, db.Create(&model.Task{
			ID: id, TaskID: pub, Platform: constant.TaskPlatform(fmt.Sprint(constant.ChannelTypeFal)),
			UserId: userID, ChannelId: 533, Status: model.TaskStatusSubmitting,
			SiteMarket: model.WalletMarketEnterprise,
			Properties: model.Properties{OriginModelName: modelName, UpstreamModelName: modelName},
			PrivateData: model.TaskPrivateData{
				TokenId:           tokenID,
				VideoSubmissionID: subID,
				WalletMarket:      model.WalletMarketEnterprise,
			},
		}).Error)
		require.NoError(t, db.Create(&model.VideoSubmitPlan{
			TaskID: id, SubmissionID: subID, UserID: userID, TokenID: tokenID,
			Market: model.WalletMarketEnterprise, RequestID: "req-" + pub, ChannelID: 533,
			Platform: fmt.Sprint(constant.ChannelTypeFal), RoutingGroup: "企业",
			ModelName: modelName, UpstreamModelName: modelName,
			RequestMethod: http.MethodPost, RequestPath: "/v1/videos",
			ContentType: "application/json", Payload: []byte(payload),
			CreatedAt: time.Now().Unix() + id,
		}).Error)
	}

	// Queue 4 low-priority depth tasks with watermark = 2.
	for i := int64(1); i <= 4; i++ {
		mkTask(i, 10, 201, "video-depth-anything-small-beeftv", `{"video_url":"https://cos.example.com/a.mp4"}`)
	}
	require.True(t, pumpVideoSubmitDispatchSync())
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 2
	}, 2*time.Second, 20*time.Millisecond)
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	require.Len(t, received, 2, "low-priority tasks must stay parked at watermark=2")
	require.Equal(t, "low|/depth-anything/video-depth-anything-small", received[0])
	require.Equal(t, "low|/depth-anything/video-depth-anything-small", received[1])
	mu.Unlock()

	var parked int64
	require.NoError(t, db.Model(&model.VideoSubmitPlan{}).Where("dispatched_at = 0").Count(&parked).Error)
	require.Equal(t, int64(2), parked)

	// A desktop real-time H3 task must bypass the low-priority watermark immediately!
	mkTask(5, 11, 101, "minimax-h3-beeftv", `{"prompt":"live desktop shot","duration":5}`)
	require.True(t, pumpVideoSubmitDispatchSync())
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 3
	}, 2*time.Second, 20*time.Millisecond)
	mu.Lock()
	require.Equal(t, "high|/minimax/h3/text-to-video", received[2])
	mu.Unlock()

	// Complete two tasks (so inflight drops below 2) -> TaskTerminalHook wakes the pump!
	require.NoError(t, db.Model(&model.Task{}).Where("id IN ?", []int64{1, 5}).Update("status", model.TaskStatusSuccess).Error)
	model.TaskTerminalHook(533)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 4
	}, 2*time.Second, 20*time.Millisecond)

	// Verify transient pre-creation 429 re-parks without failing/refunding the task!
	return429Once.Store(true)
	require.NoError(t, db.Model(&model.Task{}).Where("id = ?", 2).Update("status", model.TaskStatusSuccess).Error)
	model.TaskTerminalHook(533)
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(received) == 5
	}, 2*time.Second, 20*time.Millisecond)
	var task4 model.Task
	var plan4 model.VideoSubmitPlan
	require.NoError(t, db.First(&task4, 4).Error)
	require.NoError(t, db.First(&plan4, "task_id = ?", 4).Error)
	require.Equal(t, model.TaskStatusSubmitting, task4.Status)
	require.Equal(t, int64(0), plan4.DispatchedAt)
	require.Equal(t, 1, plan4.Attempt)
	require.Equal(t, 1, task4.PrivateData.VideoSubmitAttempt)
}
