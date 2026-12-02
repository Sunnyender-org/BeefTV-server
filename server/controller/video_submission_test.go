package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const videoHTTPSubmitBody = `{"model":"doubao-seedance-2-0-260128","prompt":"cup","seconds":"4"}`

type videoHTTPSubmitEnv struct {
	t          *testing.T
	db         *gorm.DB
	server     *httptest.Server
	calls      atomic.Int32
	status     atomic.Int32
	delay      atomic.Int64
	hold       chan struct{}
	dispatches sync.WaitGroup
}

func setupVideoHTTPSubmit(t *testing.T) *videoHTTPSubmitEnv {
	t.Helper()
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")
	db := setupArtifactControllerTestDB(t)
	oldLog, oldBatch, oldRedis := model.LOG_DB, common.BatchUpdateEnabled, common.RedisEnabled
	model.LOG_DB = db
	common.BatchUpdateEnabled = false
	common.RedisEnabled = false
	t.Cleanup(func() { model.LOG_DB = oldLog; common.BatchUpdateEnabled = oldBatch; common.RedisEnabled = oldRedis })
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.VideoSubmission{}, &model.VideoAdmissionGate{}, &model.VideoReconciliation{}, &model.VideoPoll{}, &model.VideoSubmitPlan{}, &model.Token{}, &model.Channel{}, &model.UserWallet{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 20000000).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, UserId: 1, Key: "synthetic-http-token", SiteScope: model.WalletMarketDomestic, RemainQuota: 20000000, Status: 1}).Error)

	env := &videoHTTPSubmitEnv{t: t, db: db, hold: make(chan struct{})}
	env.status.Store(200)
	close(env.hold)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.calls.Add(1)
		if delay := time.Duration(env.delay.Load()); delay > 0 {
			time.Sleep(delay)
		}
		select {
		case <-env.hold:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(env.status.Load()))
		io.WriteString(w, `{"id":"provider-owned-task","status":"queued"}`)
	}))
	t.Cleanup(upstream.Close)
	ch := model.Channel{Id: 303, Type: constant.ChannelTypeOpenAI, Name: "synthetic-video", Key: "synthetic-provider-key", BaseURL: &upstream.URL, Models: ratio_setting.TokenBoxVideoModel, Group: ratio_setting.TokenBoxVideoGroup, Status: 1}
	require.NoError(t, db.Create(&ch).Error)
	service.InitHttpClient()
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("token_id", 1)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUsingGroup, ratio_setting.TokenBoxVideoGroup)
		common.SetContextKey(c, constant.ContextKeyOriginalModel, ratio_setting.TokenBoxVideoModel)
	})
	handler := func(c *gin.Context) {
		require.Nil(t, middleware.SetupContextForSelectedChannel(c, &ch, ratio_setting.TokenBoxVideoModel))
		RelayTask(c)
	}
	router.POST("/v1/videos", middleware.VideoSubmissionGuard(), handler)
	router.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(), middleware.MediaTaskRelayInput(), handler)
	router.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	env.server = httptest.NewServer(router)
	restoreDispatchObserver := relay.SetVideoSubmitDispatchObserverForTest(func() func() {
		env.dispatches.Add(1)
		return env.dispatches.Done
	})
	t.Cleanup(func() {
		env.server.Close()
		env.dispatches.Wait()
		restoreDispatchObserver()
	})
	return env
}

