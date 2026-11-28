package controller

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/QuantumNous/new-api/pkg/imagefetch"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

type asyncImageFakeCOSAPI struct {
	mu        sync.RWMutex
	acceptAll bool
	objects   map[string]struct {
		size        int64
		contentType string
	}
}

func (a *asyncImageFakeCOSAPI) PutObject(_ context.Context, params *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	var body []byte
	if params.Body != nil {
		body, _ = io.ReadAll(params.Body)
	}
	a.mu.Lock()
	if a.objects == nil {
		a.objects = map[string]struct {
			size        int64
			contentType string
		}{}
	}
	a.objects[aws.ToString(params.Key)] = struct {
		size        int64
		contentType string
	}{
		size:        int64(len(body)),
		contentType: aws.ToString(params.ContentType),
	}
	a.mu.Unlock()
	return &s3.PutObjectOutput{}, nil
}

func (a *asyncImageFakeCOSAPI) GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	return &s3.GetObjectOutput{Body: io.NopCloser(strings.NewReader(""))}, nil
}

func (a *asyncImageFakeCOSAPI) DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	return &s3.DeleteObjectOutput{}, nil
}

func (a *asyncImageFakeCOSAPI) CopyObject(context.Context, *s3.CopyObjectInput, ...func(*s3.Options)) (*s3.CopyObjectOutput, error) {
	return &s3.CopyObjectOutput{}, nil
}

func (a *asyncImageFakeCOSAPI) HeadObject(_ context.Context, params *s3.HeadObjectInput, _ ...func(*s3.Options)) (*s3.HeadObjectOutput, error) {
	a.mu.RLock()
	meta, ok := a.objects[aws.ToString(params.Key)]
	acceptAll := a.acceptAll
	a.mu.RUnlock()
	if !ok {
		if acceptAll {
			return &s3.HeadObjectOutput{
				ContentLength: aws.Int64(1234),
				ContentType:   aws.String("image/png"),
			}, nil
		}
		return nil, context.DeadlineExceeded
	}
	return &s3.HeadObjectOutput{
		ContentLength: aws.Int64(meta.size),
		ContentType:   aws.String(meta.contentType),
	}, nil
}

func setupManagedAsyncImageTestRouter(t *testing.T, downstream gin.HandlerFunc) (*gin.Engine, *gorm.DB, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	prevDB := model.DB
	prevServerAddr := system_setting.ServerAddress
	t.Cleanup(func() {
		model.DB = prevDB
		system_setting.ServerAddress = prevServerAddr
	})

	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/managed-async-image.db"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}, &model.ImageTransfer{}, &model.Task{}, &model.VideoPoll{}, &model.MediaWebhookDelivery{}))
	model.DB = db

	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))
	system_setting.ServerAddress = "https://beeftv.app"
	t.Setenv("IMAGE_RECEIPT_LOCAL_FALLBACK", "true")
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid")

	ring, err := service.NewDeliveryKeyringForTest([]byte(strings.Repeat("A", 32)), nil)
	require.NoError(t, err)
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:            service.ImageDeliveryModeCOSRedirect,
		Keyring:         ring,
		DeliveryBaseURL: "https://delivery.example.invalid",
	})))

	cosObjID := []byte(strings.Repeat("B", 16))
	cosKey, err := service.BuildCOSObjectKey(service.ObjectKindTransientImage, cosObjID)
	require.NoError(t, err)
	fakeCOS := &asyncImageFakeCOSAPI{
		objects: map[string]struct {
			size        int64
			contentType string
		}{
			cosKey: {size: 1234, contentType: "image/png"},
		},
	}
	cosStore := &service.COSObjectStore{
		R2ObjectStore: service.NewR2ObjectStoreWithClients(fakeCOS, nil, service.ObjectStorageSettings{
			Bucket:          "owned-12345678",
			Keyring:         ring,
			DeliveryBaseURL: "https://delivery.example.invalid",
		}),
	}
	t.Cleanup(service.SetCOSObjectStoreForTest(cosStore))

	token, err := service.EncodeProxyV2Token(ring, service.ProxyV2Claims{
		Namespace:    "openai_image",
		Kind:         service.ObjectKindTransientImage,
		ObjectID:     cosObjID,
		Expiry:       time.Now().Add(time.Hour),
		DigestPrefix: make([]byte, 8),
		COS:          true,
	})
	require.NoError(t, err)
	proxyURL := "https://beeftv.app/v1/images/proxy?t=" + url.QueryEscape(token)

	dispatcher := service.NewManagedImageAsyncDispatcher(
		middleware.MediaTaskRelayInput(),
		downstream,
	)

	r := gin.New()
	r.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 42)
		c.Set("token_id", 99)
		c.Set("token_site_scope", model.WalletMarketEnterprise)
		c.Set(common.RequestIdKey, "req-"+t.Name())
		common.SetContextKey(c, constant.ContextKeyUserId, 42)
		common.SetContextKey(c, constant.ContextKeyTokenId, 99)
		c.Next()
	})
	r.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(dispatcher))
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)
	return r, db, proxyURL
}

