package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupMediaCancelTestEnv(t *testing.T) (*gin.Engine, service.MediaTaskCaller, *model.UserWallet) {
	t.Helper()
	prevRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = prevRedis })
	service.ResetMediaTaskNotFoundGuardForTest()
	t.Cleanup(service.ResetMediaTaskNotFoundGuardForTest)
	service.InitHttpClient()

	db := setupBeefTVControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{},
		&model.Task{}, &model.Log{}, &model.VideoSubmission{}, &model.VideoBatch{},
		&model.VideoSubmitPlan{}, &model.ImageSubmission{}, &model.DesktopAuthDevice{},
		&model.VideoDelivery{}, &model.COSObjectLease{},
	))

	owner := service.MediaTaskCaller{UserID: 71, TokenID: 701, Market: model.WalletMarketEnterprise}
	require.NoError(t, db.Create(&model.User{Id: owner.UserID, Username: "cancel-owner", Status: 1, Quota: 0}).Error)
	wallet := &model.UserWallet{UserID: owner.UserID, Market: owner.Market, Quota: 1000000}
	require.NoError(t, db.Create(wallet).Error)
	require.NoError(t, db.Create(&model.Token{Id: owner.TokenID, UserId: owner.UserID, Key: "sk-cancel-owner", Status: 1, RemainQuota: 1000000}).Error)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", owner.UserID)
		c.Set("token_id", owner.TokenID)
		c.Set("token_site_scope", owner.Market)
	})
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	r.POST("/v1/media/tasks/*task_ref", CancelMediaTask)
	return r, owner, wallet
}

func TestCancelMediaTaskParkedReservoirPlanRefundsOnceAndBlocksDispatch(t *testing.T) {
	r, owner, _ := setupMediaCancelTestEnv(t)

	ref := "a/b%2F+?#"
	subID := service.VideoSubmissionIdentity(owner, ref)
	task := model.Task{
		TaskID:   "task_cancel_parked_01",
		Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId:   owner.UserID,
		Status:   model.TaskStatusSubmitting,
		Quota:    250000,
		Properties: model.Properties{
			OriginModelName:   ratio_setting.FalH3BeefTVModel,
			UpstreamModelName: ratio_setting.FalH3BeefTVModel,
		},
		PrivateData: model.TaskPrivateData{
			TokenId:               owner.TokenID,
			WalletMarket:          owner.Market,
			MediaProtocol:         service.ManagedMediaProtocolV1,
			VideoSubmissionID:     subID,
			OriginalReservedQuota: 250000,
		},
	}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: subID, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: task.ID, PublicTaskID: task.TaskID, State: "accepted", RequestedCount: 1, ReservedQuota: 250000,
	}).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: subID, UserID: owner.UserID, TokenID: owner.TokenID,
		Market: owner.Market, ChannelID: 533, ModelName: ratio_setting.FalH3BeefTVModel,
		Attempt: 0, DispatchedAt: 0, CreatedAt: time.Now().Unix(),
	}).Error)

	cancelURL := "/v1/media/tasks/" + url.PathEscape(ref) + "/cancel?media_type=video"
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodPost, cancelURL, nil))
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())

	var proj dto.MediaTaskProjection
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &proj))
	require.Equal(t, ref, proj.TaskRef)
	require.Equal(t, "video", proj.MediaType)
	require.Equal(t, "failed", proj.Status)
	require.Equal(t, "failed", proj.UsageState)
	require.Equal(t, model.TaskBillingRefunded, proj.BillingState)

	// Wallet received exact +250000 refund once.
	var wallet model.UserWallet
	require.NoError(t, model.DB.Where("user_id = ? AND market = ?", owner.UserID, owner.Market).First(&wallet).Error)
	require.Equal(t, 1250000, wallet.Quota)

	// Dispatcher can no longer claim the cancelled plan.
	claimed, _, _, err := model.ClaimVideoSubmitPlan(context.Background(), task.ID)
	require.NoError(t, err)
	require.False(t, claimed)

	// Second cancel is idempotent and must NOT refund twice.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, cancelURL, nil))
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	require.NoError(t, model.DB.Where("user_id = ? AND market = ?", owner.UserID, owner.Market).First(&wallet).Error)
	require.Equal(t, 1250000, wallet.Quota)
}

