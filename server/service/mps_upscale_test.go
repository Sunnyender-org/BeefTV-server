package service

import (
	"bytes"
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMPSVideoFinalQuotaUsesActualDuration(t *testing.T) {
	task := &model.Task{
		TaskID:   "task_mps_test_1",
		Platform: constant.TaskPlatformMPSSubtitleErase,
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: "2600010949-WorkflowTask-abc",
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode":        MPSVideoBillingMode,
					"rate_cny_per_minute": 1.50,
					"markup":              1.0,
					"source_seconds":      10.0,
				},
			},
		},
	}
	res := &relaycommon.TaskInfo{
		TaskID:          "2600010949-WorkflowTask-abc",
		Status:          string(model.TaskStatusSuccess),
		BillableSeconds: 6.0,
	}
	quota, err := mpsVideoFinalQuota(task, res)
	if err != nil {
		t.Fatalf("mpsVideoFinalQuota error: %v", err)
	}
	want := common.QuotaFromFloat(0.15 * common.QuotaPerUnit)
	if quota != want {
		t.Fatalf("expected quota %d, got %d", want, quota)
	}
	if got, _ := task.PrivateData.BillingContext.VideoSecondBilling["output_price_cny"].(float64); got != 0.15 {
		t.Fatalf("expected output_price_cny=0.15, got %v", got)
	}
}

func TestMPSStagingPathFromTaskValidatesOwnership(t *testing.T) {
	hexID := tencentmps.StagingObjectHex("task_mps_path_1")
	expected := "mps-transient/v1/" + hexID + ".mov"
	data, _ := common.Marshal(map[string]any{"output_path": "/" + expected})
	task := &model.Task{
		TaskID:   "task_mps_path_1",
		Platform: constant.TaskPlatformMPSSubtitleErase,
		Data:     data,
	}
	got, err := mpsStagingPathFromTask(t.Context(), task)
	if err != nil || got != expected {
		t.Fatalf("expected %q, got %q (err=%v)", expected, got, err)
	}
}