func TestManagedSyncImageShortWaitAutoAsyncAndExplicitAsync(t *testing.T) {
	shortWait := 250 * time.Millisecond
	restorePool := service.SetManagedImageAsyncPoolForTest(4, &shortWait)
	defer restorePool()

	unblockSlow := make(chan struct{})
	slowEntered := make(chan struct{}, 2)
	var workerErr atomic.Pointer[error]
	var proxyURL string
	r, _, seededURL := setupManagedAsyncImageTestRouter(t, func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			workerErr.Store(&err)
			c.Status(http.StatusInternalServerError)
			return
		}
		if gjson.GetBytes(body, "async").Exists() {
			leakErr := errors.New("async flag leaked upstream")
			workerErr.Store(&leakErr)
			c.Status(http.StatusBadRequest)
			return
		}
		prompt := gjson.GetBytes(body, "prompt").String()
		if prompt == "slow-sync-image" || prompt == "explicit-async-image" {
			slowEntered <- struct{}{}
			<-unblockSlow
		}
		if prompt == "panic-sync-image" {
			panic("simulated adapter panic")
		}
		c.JSON(http.StatusOK, gin.H{
			"created": 1795668000,
			"model":   "dola-seedream-5-5-261028",
			"data":    []gin.H{{"url": proxyURL, "size": "1024x1024", "output_format": "png"}},
			"usage":   gin.H{"generated_images": 1, "total_tokens": 4096},
		})
	})
	proxyURL = seededURL

	post := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	get := func(taskRef string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(taskRef)+"?media_type=image", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 1. Fast sync upstream completes inside short-wait window.
	fastRes := post(`{"task_ref":"std-b-fast","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"fast-sync-image"}}`)
	require.Equal(t, http.StatusAccepted, fastRes.Code, fastRes.Body.String())
	require.Equal(t, "completed", gjson.Get(fastRes.Body.String(), "status").String())
	require.Equal(t, "1024x1024", gjson.Get(fastRes.Body.String(), "outputs.0.metadata.size").String())
	require.Equal(t, int64(4096), gjson.Get(fastRes.Body.String(), "usage.total_tokens").Int())

	// 2. Slow sync upstream exceeds short-wait -> returns 202 in_progress while upstream is still blocked.
	slowRes := post(`{"task_ref":"std-b-slow","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"slow-sync-image"}}`)
	require.Equal(t, http.StatusAccepted, slowRes.Code, slowRes.Body.String())
	require.Equal(t, "in_progress", gjson.Get(slowRes.Body.String(), "status").String())
	require.Empty(t, gjson.Get(slowRes.Body.String(), "outputs").Array())

	// 3. Explicit async:true returns 202 in_progress immediately even with a long short-wait (3s).
	longShortWait := 3 * time.Second
	restoreLongWait := service.SetManagedImageAsyncPoolForTest(4, &longShortWait)
	start := time.Now()
	asyncRes := post(`{"task_ref":"std-b-explicit-async","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"explicit-async-image"}}`)
	elapsed := time.Since(start)
	restoreLongWait()
	require.Equal(t, http.StatusAccepted, asyncRes.Code, asyncRes.Body.String())
	require.Equal(t, "in_progress", gjson.Get(asyncRes.Body.String(), "status").String())
	require.Less(t, elapsed, 2*time.Second, "async:true must return before 3s short-wait")

	// 4. Panic inside detached worker is recovered and returns 409 image_result_unknown without crashing.
	panicRes := post(`{"task_ref":"std-b-panic","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"panic-sync-image"}}`)
	require.Equal(t, http.StatusConflict, panicRes.Code, panicRes.Body.String())
	require.Equal(t, "image_result_unknown", gjson.Get(panicRes.Body.String(), "error.code").String())

	// Both slow upstream workers are still active before unblock.
	<-slowEntered
	<-slowEntered
	midSlow := get("std-b-slow")
	require.Equal(t, http.StatusOK, midSlow.Code)
	require.Equal(t, "in_progress", gjson.Get(midSlow.Body.String(), "status").String())

	close(unblockSlow)
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.Nil(t, workerErr.Load())

	for _, ref := range []string{"std-b-slow", "std-b-explicit-async"} {
		done := get(ref)
		require.Equal(t, http.StatusOK, done.Code, done.Body.String())
		require.Equal(t, "completed", gjson.Get(done.Body.String(), "status").String(), done.Body.String())
		require.Len(t, gjson.Get(done.Body.String(), "outputs").Array(), 1)
		require.Equal(t, "1024x1024", gjson.Get(done.Body.String(), "outputs.0.metadata.size").String())
	}
}

