package relay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRealtimeVideoGetRefundsAtomicallyBeforePublishingFailure(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "realtime.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.Log{}))
	oldDB, oldLog, oldRedis, oldCache := model.DB, model.LOG_DB, common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB, common.RedisEnabled, common.MemoryCacheEnabled = db, db, false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled, common.MemoryCacheEnabled = oldDB, oldLog, oldRedis, oldCache
		conn, _ := db.DB()
		_ = conn.Close()
	})
	service.InitHttpClient()
	var calls atomic.Int32
	var failUpstream atomic.Bool
	failUpstream.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if failUpstream.Load() {
			_, _ = w.Write([]byte(`{"done":true,"error":{"message":"generation failed"}}`))
		} else {
			_, _ = w.Write([]byte(`{"done":true,"response":{"videos":[{"mimeType":"video/webm","bytesBase64Encoded":"synthetic-video-bytes"}]},"video":{"url":"https://example.invalid/output?signature=synthetic-signed-token"}}`))
		}
	}))
	defer upstream.Close()
	user := &model.User{Username: "get-refund", Quota: 10000, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(user).Error)
	wallet := &model.UserWallet{UserID: user.Id, Market: model.WalletMarketGlobal, Quota: 7000}
	require.NoError(t, db.Create(wallet).Error)
	token := &model.Token{UserId: user.Id, Key: "synthetic-get-token", SiteScope: model.WalletMarketGlobal, RemainQuota: 7000, UsedQuota: 3000}
	require.NoError(t, db.Create(token).Error)
	channel := &model.Channel{Type: constant.ChannelTypeGemini, BaseURL: &upstream.URL, Key: "synthetic-upstream-key", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(channel).Error)
	task := &model.Task{TaskID: "task-realtime-refund", UserId: user.Id, ChannelId: channel.Id, Quota: 3000,
		Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)), Status: model.TaskStatusInProgress,
		PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketGlobal, TokenId: token.Id, BillingSource: service.BillingSourceWallet,
			UpstreamTaskID: taskcommon.EncodeLocalTaskID("models/veo/operations/synthetic")}}
	require.NoError(t, task.Insert())
	stalePoller := *task
	callback := "test:realtime-funding-failure"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "user_wallets" {
			tx.AddError(errors.New("injected realtime refund failure"))
		}
	}))
	response := tryRealtimeFetch(context.Background(), task, false)
	require.NoError(t, db.Callback().Update().Remove(callback))
	var pendingResponse struct {
		Data struct{ Status string } `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response, &pendingResponse))
	require.Equal(t, "processing", pendingResponse.Data.Status, "uncommitted failure must not be exposed as a final response")
	require.EqualValues(t, model.TaskStatusInProgress, task.Status)
	var persisted model.Task
	require.NoError(t, db.First(&persisted, task.ID).Error)
	require.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
	require.NoError(t, db.First(wallet, wallet.Id).Error)
	require.Equal(t, 7000, wallet.Quota)
	require.NotEmpty(t, tryRealtimeFetch(context.Background(), task, false))
	require.NoError(t, db.First(&persisted, task.ID).Error)
	require.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	require.Equal(t, model.TaskBillingRefunded, persisted.PrivateData.BillingState)
	require.NoError(t, db.First(wallet, wallet.Id).Error)
	require.Equal(t, 10000, wallet.Quota)
	require.NoError(t, db.First(token, token.Id).Error)
	require.Equal(t, 10000, token.RemainQuota)
	require.NoError(t, db.First(user, user.Id).Error)
	require.Equal(t, 10000, user.Quota, "global refund must not change domestic wallet")
	stalePoller.Status = model.TaskStatusFailure
	won, err := service.FinalizePolledTaskBilling(context.Background(), GetTaskAdaptor(task.Platform), &stalePoller,
		model.TaskStatusInProgress, &relaycommon.TaskInfo{Status: model.TaskStatusFailure})
	require.NoError(t, err)
	require.False(t, won, "background poller must not refund after GET already won")
	require.NotEmpty(t, tryRealtimeFetch(context.Background(), &persisted, false))
	require.EqualValues(t, 2, calls.Load(), "terminal GET uses the durable local result")
	var refunds int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeRefund).Count(&refunds).Error)
	require.EqualValues(t, 1, refunds)

	// A successful realtime result must also cross the billing fence, even
	// when the adaptor keeps the original pre-charge with no extra delta.
	failUpstream.Store(false)
	require.NoError(t, db.Model(wallet).Update("quota", 7000).Error)
	require.NoError(t, db.Model(token).Updates(map[string]interface{}{"remain_quota": 7000, "used_quota": 3000}).Error)
	successTask := stalePoller
	successTask.ID = 0
	successTask.TaskID = "task-realtime-success"
	successTask.Status = model.TaskStatusInProgress
	require.NoError(t, successTask.Insert())
	fetch := func(path string) []byte {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, path, nil)
		c.Set("id", user.Id)
		c.Set("task_id", successTask.TaskID)
		body, taskErr := videoFetchByIDRespBodyBuilder(c)
		require.Nil(t, taskErr)
		return body
	}
	first := fetch("/v1/video/generations/" + successTask.TaskID)
	replayed := fetch("/v1/video/generations/" + successTask.TaskID)
	require.JSONEq(t, string(first), string(replayed), "terminal cache must preserve the live route's response contract")
	var completedResponse struct {
		Data struct {
			Status string `json:"status"`
			Format string `json:"format"`
			URL    string `json:"url"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(replayed, &completedResponse))
	require.Equal(t, "succeeded", completedResponse.Data.Status)
	require.Equal(t, "video/webm", completedResponse.Data.Format)
	require.NotEmpty(t, completedResponse.Data.URL)
	openAI := fetch("/v1/videos/" + successTask.TaskID)
	var converted struct {
		Status string `json:"status"`
	}
	require.NoError(t, common.Unmarshal(openAI, &converted))
	require.Equal(t, "completed", converted.Status)
	require.EqualValues(t, 3, calls.Load(), "both terminal response formats must use committed state without another upstream fetch")
	require.NoError(t, db.First(&successTask, successTask.ID).Error)
	require.NotContains(t, string(successTask.Data), "synthetic-video-bytes")
	require.NotContains(t, string(successTask.Data), "synthetic-signed-token")
	require.EqualValues(t, model.TaskStatusSuccess, successTask.Status)
	require.Equal(t, model.TaskBillingSettled, successTask.PrivateData.BillingState)
	require.NoError(t, db.First(wallet, wallet.Id).Error)
	require.Equal(t, 7000, wallet.Quota)
	require.NoError(t, db.First(token, token.Id).Error)
	require.Equal(t, 7000, token.RemainQuota)
}