func TestOversizeMPSTaskRefundsSettledCNYWalletAndCleansStaging(t *testing.T) {
	common.UsingSQLite = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB, prevLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = prevDB, prevLogDB
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserWallet{}, &model.Token{}, &model.Channel{}, &model.Task{}, &model.VideoDelivery{}, &model.Log{}))

	var deleteHits atomic.Int32
	if GetHttpClient() == nil {
		InitHttpClient()
	}
	client := GetHttpClient()
	oldTransport := client.Transport
	client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method {
		case http.MethodHead:
			h := make(http.Header)
			h.Set("Content-Length", strconv.FormatInt(MaxManagedVideoBytes+1024, 10))
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: MaxManagedVideoBytes + 1024,
				Header:        h,
				Body:          io.NopCloser(strings.NewReader("")),
			}, nil
		case http.MethodDelete:
			deleteHits.Add(1)
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})
	t.Cleanup(func() { client.Transport = oldTransport })

	const settledQuota = 75000
	require.NoError(t, db.Create(&model.User{Id: 11, Username: "mps_refund_user"}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 11, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 21, UserId: 11, Key: "sk-mps-refund", Status: common.TokenStatusEnabled, RemainQuota: 100000, UsedQuota: settledQuota, SiteScope: model.WalletMarketEnterprise}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 81, Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled, Key: "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1"}).Error)

	hexID := tencentmps.StagingObjectHex("task_mps_oversize_1")
	dataBytes, _ := common.Marshal(map[string]any{"output_path": "/mps-transient/v1/" + hexID + ".mp4"})
	task := &model.Task{
		TaskID:    "task_mps_oversize_1",
		UserId:    11,
		ChannelId: 81,
		Platform:  constant.TaskPlatformMPSSubtitleErase,
		Action:    "subtitle_erase",
		Status:    model.TaskStatusSuccess,
		Quota:     settledQuota,
		Data:      dataBytes,
		Properties: model.Properties{
			OriginModelName: ratio_setting.MPSSubtitleErase,
		},
		PrivateData: model.TaskPrivateData{
			TokenId:        21,
			WalletMarket:   model.WalletMarketEnterprise,
			BillingSource:  "wallet",
			BillingState:   model.TaskBillingSettled,
			Key:            "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1",
			UpstreamTaskID: "2600010949-WorkflowTask-oversize",
		},
	}
	require.NoError(t, db.Create(task).Error)

	// Standalone receipt detects >2 GiB output, triggers post-settlement CNY refund, and cleans COS staging.
	receipt := MPSSubtitleEraseReceipt(t.Context(), task)
	require.Equal(t, "failed", receipt["status"])
	require.Equal(t, "failed", receipt["delivery_status"])
	require.Equal(t, "refunded", receipt["billing_status"])
	require.EqualValues(t, 0, receipt["charged_quota"])
	require.GreaterOrEqual(t, deleteHits.Load(), int32(2))

	var savedTask model.Task
	require.NoError(t, db.First(&savedTask, task.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), savedTask.Status)
	require.Equal(t, model.TaskBillingRefunded, savedTask.PrivateData.BillingState)
	require.Zero(t, savedTask.Quota)

	var wallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", 11, model.WalletMarketEnterprise).First(&wallet).Error)
	require.EqualValues(t, 100000+settledQuota, wallet.Quota)

	var tok model.Token
	require.NoError(t, db.First(&tok, 21).Error)
	require.Equal(t, 100000+settledQuota, tok.RemainQuota)
	require.Zero(t, tok.UsedQuota)

	// Idempotent second call must not double-refund.
	require.False(t, CompensateFailedMPSVideoDelivery(t.Context(), task.ID, "result_too_large"))
	require.NoError(t, db.Where("user_id = ? AND market = ?", 11, model.WalletMarketEnterprise).First(&wallet).Error)
	require.EqualValues(t, 100000+settledQuota, wallet.Quota)

	// Repeated GET receipt on the compensated task preserves result_too_large + delivery_status=failed.
	repeatReceipt := MPSSubtitleEraseReceipt(t.Context(), &savedTask)
	require.Equal(t, "failed", repeatReceipt["status"])
	require.Equal(t, "failed", repeatReceipt["delivery_status"])
	require.Equal(t, "refunded", repeatReceipt["billing_status"])
	errObj, ok := repeatReceipt["error"].(map[string]string)
	require.True(t, ok)
	require.Equal(t, "result_too_large", errObj["code"])

	// Direct standalone /content streaming on an oversize object also triggers atomic refund.
	hexID2 := tencentmps.StagingObjectHex("task_mps_oversize_stream")
	dataBytes2, _ := common.Marshal(map[string]any{"output_path": "/mps-transient/v1/" + hexID2 + ".mp4"})
	require.NoError(t, db.Model(&model.UserWallet{}).Where("user_id = ? AND market = ?", 11, model.WalletMarketEnterprise).Update("quota", 50000).Error)
	require.NoError(t, db.Model(&model.Token{}).Where("id = ?", 21).Updates(map[string]any{"remain_quota": 50000, "used_quota": settledQuota}).Error)
	streamTask := &model.Task{
		TaskID:    "task_mps_oversize_stream",
		UserId:    11,
		ChannelId: 81,
		Platform:  constant.TaskPlatformMPSSubtitleErase,
		Action:    "subtitle_erase",
		Status:    model.TaskStatusSuccess,
		Quota:     settledQuota,
		Data:      dataBytes2,
		Properties: model.Properties{
			OriginModelName: ratio_setting.MPSSubtitleErase,
		},
		PrivateData: model.TaskPrivateData{
			TokenId:        21,
			WalletMarket:   model.WalletMarketEnterprise,
			BillingSource:  "wallet",
			BillingState:   model.TaskBillingSettled,
			Key:            "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1",
			UpstreamTaskID: "2600010949-WorkflowTask-oversize-stream",
		},
	}
	require.NoError(t, db.Create(streamTask).Error)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/video-subtitle-erase/tasks/task_mps_oversize_stream/content", nil)
	require.ErrorIs(t, StreamMPSStagingContent(t.Context(), rec, req, streamTask), ErrMPSResultTooLarge)
	require.NoError(t, db.Where("user_id = ? AND market = ?", 11, model.WalletMarketEnterprise).First(&wallet).Error)
	require.EqualValues(t, 50000+settledQuota, wallet.Quota)

	// Managed VideoDelivery terminal failure runs inside one transaction with billing refund:
	// if wallet refund fails (missing wallet row), VideoDelivery stays pending so the worker retries.
	hexID3 := tencentmps.StagingObjectHex("task_mps_managed_atomic")
	dataBytes3, _ := common.Marshal(map[string]any{"output_path": "/mps-transient/v1/" + hexID3 + ".mp4"})
	require.NoError(t, db.Create(&model.Token{Id: 22, UserId: 12, Key: "sk-mps-atomic", Status: common.TokenStatusEnabled, RemainQuota: 20000, UsedQuota: settledQuota, SiteScope: model.WalletMarketEnterprise}).Error)
	managedTask := &model.Task{
		TaskID:    "task_mps_managed_atomic",
		UserId:    12,
		ChannelId: 81,
		Platform:  constant.TaskPlatformMPSUpscale,
		Action:    "upscale",
		Status:    model.TaskStatusSuccess,
		Quota:     settledQuota,
		Data:      dataBytes3,
		Properties: model.Properties{
			OriginModelName: ratio_setting.MPSEnhanceReal,
		},
		PrivateData: model.TaskPrivateData{
			TokenId:            22,
			WalletMarket:       model.WalletMarketEnterprise,
			BillingSource:      "wallet",
			BillingState:       model.TaskBillingSettled,
			MediaProtocol:      constant.ManagedMediaProtocolV1,
			VideoDeliveryState: "pending",
			Key:                "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1",
			UpstreamTaskID:     "2600010949-WorkflowTask-managed-atomic",
		},
	}
	require.NoError(t, db.Create(managedTask).Error)
	delivery := &model.VideoDelivery{
		TaskID:    managedTask.ID,
		ObjectKey: "videos/task_mps_managed_atomic.mp4",
		State:     "pending",
		Attempts:  3,
		Deadline:  1000,
		LeaseID:   "lease-atomic-1",
	}
	require.NoError(t, db.Create(delivery).Error)

	// Missing UserWallet for UserId=12 causes CompleteTaskBillingWithDB to error -> VideoDelivery rolls back to pending!
	futureDeadline := time.Now().Unix() + 3600
	require.NoError(t, db.Model(&model.VideoDelivery{}).Where("id = ?", delivery.ID).Update("deadline", futureDeadline).Error)
	delivery.Deadline = futureDeadline
	_, _, retryErr := model.RetryVideoDeliveryWithCompensation(db, delivery, futureDeadline, "result_too_large")
	require.Error(t, retryErr)
	var rolledBackDelivery model.VideoDelivery
	require.NoError(t, db.First(&rolledBackDelivery, delivery.ID).Error)
	require.Equal(t, "pending", rolledBackDelivery.State)
	require.Equal(t, "lease-atomic-1", rolledBackDelivery.LeaseID)

	// Standalone receipt + /content stream when compensation fails (UserId=13 missing wallet) must NOT claim refund completed!
	hexID4 := tencentmps.StagingObjectHex("task_mps_pending_refund")
	dataBytes4, _ := common.Marshal(map[string]any{"output_path": "/mps-transient/v1/" + hexID4 + ".mp4"})
	require.NoError(t, db.Create(&model.Token{Id: 23, UserId: 13, Key: "sk-mps-pending", Status: common.TokenStatusEnabled, RemainQuota: 10000, UsedQuota: settledQuota, SiteScope: model.WalletMarketEnterprise}).Error)
	pendingRefundTask := &model.Task{
		TaskID:    "task_mps_pending_refund",
		UserId:    13,
		ChannelId: 81,
		Platform:  constant.TaskPlatformMPSSubtitleErase,
		Action:    "subtitle_erase",
		Status:    model.TaskStatusSuccess,
		Quota:     settledQuota,
		Data:      dataBytes4,
		Properties: model.Properties{
			OriginModelName: ratio_setting.MPSSubtitleErase,
		},
		PrivateData: model.TaskPrivateData{
			TokenId:        23,
			WalletMarket:   model.WalletMarketEnterprise,
			BillingSource:  "wallet",
			BillingState:   model.TaskBillingSettled,
			Key:            "mps|ap-guangzhou|example-media-1250000000|AKID1|SK1",
			UpstreamTaskID: "2600010949-WorkflowTask-pending-refund",
		},
	}
	require.NoError(t, db.Create(pendingRefundTask).Error)

	pendingReceipt := MPSSubtitleEraseReceipt(t.Context(), pendingRefundTask)
	require.Equal(t, "failed", pendingReceipt["status"])
	require.Equal(t, "settled", pendingReceipt["billing_status"])
	pendingErrObj, ok := pendingReceipt["error"].(map[string]string)
	require.True(t, ok)
	require.Contains(t, pendingErrObj["message"], "费用退回处理中")
	require.NotContains(t, pendingErrObj["message"], "已自动退回")

	recPending := httptest.NewRecorder()
	reqPending := httptest.NewRequest(http.MethodGet, "/v1/video-subtitle-erase/tasks/task_mps_pending_refund/content", nil)
	require.ErrorIs(t, StreamMPSStagingContent(t.Context(), recPending, reqPending, pendingRefundTask), ErrMPSResultTooLargeRefundPending)

	// Once User + UserWallet exist for UserId=13, retry refunds once and reports refunded.
	require.NoError(t, db.Create(&model.User{Id: 13, Username: "mps_pending_user", AffCode: "aff13"}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 13, Market: model.WalletMarketEnterprise, Quota: 40000}).Error)
	resolvedReceipt := MPSSubtitleEraseReceipt(t.Context(), pendingRefundTask)
	require.Equal(t, "refunded", resolvedReceipt["billing_status"])
	resolvedErrObj, ok := resolvedReceipt["error"].(map[string]string)
	require.True(t, ok)
	require.Contains(t, resolvedErrObj["message"], "已自动退回本次费用")
	var pendingWallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", 13, model.WalletMarketEnterprise).First(&pendingWallet).Error)
	require.EqualValues(t, 40000+settledQuota, pendingWallet.Quota)

	// Once User + UserWallet exist, the worker retry commits VideoDelivery=failed + Task=FAILURE + CNY refund atomically,
	// and clamps FinishTime to actual wall-clock time instead of future job.Deadline.
	require.NoError(t, db.Create(&model.User{Id: 12, Username: "mps_atomic_user", AffCode: "aff12"}).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: 12, Market: model.WalletMarketEnterprise, Quota: 30000}).Error)
	res, refundedTask, retryErr := model.RetryVideoDeliveryWithCompensation(db, delivery, futureDeadline, "result_too_large")
	require.NoError(t, retryErr)
	require.True(t, res.Won)
	require.NotNil(t, refundedTask)

	var committedDelivery model.VideoDelivery
	require.NoError(t, db.First(&committedDelivery, delivery.ID).Error)
	require.Equal(t, "failed", committedDelivery.State)
	require.Equal(t, "result_too_large", committedDelivery.LastError)

	var committedTask model.Task
	require.NoError(t, db.First(&committedTask, managedTask.ID).Error)
	require.Equal(t, model.TaskStatus(model.TaskStatusFailure), committedTask.Status)
	require.Equal(t, model.TaskBillingRefunded, committedTask.PrivateData.BillingState)
	require.Equal(t, "failed", committedTask.PrivateData.VideoDeliveryState)
	require.Equal(t, "result_too_large", committedTask.PrivateData.VideoDeliveryErrorCode)
	require.LessOrEqual(t, committedTask.FinishTime, time.Now().Unix()+2)
	require.Greater(t, committedTask.FinishTime, int64(0))

	var atomicWallet model.UserWallet
	require.NoError(t, db.Where("user_id = ? AND market = ?", 12, model.WalletMarketEnterprise).First(&atomicWallet).Error)
	require.EqualValues(t, 30000+settledQuota, atomicWallet.Quota)
}