func TestManagedSyncImageCapacityBackpressureAndDrainReleaseClaim(t *testing.T) {
	shortWait := 200 * time.Millisecond
	restorePool := service.SetManagedImageAsyncPoolForTest(1, &shortWait)
	defer restorePool()

	started := make(chan struct{}, 1)
	releaseUpstream := make(chan struct{})
	var proxyURL string
	var runs atomic.Int32

	r, _, seededURL := setupManagedAsyncImageTestRouter(t, func(c *gin.Context) {
		n := runs.Add(1)
		if n == 1 {
			started <- struct{}{}
			<-releaseUpstream
		}
		c.JSON(http.StatusOK, gin.H{
			"created": 1795668000,
			"model":   "dola-seedream-5-5-261028",
			"data":    []gin.H{{"url": proxyURL, "size": "1024x1024"}},
		})
	})
	proxyURL = seededURL

	post := func(taskRef string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"task_ref":"`+taskRef+`","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"cap-test"}}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	first := post("cap-slot-1")
	require.Equal(t, http.StatusAccepted, first.Code, first.Body.String())
	<-started

	// Replay of existing task_ref must STILL succeed even while pool is saturated.
	replay := post("cap-slot-1")
	require.Equal(t, http.StatusAccepted, replay.Code, replay.Body.String())
	require.Equal(t, "in_progress", gjson.Get(replay.Body.String(), "status").String())

	// Second distinct task hits 429 and releases its pre-dispatch claim.
	over := post("cap-slot-2")
	require.Equal(t, http.StatusTooManyRequests, over.Code, over.Body.String())
	require.Equal(t, "media_image_capacity_reached", gjson.Get(over.Body.String(), "error.code").String())
	require.Equal(t, "true", over.Header().Get("x-should-retry"))
	require.Equal(t, "3", over.Header().Get("Retry-After"))

	close(releaseUpstream)
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)

	retry := post("cap-slot-2")
	require.Equal(t, http.StatusAccepted, retry.Code, retry.Body.String())
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.EqualValues(t, 2, runs.Load())

	service.BeginManagedImageAsyncDrain()
	draining := post("cap-slot-3")
	require.Equal(t, http.StatusServiceUnavailable, draining.Code, draining.Body.String())
	require.Equal(t, "media_service_draining", gjson.Get(draining.Body.String(), "error.code").String())
	require.Equal(t, "true", draining.Header().Get("x-should-retry"))
}