func TestScheduledVideoStatusGetDoesNotPollUpstream(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "scheduled-get.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; conn, _ := db.DB(); conn.Close() })
	t.Setenv("VIDEO_POLL_SCHEDULER_ENABLED", "true")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte(`{"done":false}`)) }))
	defer server.Close()
	for _, kind := range []int{constant.ChannelTypeGemini, constant.ChannelTypeVertexAi, constant.ChannelTypeGrokBuild} {
		base := server.URL
		ch := model.Channel{Type: kind, BaseURL: &base, Key: "test-key"}
		require.NoError(t, db.Create(&ch).Error)
		task := &model.Task{TaskID: "scheduled-get", ChannelId: ch.Id, Platform: constant.TaskPlatform(strconv.Itoa(kind)), Status: model.TaskStatusInProgress}
		for i := 0; i < 10; i++ {
			require.Empty(t, tryRealtimeFetch(context.Background(), task, true))
		}
	}
	require.Zero(t, calls.Load(), "customer GET must not amplify provider polling")
}

func TestTaskDTOExposesOnlyPublicSecondBillingReceipt(t *testing.T) {
	task := &model.Task{PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{VideoSecondBilling: map[string]any{
		"billing_mode": "video_seconds", "resolution": "480p", "output_seconds": 4, "output_price_cny": .70,
		"provider": "laoli", "price_version": "private-channel-config", "input_price_cny": 99,
	}}}}
	receipt := TaskModel2Dto(task).VideoSecondBilling
	require.Equal(t, map[string]any{"billing_mode": "video_seconds", "resolution": "480p", "output_seconds": 4, "output_price_cny": .70}, receipt)
	adminReceipt := TaskModel2AdminDto(task).VideoSecondBilling
	require.Equal(t, "laoli", adminReceipt["provider"])
	require.Equal(t, "private-channel-config", adminReceipt["price_version"])
	require.Nil(t, TaskModel2Dto(&model.Task{}).VideoSecondBilling)

	wanTask := &model.Task{
		TaskID:   "task_wan3_dto",
		Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)),
		Action:   constant.TaskActionImage2Video,
		Status:   model.TaskStatusSuccess,
		Quota:    8505000,
		Properties: model.Properties{
			OriginModelName:   "wan3.0-video",
			UpstreamModelName: "vod/Wan/3.0",
		},
		PrivateData: model.TaskPrivateData{
			WalletMarket:          model.WalletMarketEnterprise,
			OriginalReservedQuota: 12150000,
			BillingState:          model.TaskBillingSettled,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: "wan3.0-video",
				BillingCurrency: "CNY",
				ModelPrice:      0.405,
				GroupRatio:      1,
				PerCallBilling:  true,
			},
		},
		Data: []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"Wan","ModelVersion":"3.0","FileInfos":[{"Category":"Image","Usage":"Reference"},{"Category":"Video","Usage":"Reference"}],"OutputConfig":{"Duration":10,"Resolution":"720P"}},"Output":{"Usage":{"InputSeconds":11,"OutputSeconds":10,"TotalSeconds":21}}}}}`),
	}
	dtoRow := TaskModel2Dto(wanTask)
	require.Nil(t, dtoRow.Data, "enterprise video task still hides raw provider payload")
	require.Equal(t, constant.TaskActionReferenceGenerate, dtoRow.Action)
	require.Equal(t, map[string]any{
		"billing_mode":        "video_seconds",
		"resolution":          "720p",
		"output_seconds":      10.0,
		"input_video_seconds": 11.0,
		"total_seconds":       21.0,
		"currency":            "CNY",
		"output_price_cny":    0.81,
		"settled_amount_cny":  17.01,
	}, dtoRow.VideoSecondBilling)
}