func (env *videoHTTPSubmitEnv) call(key string) (int, []byte) {
	env.t.Helper()
	req, err := http.NewRequest("POST", env.server.URL+"/v1/videos", bytes.NewBufferString(videoHTTPSubmitBody))
	require.NoError(env.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(env.t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(env.t, err)
	return resp.StatusCode, body
}

func (env *videoHTTPSubmitEnv) waitAccepted(publicID string) *model.Task {
	env.t.Helper()
	var task model.Task
	require.Eventually(env.t, func() bool {
		err := env.db.Where("task_id = ?", publicID).First(&task).Error
		return err == nil && task.Status == model.TaskStatusNotStart && task.PrivateData.UpstreamTaskID != ""
	}, 5*time.Second, 20*time.Millisecond)
	return &task
}

func publicTaskID(t *testing.T, body []byte) string {
	t.Helper()
	var out dto.OpenAIVideo
	require.NoError(t, json.Unmarshal(body, &out))
	require.True(t, strings.HasPrefix(out.ID, "task_"), string(body))
	return out.ID
}

func TestVideoHTTPSubmitReturnsLocalReceiptBeforeUpstream(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	env.delay.Store(int64(400 * time.Millisecond))

	started := time.Now()
	code, body := env.call("video-receipt-before-upstream")
	require.Equal(t, 200, code, string(body))
	require.Less(t, time.Since(started), 250*time.Millisecond, "the caller must not wait for the provider create")
	require.Contains(t, string(body), `"status":"queued"`)
	publicID := publicTaskID(t, body)
	require.Less(t, env.calls.Load(), int32(2))

	task := env.waitAccepted(publicID)
	require.Equal(t, "provider-owned-task", task.PrivateData.UpstreamTaskID)
	require.EqualValues(t, 1, env.calls.Load())
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000-2376000, user.Quota)
	var count int64
	require.NoError(t, env.db.Model(&model.Log{}).Where("billing_key = ?", "video-reserve:"+task.TaskID).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestVideoHTTPSubmitReplaySendsOnce(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	code, body := env.call("video-replay-once")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	env.waitAccepted(publicID)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, replay := env.call("video-replay-once")
			if status != 200 || !bytes.Equal(body, replay) {
				t.Errorf("replay status=%d body=%s", status, replay)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, env.calls.Load())
}

func TestVideoHTTPSubmitDelayedAcceptAfterClientGone(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	env.hold = make(chan struct{})
	env.delay.Store(int64(50 * time.Millisecond))

	code, body := env.call("video-client-gone")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	require.Eventually(t, func() bool { return env.calls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)

	// The caller already has the local receipt and has disconnected. Acceptance
	// still has to finish on the independent dispatch request.
	close(env.hold)
	task := env.waitAccepted(publicID)
	require.Equal(t, "provider-owned-task", task.PrivateData.UpstreamTaskID)
	require.EqualValues(t, 1, env.calls.Load())
}

func TestVideoHTTPSubmitRejectionRefundsOnce(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	env.status.Store(400)
	code, body := env.call("video-rejected-once")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	require.Eventually(t, func() bool {
		var task model.Task
		if err := env.db.Where("task_id = ?", publicID).First(&task).Error; err != nil {
			return false
		}
		return task.Status == model.TaskStatusFailure
	}, 5*time.Second, 20*time.Millisecond)
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000, user.Quota)
	code, _ = env.call("video-rejected-once")
	require.Equal(t, 200, code)
	require.EqualValues(t, 1, env.calls.Load())
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000, user.Quota)
}

func TestVideoHTTPSubmitPreSendProxyFailureRefundsWithoutSending(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	// The acceptance route uses its captured valid channel; dispatch reloads
	// this malformed proxy before attempting any upstream create.
	require.NoError(t, env.db.Model(&model.Channel{}).Where("id = ?", 303).Update("setting", `{"proxy":"unsupported://proxy.invalid"}`).Error)
	code, body := env.call("video-pre-send-refund")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	require.Eventually(t, func() bool {
		var task model.Task
		return env.db.Where("task_id = ?", publicID).First(&task).Error == nil && task.Status == model.TaskStatusFailure
	}, 5*time.Second, 20*time.Millisecond)
	require.Zero(t, env.calls.Load())
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000, user.Quota)
	code, _ = env.call("video-pre-send-refund")
	require.Equal(t, 200, code)
	require.Zero(t, env.calls.Load())
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000, user.Quota)
}

func TestVideoHTTPSubmitUnknownStaysReconciling(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	env.status.Store(500)
	code, body := env.call("video-unknown-once")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	require.Eventually(t, func() bool {
		var task model.Task
		if err := env.db.Where("task_id = ?", publicID).First(&task).Error; err != nil {
			return false
		}
		return task.Status == model.TaskStatusReconciling
	}, 5*time.Second, 20*time.Millisecond)
	var user model.User
	require.NoError(t, env.db.First(&user, 1).Error)
	require.Equal(t, 20000000-2376000, user.Quota)
	code, _ = env.call("video-unknown-once")
	require.Equal(t, 200, code)
	require.EqualValues(t, 1, env.calls.Load())
}