func TestManagedSyncImageWebhookImmediate202DeliveryAndPanicActivation(t *testing.T) {
	shortWait := 3 * time.Second
	restorePool := service.SetManagedImageAsyncPoolForTest(4, &shortWait)
	defer restorePool()

	var receivedMu sync.Mutex
	var receivedEvent, receivedSig, receivedTS string
	var receivedBody []byte
	deliveredCh := make(chan struct{}, 1)

	webhookSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		receivedMu.Lock()
		receivedEvent = r.Header.Get("X-Webhook-Event")
		receivedSig = r.Header.Get("X-Webhook-Signature")
		receivedTS = r.Header.Get("X-Webhook-Timestamp")
		receivedBody = body
		receivedMu.Unlock()
		w.WriteHeader(http.StatusOK)
		select {
		case deliveredCh <- struct{}{}:
		default:
		}
	}))
	defer webhookSrv.Close()

	parsedWebhook, err := url.Parse(webhookSrv.URL)
	require.NoError(t, err)
	testAddr := parsedWebhook.Host
	restoreNet := service.SetMediaWebhookNetworkForTest(imagefetch.Network{
		LookupIPAddr: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, testAddr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	})
	defer restoreNet()

	unblockUpstream := make(chan struct{})
	var proxyURL string
	r, db, seededURL := setupManagedAsyncImageTestRouter(t, func(c *gin.Context) {
		body, _ := io.ReadAll(c.Request.Body)
		if gjson.GetBytes(body, "prompt").String() == "panic-webhook" {
			panic("simulated webhook worker panic")
		}
		<-unblockUpstream
		c.JSON(http.StatusOK, gin.H{
			"created": 1795668001,
			"model":   "dola-seedream-5-5-261028",
			"data":    []gin.H{{"url": proxyURL, "size": "1024x1024"}},
		})
	})
	proxyURL = seededURL

	prevMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = prevMaster })
	stopWebhook := service.StartMediaWebhookWorker()
	defer stopWebhook()

	secret := "whsec_async_image_test_secret_123"
	payload := `{"task_ref":"wh-sync-img-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"sunset"},"webhook":{"url":"https://hooks.example.com/media","secret":"` + secret + `"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	require.Equal(t, http.StatusAccepted, res.Code, res.Body.String())
	require.Equal(t, "in_progress", gjson.Get(res.Body.String(), "status").String())
	require.Less(t, time.Since(start), 2*time.Second, "webhook image task must return before 3s short-wait")

	close(unblockUpstream)
	select {
	case <-deliveredCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for signed media.task.completed webhook")
	}

	receivedMu.Lock()
	require.Equal(t, "media.task.completed", receivedEvent)
	require.Equal(t, "wh-sync-img-1", gjson.GetBytes(receivedBody, "task_ref").String())
	require.Equal(t, "completed", gjson.GetBytes(receivedBody, "data.status").String())
	require.Len(t, gjson.GetBytes(receivedBody, "data.outputs").Array(), 1)
	require.NotEmpty(t, receivedTS)
	require.NotEmpty(t, receivedSig)
	receivedMu.Unlock()

	// Panic inside a webhook-bearing detached worker must STILL activate the
	// staged webhook delivery out of "staging" instead of stranding it for 11m.
	panicPayload := `{"task_ref":"wh-panic-img-2","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"panic-webhook"},"webhook":{"url":"https://hooks.example.com/media","secret":"` + secret + `"}}`
	panicReq := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(panicPayload))
	panicReq.Header.Set("Content-Type", "application/json")
	panicRes := httptest.NewRecorder()
	r.ServeHTTP(panicRes, panicReq)
	require.Equal(t, http.StatusAccepted, panicRes.Code, panicRes.Body.String())

	subKey := model.MediaWebhookSubmissionKey(model.WalletMarketEnterprise, 42, 99, "image", "wh-panic-img-2")
	require.Eventually(t, func() bool {
		var row model.MediaWebhookDelivery
		return db.Where("submission_key = ?", subKey).First(&row).Error == nil && row.Status != model.MediaWebhookStatusStaging
	}, 5*time.Second, 10*time.Millisecond)
}