func TestStageMPSSourceVideoDomesticFastPathAndFallbackRetry(t *testing.T) {
	const channelKey = "mps|ap-guangzhou|beeftv-prod-1250000001|AKID1|SK1"
	videoPayload := bytes.Repeat([]byte("mp4-frame-data-0"), 256)

	keys, _ := validatorTestKeys(t)
	validatorHandler, err := NewReferenceValidatorHandler(keys, "owned-1250000002.cos.ap-guangzhou.myqcloud.com")
	require.NoError(t, err)

	var validatorReturn404 atomic.Bool
	validatorServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if validatorReturn404.Load() {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		validatorHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(validatorServer.Close)

	var validatorSourceGets, validatorCOSPuts atomic.Int32
	oldValidatorTransport := referenceValidatorTransport
	t.Cleanup(func() { referenceValidatorTransport = oldValidatorTransport })
	referenceValidatorTransport = validatorRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Method == http.MethodGet {
			validatorSourceGets.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", strconv.Itoa(len(videoPayload)))
			_, _ = w.Write(videoPayload)
			return w.Result(), nil
		}
		validatorCOSPuts.Add(1)
		require.Equal(t, http.MethodPut, r.Method)
		require.Equal(t, "beeftv-prod-1250000001.cos.ap-guangzhou.myqcloud.com", r.URL.Host)
		require.Equal(t, "true", r.Header.Get("x-cos-forbid-overwrite"))
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		require.Equal(t, videoPayload, body)
		w.WriteHeader(http.StatusOK)
		return w.Result(), nil
	})

	ring, err := NewDeliveryKeyringForTest(testKeyMaterial(0x55), nil)
	require.NoError(t, err)
	prevDelivery := imageDelivery
	imageDelivery = newLegacyImageDelivery()
	imageDelivery.keyring = ring
	imageDelivery.domesticTransferURL = validatorServer.URL
	t.Cleanup(func() { imageDelivery = prevDelivery })

	settings := setupProtectedDownloadTest(t)
	var localSourceGets atomic.Int32
	var serveBigHeader atomic.Bool
	srcServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		localSourceGets.Add(1)
		w.Header().Set("Content-Type", "video/mp4")
		if serveBigHeader.Load() {
			w.Header().Set("Content-Length", strconv.FormatInt(SeedanceReferenceVideoMaxBytes+1024, 10))
			w.WriteHeader(http.StatusOK)
			return
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(videoPayload))
	}))
	t.Cleanup(srcServer.Close)

	parsedSrc, err := url.Parse(srcServer.URL)
	require.NoError(t, err)
	settings.AllowedPorts = []string{parsedSrc.Port(), "443"}
	downloadTestDNS(t, func(int32) [4]byte { return [4]byte{203, 0, 113, 8} })
	srcAddr := srcServer.Listener.Addr().String()
	prevProtectedDial := protectedDownloadDial
	protectedDownloadDial = func() func(context.Context, string, string) (net.Conn, error) {
		return func(ctx context.Context, network, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "203.0.113.8:") {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, srcAddr)
			}
			return relayDialContext()(ctx, network, addr)
		}
	}
	t.Cleanup(func() { protectedDownloadDial = prevProtectedDial })

	prevStall, prevGrace := mpsStageStallTimeout, mpsStageFinishGrace
	mpsStageStallTimeout = 80 * time.Millisecond
	mpsStageFinishGrace = 120 * time.Millisecond
	t.Cleanup(func() {
		mpsStageStallTimeout = prevStall
		mpsStageFinishGrace = prevGrace
	})

	var directPutAttempts, headHits atomic.Int32
	var forceAllPutTimeout atomic.Bool
	cosServerStop := make(chan struct{})
	cosServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			headHits.Add(1)
			if validatorReturn404.Load() && directPutAttempts.Load() < 2 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if forceAllPutTimeout.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", strconv.Itoa(len(videoPayload)))
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			attempt := directPutAttempts.Add(1)
			if forceAllPutTimeout.Load() || attempt == 1 {
				_, _ = io.Copy(io.Discard, r.Body)
				// Simulate a cross-border blackholed TCP upload: body arrives, response headers never arrive.
				select {
				case <-r.Context().Done():
				case <-cosServerStop:
				}
				return
			}
			body, readErr := io.ReadAll(r.Body)
			if readErr != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if !bytes.Equal(videoPayload, body) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(func() {
		close(cosServerStop)
		cosServer.CloseClientConnections()
		cosServer.Close()
	})

	rootPool := x509.NewCertPool()
	rootPool.AddCert(srcServer.Certificate())
	rootPool.AddCert(cosServer.Certificate())
	cosAddr := cosServer.Listener.Addr().String()
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	prevHTTPClient := httpClient
	t.Cleanup(func() { httpClient = prevHTTPClient })
	httpClient = &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: srcServer.Client().Transport.(*http.Transport).TLSClientConfig.Clone(),
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if strings.HasPrefix(addr, "beeftv-prod-1250000001.cos.ap-guangzhou.myqcloud.com:") {
					return dialer.DialContext(ctx, network, cosAddr)
				}
				return dialer.DialContext(ctx, network, addr)
			},
		},
	}
	httpClient.Transport.(*http.Transport).TLSClientConfig.RootCAs = rootPool
	httpClient.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify = true

	domesticFastURL := "https://beeftv-video-delivery-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/video/v1/input.mp4"
	fallbackSourceURL := "https://beeftv-video-delivery-prod-1250000002.cos.ap-guangzhou.myqcloud.com:" + parsedSrc.Port() + "/transient/video/v1/input.mp4"

	// 1. Domestic transfer fast-path succeeds across different COS AppIDs without local spool download.
	require.NoError(t, StageMPSSourceVideo(context.Background(), channelKey, "", "task_stage_domestic_1", domesticFastURL, "mp4"))
	require.Equal(t, int32(1), validatorSourceGets.Load())
	require.Equal(t, int32(1), validatorCOSPuts.Load())
	require.Zero(t, localSourceGets.Load())
	require.Zero(t, directPutAttempts.Load())
	require.GreaterOrEqual(t, headHits.Load(), int32(1))

	// 2. Before validator redeploy (404), StageMPSSourceVideo falls back to local spool, aborts stalled PUT #1 on real TLS socket, and succeeds on PUT #2.
	validatorReturn404.Store(true)
	require.NoError(t, StageMPSSourceVideo(context.Background(), channelKey, "", "task_stage_fallback_2", fallbackSourceURL, "mp4"))
	require.Equal(t, int32(1), localSourceGets.Load())
	require.Equal(t, int32(2), directPutAttempts.Load())

	// 3. When all PUT attempts time out, StageMPSSourceVideo returns a clean pre-send timeout error with zero raw URLs or "Put \"" prefixes.
	forceAllPutTimeout.Store(true)
	stageErr := StageMPSSourceVideo(context.Background(), channelKey, "", "task_stage_timeout_3", fallbackSourceURL, "mp4")
	require.Error(t, stageErr)
	zhMsg := FormatMPSStageError(true, stageErr)
	enMsg := FormatMPSStageError(false, stageErr)
	require.Equal(t, "视频素材同步到上游超时，本次未扣费，请直接重试", zhMsg)
	require.Contains(t, enMsg, "timed out")
	require.NotContains(t, zhMsg, "http")
	require.NotContains(t, zhMsg, "Put ")
	require.NotContains(t, enMsg, "myqcloud.com")

	// 4. When domestic transfer fails on a >200 MiB..1 GiB source, local spool must surface retryable unavailable/timeout, NOT invalid_source.
	serveBigHeader.Store(true)
	validatorReturn404.Store(true)
	bigErr := StageMPSSourceVideo(context.Background(), channelKey, "", "task_stage_big_domestic_fail", fallbackSourceURL, "mp4")
	var mpsErr *MPSStageError
	require.ErrorAs(t, bigErr, &mpsErr)
	require.Equal(t, "unavailable", mpsErr.Kind, "valid >200 MiB source after domestic transfer failure must be retryable unavailable, not invalid_source")
}

