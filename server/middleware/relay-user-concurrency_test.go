package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func restoreRelayUserConcurrencyTestState(t *testing.T, cfg common.RelayIngressLimitConfig, overrides map[int]int) {
	t.Helper()
	prevCfg := common.GetRelayIngressLimitConfig()
	prevRedis := common.RedisEnabled
	prevStore := fallbackRelayUserConcurrencyStore
	prevStoreFn := currentRelayUserConcurrencyStoreFn
	prevLookup := lookupUserRelayConcurrencyOverride
	prevMaxHold := relayUserConcurrencyMaxHold

	common.RedisEnabled = false
	fallbackRelayUserConcurrencyStore = newMemoryRelayIngressStore()
	currentRelayUserConcurrencyStoreFn = defaultCurrentRelayUserConcurrencyStore
	common.SetRelayIngressLimitConfig(cfg)
	lookupUserRelayConcurrencyOverride = func(userID int) (int, error) {
		if overrides == nil {
			return 0, nil
		}
		return overrides[userID], nil
	}

	t.Cleanup(func() {
		common.SetRelayIngressLimitConfig(prevCfg)
		common.RedisEnabled = prevRedis
		fallbackRelayUserConcurrencyStore = prevStore
		currentRelayUserConcurrencyStoreFn = prevStoreFn
		lookupUserRelayConcurrencyOverride = prevLookup
		relayUserConcurrencyMaxHold = prevMaxHold
	})
}

func waitChanInt(t *testing.T, ch <-chan int, label string) int {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return 0
	}
}

func TestRelayUserConcurrencyLimitSyncIsolationAndOverrides(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      true,
		DefaultMaxConcurrentPerUser: 1,
	}, map[int]int{
		2: 2, // User 2 gets custom override of 2
	})

	started := make(chan int, 4)
	unblock := make(chan struct{})

	router := gin.New()
	router.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-User") {
		case "1":
			c.Set("id", 1)
		case "2":
			c.Set("id", 2)
		}
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/images/generations", func(c *gin.Context) {
		if c.Query("block") == "1" {
			started <- c.GetInt("id")
			<-unblock
		}
		c.Status(http.StatusOK)
	})
	router.GET("/v1/images/jobs/:job_id", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// User 1 holds its 1 default slot.
	u1Codes := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations?block=1", nil)
		req.Header.Set("X-Test-User", "1")
		router.ServeHTTP(rec, req)
		u1Codes <- rec.Code
	}()
	require.Equal(t, 1, waitChanInt(t, started, "user 1 start"))

	// User 1's second concurrent request is rejected with 429 relay-user.
	u1Second := httptest.NewRecorder()
	reqU1Second := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	reqU1Second.Header.Set("X-Test-User", "1")
	router.ServeHTTP(u1Second, reqU1Second)
	require.Equal(t, http.StatusTooManyRequests, u1Second.Code)
	require.Equal(t, "relay-user", u1Second.Header().Get("X-BeefAPI-Limit-Scope"))
	require.Equal(t, "1", u1Second.Header().Get("Retry-After"))
	require.Equal(t, "true", u1Second.Header().Get("x-should-retry"))

	// GET polling by User 1 is never blocked, while spoofing ?Action=CVSync2AsyncGetResult on POST is still blocked.
	u1Poll := httptest.NewRecorder()
	reqU1Poll := httptest.NewRequest(http.MethodGet, "/v1/images/jobs/job_123", nil)
	reqU1Poll.Header.Set("X-Test-User", "1")
	router.ServeHTTP(u1Poll, reqU1Poll)
	require.Equal(t, http.StatusOK, u1Poll.Code)

	u1Spoofed := httptest.NewRecorder()
	reqSpoofed := httptest.NewRequest(http.MethodPost, "/v1/images/generations?Action=CVSync2AsyncGetResult", nil)
	reqSpoofed.Header.Set("X-Test-User", "1")
	router.ServeHTTP(u1Spoofed, reqSpoofed)
	require.Equal(t, http.StatusTooManyRequests, u1Spoofed.Code)
	require.Equal(t, "relay-user", u1Spoofed.Header().Get("X-BeefAPI-Limit-Scope"))

	// User 2 has override=2 and is unaffected by User 1: 2 in-flight succeed, 3rd gets 429.
	u2Codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1/images/generations?block=1", nil)
			req.Header.Set("X-Test-User", "2")
			router.ServeHTTP(rec, req)
			u2Codes <- rec.Code
		}()
	}
	require.Equal(t, 2, waitChanInt(t, started, "user 2 first start"))
	require.Equal(t, 2, waitChanInt(t, started, "user 2 second start"))

	u2Third := httptest.NewRecorder()
	reqU2Third := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	reqU2Third.Header.Set("X-Test-User", "2")
	router.ServeHTTP(u2Third, reqU2Third)
	require.Equal(t, http.StatusTooManyRequests, u2Third.Code)
	require.Equal(t, "relay-user", u2Third.Header().Get("X-BeefAPI-Limit-Scope"))

	close(unblock)
	require.Equal(t, http.StatusOK, waitChanInt(t, u1Codes, "user 1 finish"))
	require.Equal(t, http.StatusOK, waitChanInt(t, u2Codes, "user 2 first finish"))
	require.Equal(t, http.StatusOK, waitChanInt(t, u2Codes, "user 2 second finish"))

	// After release, User 1 can submit again.
	u1After := httptest.NewRecorder()
	reqU1After := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	reqU1After.Header.Set("X-Test-User", "1")
	router.ServeHTTP(u1After, reqU1After)
	require.Equal(t, http.StatusOK, u1After.Code)
}

