package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFalUpscaleOriginalResultRefreshKeepsInvoiceAndNeverSettlesAgain(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		t.Run(spec.ID, func(t *testing.T) {
			setupVideoContentDB(t)
			task := seedVideoContentTask(t, constant.ChannelTypeFal, "https://queue.fal.run")
			task.Platform = constant.TaskPlatformFalUpscale
			task.Action = "upscale_" + spec.MediaType
			task.Properties.OriginModelName, task.Properties.UpstreamModelName = spec.ID, spec.ID
			task.PrivateData.ResultURL = "https://v3.fal.media/expired"
			task.PrivateData.BillingContext = &model.TaskBillingContext{BillingCurrency: "CNY", VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 1.5}}
			before := task.PrivateData
			queried := 0
			GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
				require.Equal(t, constant.TaskPlatformFalUpscale, platform)
				return &videoContentAdaptor{result: &rc.TaskInfo{TaskID: "original-id", Status: string(model.TaskStatusSuccess), Url: "https://v3.fal.media/refreshed"}, fetch: func(_ context.Context, base, key string, query map[string]any, _ string) (*http.Response, error) {
					queried++
					require.Equal(t, "original-id", query["task_id"])
					require.Equal(t, spec.ID, query["model"])
					require.Equal(t, task.SubmitTime, query["submit_time"])
					require.Equal(t, task.PrivateData.BillingContext.VideoSecondBilling, query["fal_billing"])
					require.Equal(t, "pinned-key", key)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}}
			}
			if spec.MediaType == "image" {
				source, err := RefreshFalUpscaleResult(context.Background(), task)
				require.NoError(t, err)
				require.Equal(t, "https://v3.fal.media/refreshed", source)
			} else {
				response, err := openVideoTaskContent(context.Background(), task, "", func(_ context.Context, source, _, _ string, _ bool, _, _ string) (*http.Response, error) {
					if source == task.PrivateData.ResultURL {
						return nil, errors.New("expired link")
					}
					require.Equal(t, "https://v3.fal.media/refreshed", source)
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"video/mp4"}}, Body: io.NopCloser(strings.NewReader("saved video"))}, nil
				})
				require.NoError(t, err)
				require.Equal(t, "saved video", readVideoContent(t, response))
			}
			require.Equal(t, 1, queried)
			require.Equal(t, before, task.PrivateData)
			require.Equal(t, 123, task.Quota)
		})
	}
}