func TestCancelMediaTaskSelfHostedFalQueuedRefundsAndInProgressReturns202(t *testing.T) {
	r, owner, _ := setupMediaCancelTestEnv(t)

	var statusReply atomic.Value
	statusReply.Store("CANCELLED")
	var putCalls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodPut && strings.HasSuffix(req.URL.Path, "/cancel") {
			putCalls.Add(1)
			// Mimic h3_gateway.py returning CANCELLATION_REQUESTED on PUT /cancel.
			_, _ = w.Write([]byte(`{"request_id":"h3_queued_01","status":"CANCELLATION_REQUESTED","success":true}`))
			return
		}
		if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/status") {
			_, _ = w.Write([]byte(`{"request_id":"h3_queued_01","status":"` + statusReply.Load().(string) + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer gw.Close()

	baseURL := gw.URL
	ch := &model.Channel{Id: 533, Type: constant.ChannelTypeFal, Name: "selfhosted-h3", Key: "gw-secret", BaseURL: &baseURL, Status: 1}
	require.NoError(t, model.DB.Create(ch).Error)

	// 1. Queued H3 task: PUT /cancel + GET /status=CANCELLED -> 200 OK + atomic refund
	ref1 := "ref-fal-queued-1"
	sub1 := service.VideoSubmissionIdentity(owner, ref1)
	t1 := model.Task{
		TaskID: "task_fal_queued_01", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId: owner.UserID, ChannelId: ch.Id, Status: model.TaskStatusSubmitted, Quota: 150000,
		Properties: model.Properties{OriginModelName: ratio_setting.FalH3BeefTVModel, UpstreamModelName: ratio_setting.FalH3BeefTVModel},
		PrivateData: model.TaskPrivateData{
			TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1,
			VideoSubmissionID: sub1, UpstreamTaskID: "h3_queued_01", OriginalReservedQuota: 150000,
		},
	}
	require.NoError(t, model.DB.Create(&t1).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: sub1, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: t1.ID, PublicTaskID: t1.TaskID, State: "accepted", RequestedCount: 1, ReservedQuota: 150000,
	}).Error)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/"+ref1+"/cancel?media_type=video", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.EqualValues(t, 1, putCalls.Load())
	var proj dto.MediaTaskProjection
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &proj))
	require.Equal(t, "failed", proj.Status)
	require.Equal(t, "failed", proj.UsageState)
	require.Equal(t, model.TaskBillingRefunded, proj.BillingState)

	var wallet model.UserWallet
	require.NoError(t, model.DB.Where("user_id = ? AND market = ?", owner.UserID, owner.Market).First(&wallet).Error)
	require.Equal(t, 1150000, wallet.Quota)

	// 2. Running H3 task: GET /status=IN_PROGRESS -> 202 Accepted, NO refund
	statusReply.Store("IN_PROGRESS")
	ref2 := "ref-fal-running-2"
	sub2 := service.VideoSubmissionIdentity(owner, ref2)
	t2 := model.Task{
		TaskID: "task_fal_running_02", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId: owner.UserID, ChannelId: ch.Id, Status: model.TaskStatusInProgress, Quota: 200000,
		Properties: model.Properties{OriginModelName: ratio_setting.FalH3BeefTVModel, UpstreamModelName: ratio_setting.FalH3BeefTVModel},
		PrivateData: model.TaskPrivateData{
			TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1,
			VideoSubmissionID: sub2, UpstreamTaskID: "h3_queued_01", OriginalReservedQuota: 200000,
		},
	}
	require.NoError(t, model.DB.Create(&t2).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: sub2, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: t2.ID, PublicTaskID: t2.TaskID, State: "accepted", RequestedCount: 1, ReservedQuota: 200000,
	}).Error)

	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/"+ref2+"/cancel?media_type=video", nil))
	require.Equal(t, http.StatusAccepted, w2.Code, w2.Body.String())
	require.NoError(t, model.DB.Where("user_id = ? AND market = ?", owner.UserID, owner.Market).First(&wallet).Error)
	require.Equal(t, 1150000, wallet.Quota)
}