func TestMPSTaskReceiptProgressAndDurationLimitFormatting(t *testing.T) {
	require.Equal(t, "10 分钟 / 600 秒", FormatMediaDurationLimitZh(600))
	require.Equal(t, "1 分钟 / 60 秒", FormatMediaDurationLimitZh(60))
	require.Equal(t, "90 秒", FormatMediaDurationLimitZh(90))
	require.Equal(t, "限制时长", FormatMediaDurationLimitZh(0))
	require.Equal(t, "60.4", FormatExceededDurationSecZh(60.4, 60))
	require.Equal(t, "650", FormatExceededDurationSecZh(650, 600))

	inProgress := &model.Task{
		TaskID:     "task_mps_prog_1",
		Platform:   constant.TaskPlatformMPSUpscale,
		Status:     model.TaskStatusInProgress,
		Progress:   "45%",
		SubmitTime: 1700000000,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSEnhanceReal},
	}
	require.Equal(t, 45, MediaUpscaleReceipt(context.Background(), inProgress)["progress"])

	pendingDelivery := &model.Task{
		TaskID:     "task_mps_prog_2",
		Platform:   constant.TaskPlatformMPSUpscale,
		Status:     model.TaskStatusSuccess,
		Progress:   "105%",
		SubmitTime: 1700000000,
		Properties: model.Properties{OriginModelName: ratio_setting.MPSEnhanceReal},
		PrivateData: model.TaskPrivateData{
			VideoDeliveryState: "pending",
		},
	}
	receipt := MediaUpscaleReceipt(context.Background(), pendingDelivery)
	require.Equal(t, "in_progress", receipt["status"])
	require.Equal(t, 99, receipt["progress"])

	pct, ok := receiptProgressIntForStatus("85%", "completed")
	require.True(t, ok)
	require.Equal(t, 100, pct)
	_, ok = receiptProgressIntForStatus("45%", "queued")
	require.False(t, ok)
	_, ok = receiptProgressIntForStatus("", "in_progress")
	require.False(t, ok)
	_, ok = receiptProgressIntForStatus("45%", "failed")
	require.False(t, ok)
}