func TestRelayUserConcurrencyReusesTokenAuthContextSetting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      true,
		DefaultMaxConcurrentPerUser: 1,
	}, nil)

	var fallbackCalls atomic.Int32
	lookupUserRelayConcurrencyOverride = func(userID int) (int, error) {
		fallbackCalls.Add(1)
		return 99, nil
	}

	started := make(chan int, 2)
	unblock := make(chan struct{})

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 55)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{
			RelayMaxConcurrent: 2,
		})
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		if c.Query("block") == "1" {
			started <- 1
			<-unblock
		}
		c.Status(http.StatusOK)
	})

	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions?block=1", nil))
			codes <- rec.Code
		}()
	}
	waitChanInt(t, started, "first context-setting request")
	waitChanInt(t, started, "second context-setting request")

	third := httptest.NewRecorder()
	router.ServeHTTP(third, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusTooManyRequests, third.Code)
	require.EqualValues(t, 0, fallbackCalls.Load(), "must reuse ContextKeyUserSetting without re-querying Redis/DB")

	close(unblock)
	require.Equal(t, http.StatusOK, waitChanInt(t, codes, "first finish"))
	require.Equal(t, http.StatusOK, waitChanInt(t, codes, "second finish"))
}

func TestRelayUserConcurrencyAsyncHandoffViaRealImageSubmissionGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:       true,
		DefaultMaxConcurrentPerUser:  1,
		ManagedImageAsyncConcurrency: 10,
		ImageReceiptSpoolSlots:       10,
	}, nil)

	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	zeroWait := time.Duration(0)
	t.Cleanup(service.SetManagedImageAsyncPoolForTest(10, &zeroWait))

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		_ = sqlDB.Close()
	})
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))

	workerStarted := make(chan int, 1)
	releaseWorker := make(chan struct{})
	var leaseLeaked atomic.Bool

	dispatcher := service.NewManagedImageAsyncDispatcher(func(c *gin.Context) {
		if _, leaked := c.Get(relayUserConcurrencyLeaseKey); leaked {
			leaseLeaked.Store(true)
		}
		workerStarted <- 1
		<-releaseWorker
		c.JSON(http.StatusOK, gin.H{"data": []gin.H{{"url": "https://example.com/out.png"}}})
	})

	router := gin.New()
	router.Use(gin.Recovery(), BodyStorageCleanup())
	router.Use(func(c *gin.Context) {
		c.Set("id", 7)
		common.SetContextKey(c, constant.ContextKeyTokenId, 70)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{})
		c.Set(common.RequestIdKey, "req-"+c.GetHeader("X-Req-Seq"))
		if c.Request.URL.Path == "/v1/media/tasks" {
			c.Set(service.MediaTaskTypeContextKey, "image")
			c.Set(service.MediaTaskRefContextKey, c.GetHeader("Idempotency-Key"))
		}
		if c.GetHeader("X-Replay-Only") == "1" {
			c.Set(imageQuotaReplayOnlyKey, true)
		}
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/media/tasks", imageSubmissionGuard(dispatcher))
	router.POST("/v1/images/generations", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// 1. Async /v1/media/tasks returns 202 immediately (wait=0) while detached worker holds user 7's slot.
	asyncReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"model":"seedream","prompt":"a cat"}`))
	asyncReq.Header.Set("Content-Type", "application/json")
	asyncReq.Header.Set("Idempotency-Key", "mtask_handoff_1")
	asyncReq.Header.Set("X-Req-Seq", "1")
	asyncRec := httptest.NewRecorder()
	router.ServeHTTP(asyncRec, asyncReq)
	require.Equal(t, http.StatusAccepted, asyncRec.Code)
	waitChanInt(t, workerStarted, "detached worker start")
	require.False(t, leaseLeaked.Load(), "lease pointer must never leak into worker context")

	// 2. Sync image request from same user is blocked while detached worker is running.
	syncReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	syncReq.Header.Set("X-Req-Seq", "2")
	syncRec := httptest.NewRecorder()
	router.ServeHTTP(syncRec, syncReq)
	require.Equal(t, http.StatusTooManyRequests, syncRec.Code)
	require.Equal(t, "relay-user", syncRec.Header().Get("X-BeefAPI-Limit-Scope"))

	// 3. Second /v1/media/tasks returns structured media 429 error.
	secondReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"model":"seedream","prompt":"a dog"}`))
	secondReq.Header.Set("Content-Type", "application/json")
	secondReq.Header.Set("Idempotency-Key", "mtask_handoff_2")
	secondReq.Header.Set("X-Req-Seq", "3")
	secondRec := httptest.NewRecorder()
	router.ServeHTTP(secondRec, secondReq)
	require.Equal(t, http.StatusTooManyRequests, secondRec.Code)
	var body struct {
		Error struct {
			Code     string `json:"code"`
			Category string `json:"category"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(secondRec.Body.Bytes(), &body))
	require.Equal(t, "user_concurrency_limit_reached", body.Error.Code)
	require.Equal(t, "rate_limit", body.Error.Category)

	// 4. Quota replay bypasses concurrency limit even while slot is held.
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"model":"seedream","prompt":"a cat"}`))
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set("Idempotency-Key", "mtask_handoff_1")
	replayReq.Header.Set("X-Replay-Only", "1")
	replayReq.Header.Set("X-Req-Seq", "4")
	replayRec := httptest.NewRecorder()
	router.ServeHTTP(replayRec, replayReq)
	require.NotEqual(t, http.StatusTooManyRequests, replayRec.Code)

	// 5. Detached worker finishes and releases slot before WaitManagedImageAsyncDrain returns.
	close(releaseWorker)
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	require.NoError(t, service.WaitManagedImageAsyncDrain(drainCtx))

	afterReq := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	afterReq.Header.Set("X-Req-Seq", "5")
	afterRec := httptest.NewRecorder()
	router.ServeHTTP(afterRec, afterReq)
	require.Equal(t, http.StatusOK, afterRec.Code)
}