func TestFalUpscaleInvoiceUsesFrozenFXAndConfirmedZero(t *testing.T) {
	for _, spec := range ratio_setting.FalUpscaleModels() {
		task := &model.Task{TaskID: "public-upscale", Platform: constant.TaskPlatformFalUpscale, Properties: model.Properties{OriginModelName: spec.ID}, PrivateData: model.TaskPrivateData{UpstreamTaskID: "original-upscale", BillingContext: &model.TaskBillingContext{BillingCurrency: "CNY", OriginModelName: spec.ID, VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": 2.0}}}}
		require.True(t, isFalInvoiceTask(task))
		amount := int64(80_000_000)
		result := &rc.TaskInfo{TaskID: "original-upscale", SupplierInvoiceNanoUSD: &amount}
		quota, err := falInvoiceFinalQuota(task, result)
		require.NoError(t, err)
		require.Equal(t, common.QuotaFromFloat(1.12*common.QuotaPerUnit), quota)
		// A previously accepted task keeps its original rate after rollout.
		task.PrivateData.BillingContext.VideoSecondBilling["markup"] = 1.5
		legacyQuota, err := falInvoiceFinalQuota(task, result)
		require.NoError(t, err)
		require.Equal(t, common.QuotaFromFloat(.84*common.QuotaPerUnit), legacyQuota)
		task.PrivateData.BillingContext.VideoSecondBilling["markup"] = 2.0
		amount = 0
		quota, err = falInvoiceFinalQuota(task, result)
		require.NoError(t, err)
		require.Zero(t, quota)
		amount = -1
		_, err = falInvoiceFinalQuota(task, result)
		require.Error(t, err)
		result.SupplierInvoiceNanoUSD = nil
		_, err = falInvoiceFinalQuota(task, result)
		require.Error(t, err)
		result.SupplierInvoiceNanoUSD = &amount
		result.TaskID = "another-job"
		_, err = falInvoiceFinalQuota(task, result)
		require.Error(t, err)
	}
}

func TestFalUpscaleReservationRejectsUnreviewedValues(t *testing.T) {
	for _, value := range []float64{0, -1, 101, math.NaN(), math.Inf(1)} {
		_, err := ratio_setting.FalUpscaleReservation(ratio_setting.TopazStandard, 7, value)
		require.Error(t, err)
	}
	for _, fx := range []float64{0, 4.99, 10.01, math.NaN(), math.Inf(1)} {
		_, err := ratio_setting.FalUpscaleReservation(ratio_setting.TopazStandard, fx, 1)
		require.Error(t, err)
	}
	for _, spec := range ratio_setting.FalUpscaleModels() {
		value, err := ratio_setting.FalUpscaleReservation(spec.ID, 7, 1)
		require.NoError(t, err)
		require.Equal(t, 14.0, value)
	}
	// 2K -> 4K image (<= 24 MP output) reserves $0.08 (8 units * $0.01) instead of full $2 ceiling.
	require.Equal(t, 0.08, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStandard, 2, 2048, 2048, 0, 2))
	require.Equal(t, 0.08, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 2, 0, 0, 0, 2))
	// Topaz Wonder 3.5 bills $0.08 per started 8 MP (8,000,000 pixels), unlike Standard V2's 24 MP tier.
	require.Equal(t, 0.08, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 2, 1280, 720, 0, 2))  // 3.69 MP -> 1 block
	require.Equal(t, 0.16, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 2, 1920, 1080, 0, 2)) // 8.29 MP -> 2 blocks
	require.Equal(t, 0.24, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 2, 2048, 2048, 0, 2)) // 16.78 MP -> 3 blocks
	require.Equal(t, 0.24, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 1, 6000, 4000, 0, 2)) // 24.00 MP -> 3 blocks
	require.Equal(t, 0.32, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazWonder, 1, 5000, 5000, 0, 2)) // 25.00 MP -> 4 blocks
	// 3840x2160 at 2x = 33.18 MP -> 2 started 24 MP blocks = $0.16.
	require.Equal(t, 0.16, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStandard, 2, 3840, 2160, 0, 2))
	// Short <=10s video with <=1080p output reserves $0.10 (10 units * $0.01) on Proteus.
	require.Equal(t, 0.10, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazProteus, 2, 640, 360, 4.0, 2))
	// 14.07s video with 1428x2560 (3.66 MP) output reserves 2 blocks * $0.20 = $0.40 on Proteus.
	require.Equal(t, 0.40, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazProteus, 2, 714, 1280, 14.07, 2))
	// Generative Starlight Fast 2 reserves $0.60 per 10s up to 1080p and $1.30 per 10s above 1080p at <=30fps,
	// and scales by started 30fps blocks (2x at 60fps -> $1.20 / $2.60).
	require.Equal(t, 0.60, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStarlight, 2, 940, 540, 7.104, 2, 24))
	require.Equal(t, 1.30, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStarlight, 2, 1920, 1080, 8.0, 2, 30))
	require.Equal(t, 1.20, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStarlight, 2, 940, 540, 7.104, 5, 60))
	require.Equal(t, 2.60, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStarlight, 2, 1920, 1080, 8.0, 5, 60))
	// Never exceeds configured maxReserveUSD ceiling.
	require.Equal(t, 0.50, ratio_setting.EstimateFalUpscaleReserveUSD(ratio_setting.TopazStarlight, 4, 1920, 1080, 30, 0.50))
}