func TestCancelMediaTaskRejectsCompletedImageAndUnsupportedProvider(t *testing.T) {
	r, owner, _ := setupMediaCancelTestEnv(t)

	// Completed task -> 409 media_task_already_completed
	refDone := "ref-completed-1"
	subDone := service.VideoSubmissionIdentity(owner, refDone)
	tDone := model.Task{
		TaskID: "task_done_01", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId: owner.UserID, Status: model.TaskStatusSuccess, Quota: 100000,
		Properties:  model.Properties{OriginModelName: ratio_setting.FalH3BeefTVModel},
		PrivateData: model.TaskPrivateData{TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1, VideoSubmissionID: subDone, BillingState: model.TaskBillingSettled},
	}
	require.NoError(t, model.DB.Create(&tDone).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: subDone, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: tDone.ID, PublicTaskID: tDone.TaskID, State: "accepted", RequestedCount: 1,
	}).Error)

	wDone := httptest.NewRecorder()
	r.ServeHTTP(wDone, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/"+refDone+"/cancel?media_type=video", nil))
	require.Equal(t, http.StatusConflict, wDone.Code, wDone.Body.String())
	require.Contains(t, wDone.Body.String(), "media_task_already_completed")

	// Image media_type -> 409 media_task_not_cancellable
	wImg := httptest.NewRecorder()
	r.ServeHTTP(wImg, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/some-img/cancel?media_type=image", nil))
	require.Equal(t, http.StatusConflict, wImg.Code, wImg.Body.String())
	require.Contains(t, wImg.Body.String(), "media_task_not_cancellable")

	// Non-/cancel action -> 404
	wOther := httptest.NewRecorder()
	r.ServeHTTP(wOther, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/some-ref/recover", nil))
	require.Equal(t, http.StatusNotFound, wOther.Code)
}

func TestCancelMediaTaskCrossKeyCrossUserIsolationAndConcurrentClaimRace(t *testing.T) {
	r, owner, _ := setupMediaCancelTestEnv(t)

	// 1. Cross-key / cross-user / cross-market caller cannot cancel owner's task.
	ref := "ref-isolated-01"
	subID := service.VideoSubmissionIdentity(owner, ref)
	task := model.Task{
		TaskID: "task_iso_01", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId: owner.UserID, Status: model.TaskStatusSubmitting, Quota: 100000,
		Properties: model.Properties{OriginModelName: ratio_setting.FalH3BeefTVModel},
		PrivateData: model.TaskPrivateData{
			TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1,
			VideoSubmissionID: subID, OriginalReservedQuota: 100000,
		},
	}
	require.NoError(t, model.DB.Create(&task).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: subID, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: task.ID, PublicTaskID: task.TaskID, State: "accepted", RequestedCount: 1, ReservedQuota: 100000,
	}).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmitPlan{
		TaskID: task.ID, SubmissionID: subID, UserID: owner.UserID, TokenID: owner.TokenID,
		Market: owner.Market, ChannelID: 533, ModelName: ratio_setting.FalH3BeefTVModel,
		Attempt: 0, DispatchedAt: 0, CreatedAt: time.Now().Unix(),
	}).Error)

	for _, intruder := range []service.MediaTaskCaller{
		{UserID: owner.UserID, TokenID: owner.TokenID + 1, Market: owner.Market},         // different API key
		{UserID: owner.UserID + 1, TokenID: owner.TokenID + 2, Market: owner.Market},     // different user
		{UserID: owner.UserID, TokenID: owner.TokenID, Market: model.WalletMarketGlobal}, // different market
	} {
		intruderRouter := gin.New()
		intruderRouter.Use(func(c *gin.Context) {
			c.Set("id", intruder.UserID)
			c.Set("token_id", intruder.TokenID)
			c.Set("token_site_scope", intruder.Market)
		})
		intruderRouter.POST("/v1/media/tasks/*task_ref", CancelMediaTask)
		w := httptest.NewRecorder()
		intruderRouter.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/"+ref+"/cancel", nil))
		require.Equal(t, http.StatusNotFound, w.Code, "intruder %+v should get 404, got %s", intruder, w.Body.String())
	}
	var wallet model.UserWallet
	require.NoError(t, model.DB.Where("user_id = ? AND market = ?", owner.UserID, owner.Market).First(&wallet).Error)
	require.Equal(t, 1000000, wallet.Quota)

	// 2. Concurrent ClaimVideoSubmitPlan vs CancelQueuedVideoSubmitPlan: exactly 1 winner.
	var claimWon, cancelWon atomic.Bool
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		ok, _, _, _ := model.ClaimVideoSubmitPlan(context.Background(), task.ID)
		claimWon.Store(ok)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, res, _ := model.CancelQueuedVideoSubmitPlan(context.Background(), task.ID, "race cancel")
		cancelWon.Store(res.Won)
	}()
	close(start)
	wg.Wait()
	require.NotEqual(t, claimWon.Load(), cancelWon.Load(), "exactly one of claim(%v) or cancel(%v) must win", claimWon.Load(), cancelWon.Load())

	// 3. FAL PUT /cancel 400 + GET /status IN_PROGRESS -> 409 media_task_not_cancellable (not 502).
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodPut && strings.HasSuffix(req.URL.Path, "/cancel") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"detail":"already in progress"}`))
			return
		}
		_, _ = w.Write([]byte(`{"request_id":"h3_busy_01","status":"IN_PROGRESS"}`))
	}))
	defer gw.Close()
	baseURL := gw.URL
	ch := &model.Channel{Id: 534, Type: constant.ChannelTypeFal, Name: "selfhosted-h3-busy", Key: "gw-secret", BaseURL: &baseURL, Status: 1}
	require.NoError(t, model.DB.Create(ch).Error)

	refBusy := "ref-fal-busy-409"
	subBusy := service.VideoSubmissionIdentity(owner, refBusy)
	tBusy := model.Task{
		TaskID: "task_fal_busy_01", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeFal)),
		UserId: owner.UserID, ChannelId: ch.Id, Status: model.TaskStatusInProgress, Quota: 150000,
		Properties: model.Properties{OriginModelName: ratio_setting.FalH3BeefTVModel, UpstreamModelName: ratio_setting.FalH3BeefTVModel},
		PrivateData: model.TaskPrivateData{
			TokenId: owner.TokenID, WalletMarket: owner.Market, MediaProtocol: service.ManagedMediaProtocolV1,
			VideoSubmissionID: subBusy, UpstreamTaskID: "h3_busy_01", OriginalReservedQuota: 150000,
		},
	}
	require.NoError(t, model.DB.Create(&tBusy).Error)
	require.NoError(t, model.DB.Create(&model.VideoSubmission{
		ID: subBusy, UserID: owner.UserID, TokenID: owner.TokenID, Market: owner.Market,
		TaskID: tBusy.ID, PublicTaskID: tBusy.TaskID, State: "accepted", RequestedCount: 1, ReservedQuota: 150000,
	}).Error)

	wBusy := httptest.NewRecorder()
	r.ServeHTTP(wBusy, httptest.NewRequest(http.MethodPost, "/v1/media/tasks/"+refBusy+"/cancel?media_type=video", nil))
	require.Equal(t, http.StatusConflict, wBusy.Code, wBusy.Body.String())
	require.Contains(t, wBusy.Body.String(), "media_task_not_cancellable")
}