func TestRelayUserConcurrencyMaxHoldOnlyCapsHandedOffAsyncLeases(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      true,
		DefaultMaxConcurrentPerUser: 1,
	}, nil)
	relayUserConcurrencyMaxHold = 80 * time.Millisecond

	wsStarted := make(chan int, 1)
	wsRelease := make(chan struct{})
	wsDone := make(chan int, 1)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		if c.GetHeader("X-Test-User") == "89" {
			c.Set("id", 89)
		} else {
			c.Set("id", 88)
		}
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/media/tasks", func(c *gin.Context) {
		if c.Query("hang") == "1" {
			// Simulate a handed-off async worker that hangs and never invokes release.
			_ = handoffRelayUserConcurrencyLease(c)
		}
		c.Status(http.StatusAccepted)
	})
	router.GET("/v1/realtime", func(c *gin.Context) {
		wsStarted <- 1
		<-wsRelease
		c.Status(http.StatusOK)
	})

	// 1. Handed-off async lease IS force-released once relayUserConcurrencyMaxHold expires.
	first := httptest.NewRecorder()
	router.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/v1/media/tasks?hang=1", nil))
	require.Equal(t, http.StatusAccepted, first.Code)

	blocked := httptest.NewRecorder()
	router.ServeHTTP(blocked, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil))
	require.Equal(t, http.StatusTooManyRequests, blocked.Code)

	require.Eventually(t, func() bool {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil))
		return rec.Code == http.StatusAccepted
	}, 2*time.Second, 20*time.Millisecond)

	// 2. Active long-lived WebSocket/sync lease (NOT handed off) stays counted PAST relayUserConcurrencyMaxHold.
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("X-Test-User", "89")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		wsDone <- rec.Code
	}()
	waitChanInt(t, wsStarted, "realtime websocket start")

	time.Sleep(150 * time.Millisecond)
	stillBlocked := httptest.NewRecorder()
	reqBlocked := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", nil)
	reqBlocked.Header.Set("X-Test-User", "89")
	router.ServeHTTP(stillBlocked, reqBlocked)
	require.Equal(t, http.StatusTooManyRequests, stillBlocked.Code, "active WebSocket/sync lease must remain counted past async max-hold")

	close(wsRelease)
	require.Equal(t, http.StatusOK, waitChanInt(t, wsDone, "realtime websocket finish"))
}

type failingAcquireLeaseStore struct {
	err error
}

func (f failingAcquireLeaseStore) TryAcquire(context.Context, string, string, int) (bool, error) {
	return false, f.err
}
func (f failingAcquireLeaseStore) Refresh(context.Context, string, string) error { return nil }
func (f failingAcquireLeaseStore) Release(context.Context, string, string) error { return nil }

func TestRelayUserConcurrencyAbortsOnCanceledRequestContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      true,
		DefaultMaxConcurrentPerUser: 1,
	}, nil)
	currentRelayUserConcurrencyStoreFn = func() relayConcurrencyLeaseStore {
		return failingAcquireLeaseStore{err: context.Canceled}
	}

	var handlerCalled atomic.Bool
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 12)
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		handlerCalled.Store(true)
		c.Status(http.StatusOK)
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.False(t, handlerCalled.Load(), "canceled request must abort without falling back to local memory store")
}

func TestRelayUserConcurrencyDisabledAllowsAll(t *testing.T) {
	gin.SetMode(gin.TestMode)
	restoreRelayUserConcurrencyTestState(t, common.RelayIngressLimitConfig{
		UserConcurrencyEnabled:      false,
		DefaultMaxConcurrentPerUser: 1,
	}, nil)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 9)
		c.Next()
	})
	router.Use(RelayUserConcurrencyLimit())
	router.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil))
	require.Equal(t, http.StatusOK, rec.Code)
}