func TestFalUpscaleRepeatedSettlementKeepsPersistedRateAndWallet(t *testing.T) {
	for _, markup := range []float64{1.5, 2} {
		t.Run(fmt.Sprint(markup), func(t *testing.T) {
			task := seedAtomicBillingTask(t, model.WalletMarketEnterprise)
			setupPollSchedulerTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.ImageTransfer{}, &model.VideoDelivery{}))
			task.FinishTime = time.Now().Unix()
			task.PrivateData.ResultURL = "https://provider.example.invalid/settlement.png"
			task.Platform = constant.TaskPlatformFalUpscale
			task.Action = "upscale_image"
			task.Properties.OriginModelName = ratio_setting.TopazStandard
			task.PrivateData.UpstreamTaskID = "original-upscale"
			task.PrivateData.BillingContext = &model.TaskBillingContext{BillingCurrency: "CNY", OriginModelName: ratio_setting.TopazStandard, VideoSecondBilling: map[string]any{"billing_mode": "fal_invoice", "usd_cny": 7.0, "markup": markup}}
			require.NoError(t, task.Update())
			task.Status = model.TaskStatusSuccess
			amount := int64(500_000)
			result := &rc.TaskInfo{TaskID: "original-upscale", Status: model.TaskStatusSuccess, SupplierInvoiceNanoUSD: &amount}
			won, err := FinalizePolledTaskBilling(context.Background(), nil, task, model.TaskStatusInProgress, result)
			require.NoError(t, err)
			require.True(t, won)
			persisted := readTask(t, task.ID)
			wallet, logs := atomicWalletQuota(t, task, model.WalletMarketEnterprise), countLogs(t)
			require.Equal(t, common.QuotaFromFloat(.0005*7*markup*common.QuotaPerUnit), persisted.Quota)
			require.Contains(t, getLastLog(t).Content, fmt.Sprintf("加价 %g%%", (markup-1)*100))
			// Even an inconsistent/stale worker cannot overwrite settled pricing.
			retry := readTask(t, task.ID)
			retry.PrivateData.BillingContext.VideoSecondBilling["markup"] = 3.5 - markup
			won, err = FinalizePolledTaskBilling(context.Background(), nil, retry, model.TaskStatusSuccess, result)
			require.NoError(t, err)
			require.False(t, won)
			after := readTask(t, task.ID)
			require.Equal(t, persisted.Quota, after.Quota)
			require.Equal(t, persisted.PrivateData.BillingContext, after.PrivateData.BillingContext)
			require.Equal(t, wallet, atomicWalletQuota(t, task, model.WalletMarketEnterprise))
			require.Equal(t, logs, countLogs(t))
		})
	}
}

func TestValidateFalUpscaleImageBoundedDownloadAndUnavailable(t *testing.T) {
	var pngBuf strings.Builder
	require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 128, 96))))
	pngBytes := []byte(pngBuf.String())

	calls := 0
	var lastRange string
	mode := "200_valid"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		lastRange = r.Header.Get("Range")
		switch mode {
		case "200_valid":
			_, _ = w.Write(pngBytes)
		case "200_oversized":
			w.Header().Set("Content-Length", fmt.Sprint(31<<20))
			w.WriteHeader(http.StatusOK)
		case "503_unavailable":
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()

	meta, err := inspectFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client())
	require.NoError(t, err)
	require.Equal(t, 128, meta.Width)
	require.Equal(t, 96, meta.Height)
	require.Equal(t, 1, calls)
	require.Empty(t, lastRange)

	mode = "200_oversized"
	err = validateFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client())
	require.Error(t, err)
	require.False(t, IsUpscaleSourceUnavailable(err))

	mode = "503_unavailable"
	err = validateFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client())
	require.Error(t, err)
	require.True(t, IsUpscaleSourceUnavailable(err))
}