func TestManagedSyncImageFullProductionDispatcherChain(t *testing.T) {
	shortWait := 250 * time.Millisecond
	restorePool := service.SetManagedImageAsyncPoolForTest(4, &shortWait)
	defer restorePool()

	oldPrices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"test-sync-img":0.04}`))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelPriceByJSONString(oldPrices) })
	oldRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"test-sync-img":1}`))
	t.Cleanup(func() { _ = ratio_setting.UpdateModelRatioByJSONString(oldRatios) })

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldSQLite := common.MemoryCacheEnabled, common.RedisEnabled, common.UsingSQLite
	oldLog, oldError, oldBatch := common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
	oldServerAddr := system_setting.ServerAddress
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.UsingSQLite = true
	common.LogConsumeEnabled = true
	constant.ErrorLogEnabled = false
	common.BatchUpdateEnabled = false
	system_setting.ServerAddress = "https://beeftv.app"
	t.Cleanup(func() {
		model.DB = oldDB
		model.LOG_DB = oldLogDB
		common.MemoryCacheEnabled = oldCache
		common.RedisEnabled = oldRedis
		common.UsingSQLite = oldSQLite
		common.LogConsumeEnabled = oldLog
		constant.ErrorLogEnabled = oldError
		common.BatchUpdateEnabled = oldBatch
		system_setting.ServerAddress = oldServerAddr
	})

	db, err := gorm.Open(sqlite.Open("file:"+t.TempDir()+"/managed-sync-full.db"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(
		&model.Option{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.Log{}, &model.Task{}, &model.Artifact{}, &model.UsageBillingReceipt{},
		&model.ImageSubmission{}, &model.ImageTransfer{}, &model.COSObjectLease{}, &model.MediaWebhookDelivery{},
		&model.AnalyticsUserAttribution{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{},
	))

	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	pngBytes := pngBuf.Bytes()

	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))
	ring, err := service.NewDeliveryKeyringForTest([]byte(strings.Repeat("F", 32)), nil)
	require.NoError(t, err)
	fakeCOS := &asyncImageFakeCOSAPI{acceptAll: true}
	cosStore := &service.COSObjectStore{
		R2ObjectStore: service.NewR2ObjectStoreWithClients(fakeCOS, nil, service.ObjectStorageSettings{
			Bucket:          "owned-12345678",
			Keyring:         ring,
			DeliveryBaseURL: "https://delivery.example.invalid",
		}),
	}
	t.Cleanup(service.SetCOSObjectStoreForTest(cosStore))
	t.Cleanup(service.SetImageDeliveryForTest(service.NewImageDeliveryForTest(service.ImageDeliveryTestConfig{
		Mode:            service.ImageDeliveryModeCOSRedirect,
		Keyring:         ring,
		DeliveryBaseURL: "https://delivery.example.invalid",
		DownloadURL:     func(context.Context, string, int64) ([]byte, string, error) { return pngBytes, "image/png", nil },
	})))
	t.Setenv("IMAGE_RECEIPT_LOCAL_FALLBACK", "true")
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	t.Setenv("REFERENCE_VALIDATOR_URL", "https://validator.example.invalid")

	var upstreamCalls atomic.Int32
	slowGate := make(chan struct{})
	asyncGate := make(chan struct{})
	slowStarted := make(chan struct{}, 1)
	asyncStarted := make(chan struct{}, 1)
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		prompt := gjson.GetBytes(raw, "prompt").String()
		switch prompt {
		case "slow-full-chain":
			slowStarted <- struct{}{}
			<-slowGate
		case "async-full-chain":
			asyncStarted <- struct{}{}
			<-asyncGate
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"created":1795668100,"data":[{"url":"https://upstream.example.invalid/out.png"}]}`)
	}))
	t.Cleanup(upstreamSrv.Close)
	service.InitHttpClient()

	cosObjID := []byte(strings.Repeat("C", 16))
	cosKey, err := service.BuildCOSObjectKey(service.ObjectKindTransientImage, cosObjID)
	require.NoError(t, err)
	fakeCOS.objects = map[string]struct {
		size        int64
		contentType string
	}{
		cosKey: {size: int64(len(pngBytes)), contentType: "image/png"},
	}

	uid := 8901
	require.NoError(t, db.Create(&model.User{Id: uid, Username: "sync-full-user", Quota: 50000000, Group: "default", Status: 1}).Error)
	require.NoError(t, db.Create(&model.Token{Id: uid, UserId: uid, Key: "sync-full-token", RemainQuota: 50000000, Status: 1}).Error)
	ch := &model.Channel{
		Id:      uid,
		Type:    constant.ChannelTypeOpenAI,
		Name:    "openai-sync-image-mock",
		Key:     "sk-mock",
		BaseURL: &upstreamSrv.URL,
		Status:  common.ChannelStatusEnabled,
		Group:   "default",
		Models:  "test-sync-img",
		Setting: common.GetPointer(`{"image_media_protocol":{"test-sync-img":"managed-media-v1"}}`),
		AutoBan: common.GetPointer(0),
	}
	require.NoError(t, db.Create(ch).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "test-sync-img", ChannelId: ch.Id, Enabled: true, Weight: 1}).Error)

	// Exact production dispatcher composition from router/relay-router.go.
	dispatcher := service.NewManagedImageAsyncDispatcher(
		middleware.MediaTaskRelayInput(),
		middleware.Distribute(),
		func(c *gin.Context) {
			Relay(c, types.RelayFormatOpenAIImage)
		},
	)

	r := gin.New()
	r.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUserId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenId, uid)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "sync-full-token")
		common.SetContextKey(c, constant.ContextKeyUserQuota, 50000000)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("id", uid)
		c.Set("token_id", uid)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, "req-full-"+c.GetHeader("X-Test-Case"))
		c.Next()
	})
	r.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(dispatcher))
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)

	post := func(caseName, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Case", caseName)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	get := func(taskRef string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/media/tasks/"+url.PathEscape(taskRef)+"?media_type=image", nil))
		return w
	}

	// 1. Slow sync upstream through full Distribute+Relay chain: PrepareManagedImageTask
	// + MarkManagedImageDispatched run, short-wait elapses -> POST and GET MUST report "in_progress" (NOT "queued").
	slowPayload := `{"task_ref":"full-slow-1","media_type":"image","model":"test-sync-img","operation":"generate","input":{"prompt":"slow-full-chain"}}`
	slowPost := post("slow", slowPayload)
	require.Equal(t, http.StatusAccepted, slowPost.Code, slowPost.Body.String())
	require.Equal(t, "in_progress", gjson.Get(slowPost.Body.String(), "status").String(), slowPost.Body.String())
	<-slowStarted

	slowMid := get("full-slow-1")
	require.Equal(t, http.StatusOK, slowMid.Code, slowMid.Body.String())
	require.Equal(t, "in_progress", gjson.Get(slowMid.Body.String(), "status").String(), slowMid.Body.String())
	require.NotEmpty(t, gjson.Get(slowMid.Body.String(), "task_id").String())

	// Replay with same task_ref while in_progress must NOT start a second upstream call.
	replayRes := post("slow-replay", slowPayload)
	require.Equal(t, http.StatusAccepted, replayRes.Code, replayRes.Body.String())
	require.Equal(t, "in_progress", gjson.Get(replayRes.Body.String(), "status").String())
	require.EqualValues(t, 1, upstreamCalls.Load())

	// Unblock slow upstream and let full billing + receipt publish complete.
	close(slowGate)
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)

	// 2. Explicit async:true through full Distribute+Relay chain returns 202 in_progress before upstream unblocks.
	asyncPost := post("async", `{"task_ref":"full-async-2","media_type":"image","model":"test-sync-img","operation":"generate","async":true,"input":{"prompt":"async-full-chain"}}`)
	require.Equal(t, http.StatusAccepted, asyncPost.Code, asyncPost.Body.String())
	require.Equal(t, "in_progress", gjson.Get(asyncPost.Body.String(), "status").String(), asyncPost.Body.String())
	<-asyncStarted

	close(asyncGate)
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)

	// Complete the test ImageTransfer rows against our mock COS store while
	// preserving each row's deterministic ObjectKey (the test fixture has no live
	// remote reference-validator HTTP service).
	require.NoError(t, db.Model(&model.ImageTransfer{}).Where("state = ?", "pending").Updates(map[string]any{
		"state":        "ready",
		"bytes":        int64(1234),
		"content_type": "image/png",
		"sha256":       strings.Repeat("a", 64),
	}).Error)

	for _, ref := range []string{"full-slow-1", "full-async-2"} {
		done := get(ref)
		require.Equal(t, http.StatusOK, done.Code, done.Body.String())
		require.Equal(t, "completed", gjson.Get(done.Body.String(), "status").String(), done.Body.String())
		require.Equal(t, "settled", gjson.Get(done.Body.String(), "billing_state").String())
		require.Len(t, gjson.Get(done.Body.String(), "outputs").Array(), 1)
		require.Contains(t, gjson.Get(done.Body.String(), "outputs.0.url").String(), "/v1/images/proxy?t=")
	}
	require.EqualValues(t, 2, upstreamCalls.Load())
}

func TestManagedAsyncImageClientDisconnectAndVODHandoffRaceSafe(t *testing.T) {
	shortWait := 200 * time.Millisecond
	restorePool := service.SetManagedImageAsyncPoolForTest(8, &shortWait)
	defer restorePool()

	// 1. Client disconnects mid-wait on Standard B: background worker completes and saves receipt.
	unblockDisconnect := make(chan struct{})
	var workerErr atomic.Pointer[error]
	var proxyURL string
	rSync, _, seededURL := setupManagedAsyncImageTestRouter(t, func(c *gin.Context) {
		<-unblockDisconnect
		if err := c.Request.Context().Err(); err != nil {
			workerErr.Store(&err)
			c.Status(http.StatusInternalServerError)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"created": 1795668002,
			"model":   "dola-seedream-5-5-261028",
			"data":    []gin.H{{"url": proxyURL, "size": "1024x1024"}},
		})
	})
	proxyURL = seededURL

	reqCtx, cancelClient := context.WithCancel(context.Background())
	reqDC := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"task_ref":"disconnect-race-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","input":{"prompt":"storm"}}`)).WithContext(reqCtx)
	reqDC.Header.Set("Content-Type", "application/json")
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancelClient()
	}()
	rSync.ServeHTTP(httptest.NewRecorder(), reqDC)
	close(unblockDisconnect)
	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.Nil(t, workerErr.Load())

	getDC := httptest.NewRecorder()
	rSync.ServeHTTP(getDC, httptest.NewRequest(http.MethodGet, "/v1/media/tasks/disconnect-race-1?media_type=image", nil))
	require.Equal(t, http.StatusOK, getDC.Code, getDC.Body.String())
	require.Equal(t, "completed", gjson.Get(getDC.Body.String(), "status").String())

	// 2. Exercise real Tencent VOD Standard A through the detached dispatcher too.
	_, _, ch, createCalls, describeCalls, _ := setupManagedVODImageTestEnv(t, 50000000, func(w http.ResponseWriter, _ *http.Request, _ int32) {
		_, _ = io.WriteString(w, `{"Response":{"RequestId":"req-poll-1","AigcImageTask":{"Status":"PROCESSING"}}}`)
	})

	var vodSetupErr atomic.Pointer[error]
	dispatcher := service.NewManagedImageAsyncDispatcher(
		middleware.MediaTaskRelayInput(),
		func(c *gin.Context) {
			if apiErr := middleware.SetupContextForSelectedChannel(c, ch, "gpt-image-2.6"); apiErr != nil {
				err := errors.New(apiErr.Error())
				vodSetupErr.Store(&err)
				return
			}
			Relay(c, types.RelayFormatOpenAIImage)
		},
	)

	r := gin.New()
	r.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
		c.Request.Header.Set("Accept-Language", "zh-CN")
		common.SetContextKey(c, constant.ContextKeyUserId, 8801)
		common.SetContextKey(c, constant.ContextKeyTokenId, 8801)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "vod-managed-token")
		common.SetContextKey(c, constant.ContextKeyUserQuota, 50000000)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		c.Set("id", 8801)
		c.Set("token_id", 8801)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		c.Set(common.RequestIdKey, "req-vod-detached")
		c.Next()
	})
	r.POST("/v1/media/tasks", middleware.MediaTaskEnvelope(), middleware.MediaTaskSubmissionGuard(dispatcher))
	r.GET("/v1/media/tasks/*task_ref", GetMediaTask)

	req := httptest.NewRequest(http.MethodPost, "/v1/media/tasks", strings.NewReader(`{"task_ref":"vod-detached-1","media_type":"image","model":"gpt-image-2.6","operation":"generate","async":true,"input":{"prompt":"mountain"},"options":{"size":"1K"}}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	require.Equal(t, http.StatusAccepted, res.Code, res.Body.String())
	require.Equal(t, "in_progress", gjson.Get(res.Body.String(), "status").String())

	require.Eventually(t, func() bool {
		return service.ManagedImageAsyncInFlight() == 0
	}, 5*time.Second, 10*time.Millisecond)
	require.Nil(t, vodSetupErr.Load())
	require.EqualValues(t, 1, createCalls.Load())
	require.Zero(t, describeCalls.Load())

	getReq := httptest.NewRequest(http.MethodGet, "/v1/media/tasks/vod-detached-1?media_type=image", nil)
	getRes := httptest.NewRecorder()
	r.ServeHTTP(getRes, getReq)
	require.Equal(t, http.StatusOK, getRes.Code, getRes.Body.String())
	require.Equal(t, "in_progress", gjson.Get(getRes.Body.String(), "status").String())
	require.NotEmpty(t, gjson.Get(getRes.Body.String(), "task_id").String())
}