func TestVideoHTTPSubmitRestartUncertainNeverResubmits(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	env.hold = make(chan struct{})
	code, body := env.call("video-restart-uncertain")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	require.Eventually(t, func() bool { return env.calls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	var task model.Task
	require.NoError(t, env.db.Where("task_id = ?", publicID).First(&task).Error)

	relay.DispatchReservedVideoSubmit(context.Background(), task.ID)

	close(env.hold)
	accepted := env.waitAccepted(publicID)
	require.Equal(t, "provider-owned-task", accepted.PrivateData.UpstreamTaskID)
	require.EqualValues(t, 1, env.calls.Load())
	_, result, err := model.RecoverStaleVideoSubmission(context.Background(), accepted.ID, time.Now().Unix())
	require.NoError(t, err)
	require.False(t, result.Won)
	require.EqualValues(t, 1, env.calls.Load())
}

func TestVideoHTTPSubmitAcceptanceWriteFailureKeepsUpstreamID(t *testing.T) {
	env := setupVideoHTTPSubmit(t)
	callback := "test:video-acceptance-write-failure"
	require.NoError(t, env.db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if task, ok := tx.Statement.Dest.(*model.Task); ok && task.Status == model.TaskStatusNotStart && task.PrivateData.UpstreamTaskID != "" {
			tx.AddError(errors.New("injected acceptance write failure"))
		}
	}))
	t.Cleanup(func() {
		env.dispatches.Wait()
		_ = env.db.Callback().Update().Remove(callback)
	})
	code, body := env.call("video-parsed-unknown")
	require.Equal(t, 200, code, string(body))
	publicID := publicTaskID(t, body)
	var unknown model.Task
	require.Eventually(t, func() bool {
		if err := env.db.Where("task_id = ?", publicID).First(&unknown).Error; err != nil {
			return false
		}
		return unknown.Status == model.TaskStatusReconciling && unknown.PrivateData.UpstreamTaskID == "provider-owned-task"
	}, 5*time.Second, 20*time.Millisecond)
	env.dispatches.Wait()
	require.NoError(t, env.db.Callback().Update().Remove(callback))
	resumed, _, err := model.ReconcileVideoTask(context.Background(), unknown.TaskID, unknown.PrivateData.UpstreamTaskID, "Verified mock provider accepted the original request.", 1, false)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusNotStart, resumed.Status)
	require.EqualValues(t, 1, env.calls.Load())
}

func TestVideoHTTPSubmitQueuesWhenDispatchSlotsFull(t *testing.T) {
	t.Setenv("VIDEO_SUBMIT_DISPATCH_CONCURRENCY", "1")
	env := setupVideoHTTPSubmit(t)
	env.hold = make(chan struct{})

	code, firstBody := env.call("video-slot-one")
	require.Equal(t, 200, code, string(firstBody))
	firstID := publicTaskID(t, firstBody)
	require.Eventually(t, func() bool { return env.calls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)

	code, secondBody := env.call("video-slot-two")
	require.Equal(t, 200, code, string(secondBody))
	secondID := publicTaskID(t, secondBody)
	require.NotEqual(t, firstID, secondID)
	require.EqualValues(t, 1, env.calls.Load(), "the second receipt must not wait for a dispatch slot")

	var second model.Task
	require.NoError(t, env.db.Where("task_id = ?", secondID).First(&second).Error)
	var plan model.VideoSubmitPlan
	require.NoError(t, env.db.First(&plan, "task_id = ?", second.ID).Error)
	require.Zero(t, plan.DispatchedAt, "the overflow plan stays queued")

	close(env.hold)
	env.waitAccepted(firstID)
	env.waitAccepted(secondID)
	require.EqualValues(t, 2, env.calls.Load())
}

func TestVideoHTTPSubmitCapacityOptional(t *testing.T) {
	if os.Getenv("VIDEO_SUBMIT_CAPACITY_TEST") != "1" {
		t.Skip("set VIDEO_SUBMIT_CAPACITY_TEST=1 to run the optional pressure check")
	}
	env := setupVideoHTTPSubmit(t)
	prevCfg := common.GetRelayIngressLimitConfig()
	t.Cleanup(func() { common.SetRelayIngressLimitConfig(prevCfg) })
	cfg := prevCfg
	cfg.VideoInflightGlobalLimit = 0
	common.SetRelayIngressLimitConfig(cfg)
	t.Setenv("VIDEO_INFLIGHT_GLOBAL_LIMIT", "0")
	for _, n := range []int{100, 300} {
		require.NoError(t, env.db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 1000000000).Error)
		require.NoError(t, env.db.Model(&model.Token{}).Where("id = ?", 1).Update("remain_quota", 1000000000).Error)
		before := env.calls.Load()
		latency := make([]int64, n)
		var successes atomic.Int32
		var wg sync.WaitGroup
		started := time.Now()
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				begin := time.Now()
				code, _ := env.call(fmt.Sprintf("video-pressure-%d-%04d", n, i))
				latency[i] = time.Since(begin).Milliseconds()
				if code == 200 {
					successes.Add(1)
				} else {
					t.Errorf("pressure HTTP %d", code)
				}
			}(i)
		}
		wg.Wait()
		sort.Slice(latency, func(i, j int) bool { return latency[i] < latency[j] })
		require.EqualValues(t, n, successes.Load())
		require.Eventually(t, func() bool { return env.calls.Load()-before == int32(n) }, 15*time.Second, 20*time.Millisecond)
		t.Logf("HTTP_SUBMIT_PRESSURE requests=%d accepted=%d seconds=%.3f p95_ms=%d", n, successes.Load(), time.Since(started).Seconds(), latency[(n*95/100)-1])
	}
}