func TestValidateFalUpscaleImageFullPayloadRejectsTruncatedAndUnsupportedImages(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	valid := encoded.Bytes()
	oversized := append([]byte(nil), valid...)
	binary.BigEndian.PutUint32(oversized[16:20], 6000)
	binary.BigEndian.PutUint32(oversized[20:24], 6000)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	for _, tc := range []struct {
		name  string
		body  []byte
		valid bool
	}{
		{"valid PNG", valid, true},
		{"six-byte JPEG", []byte{0xff, 0xd8, 0xff, 0xdb, 0, 0x84}, false},
		{"PNG with only dimensions", valid[:33], false},
		{"unsupported GIF", []byte("GIF89a"), false},
		{"over pixel limit", oversized, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, status := range []int{http.StatusOK, http.StatusPartialContent} {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if status == http.StatusPartialContent {
						w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(tc.body)-1, len(tc.body)))
					}
					w.WriteHeader(status)
					_, _ = w.Write(tc.body)
				}))
				err := validateFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client())
				srv.Close()
				if tc.valid && status == http.StatusOK {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
					require.False(t, IsUpscaleSourceUnavailable(err))
				}
			}
		})
	}
}

func TestValidateFalUpscaleJPEGWithLargeHeaderUsesOneCompleteRead(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil))
	data := append([]byte(nil), encoded.Bytes()[:2]...)
	for i := 0; i < 2; i++ {
		data = append(data, 0xff, 0xe1, 0x9c, 0x42) // APP1: 40000 payload bytes + two-byte length.
		data = append(data, make([]byte, 40000)...)
	}
	data = append(data, encoded.Bytes()[2:]...)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.ServeContent(w, r, "large-header.jpg", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	require.NoError(t, validateFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client()))
	require.Equal(t, 1, calls)
}

func TestValidateFalUpscaleRejectsPartialHeaderAdmission(t *testing.T) {
	var encoded bytes.Buffer
	require.NoError(t, png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 8))))
	for _, contentRange := range []string{"bytes 0-32/26214400", "bytes 0-0/26214400"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Range", contentRange)
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(encoded.Bytes()[:33])
		}))
		err := validateFalUpscaleImageWithClient(context.Background(), srv.URL, srv.Client())
		srv.Close()
		require.Error(t, err)
		require.False(t, IsUpscaleSourceUnavailable(err))
	}
}

func TestFalUpscaleReceiptExposesProgressAndCapsPendingDelivery(t *testing.T) {
	inProgress := &model.Task{
		TaskID:     "task_fal_prog_1",
		Platform:   constant.TaskPlatformFalUpscale,
		Status:     model.TaskStatusInProgress,
		Progress:   "42%",
		SubmitTime: 1700000000,
		Properties: model.Properties{OriginModelName: ratio_setting.FlashVSRPlusBeefTV},
	}
	require.Equal(t, 42, FalUpscaleReceipt(context.Background(), inProgress)["progress"])

	deliveryPending := &model.Task{
		TaskID:     "task_fal_prog_2",
		Platform:   constant.TaskPlatformFalUpscale,
		Status:     model.TaskStatusSuccess,
		Progress:   "100.0%",
		SubmitTime: 1700000000,
		Properties: model.Properties{OriginModelName: ratio_setting.FlashVSRPlusBeefTV},
	}
	receipt := FalUpscaleReceipt(context.Background(), deliveryPending)
	require.Equal(t, "in_progress", receipt["status"])
	require.Equal(t, 99, receipt["progress"])

	queued := &model.Task{
		TaskID:     "task_fal_prog_3",
		Platform:   constant.TaskPlatformFalUpscale,
		Status:     model.TaskStatusQueued,
		Progress:   "10%",
		SubmitTime: 1700000000,
		Properties: model.Properties{OriginModelName: ratio_setting.FlashVSRPlusBeefTV},
	}
	_, hasQueuedProgress := FalUpscaleReceipt(context.Background(), queued)["progress"]
	require.False(t, hasQueuedProgress)
}
