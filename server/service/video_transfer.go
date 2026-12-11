package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// TransferVideo sends only an authenticated control message. Media bytes stay at CF.
func (s *R2ObjectStore) TransferVideo(ctx context.Context, job *model.VideoDelivery) (int64, error) {
	if s == nil || s.keyring == nil || s.deliveryBaseURL == "" {
		return 0, fmt.Errorf("video transfer unconfigured")
	}
	size, err := transferVideoControl(ctx, s.deliveryBaseURL, s.keyring, "/internal/video-transfer", "video-transfer-v1", map[string]any{"object_key": job.ObjectKey, "source_url": job.SourceURL, "expires_at": time.Now().Unix() + 90, "max_bytes": MaxManagedVideoBytes})
	if err != nil {
		return 0, err
	}
	// Verify storage with our own R2 credentials before publishing the managed URL.
	meta, err := s.Head(ctx, job.ObjectKey)
	if err != nil || meta.SizeBytes != size || !validVideoContentType(meta.ContentType) {
		return 0, fmt.Errorf("video transfer object verification failed")
	}
	return size, nil
}

type videoTransferError struct {
	Code             string
	WorkerStatus     int
	SourceStatus     int
	StorageStatus    int
	StorageCode      string
	StorageRequestID string
}

func (e *videoTransferError) Error() string {
	message := "video transfer " + e.Code
	if e.StorageStatus >= 400 && e.StorageStatus <= 599 {
		message += fmt.Sprintf(" (worker_status=%d storage_status=%d storage_code=%s storage_request_id=%s)", e.WorkerStatus, e.StorageStatus, safeMediaStorageID(e.StorageCode), safeMediaStorageRequestID(e.StorageRequestID))
	}
	return message
}

var mediaStorageID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var mediaStorageRequestID = regexp.MustCompile(`^(?:[A-Za-z0-9_.-]{1,128}|[A-Za-z0-9+/]{16,158}={0,2})$`)

func safeMediaStorageRequestID(value string) string {
	if mediaStorageRequestID.MatchString(value) {
		return value
	}
	return ""
}

func safeMediaStorageID(value string) string {
	if mediaStorageID.MatchString(value) {
		return value
	}
	return ""
}

var aliyunOverseasRegion = regexp.MustCompile(`^(cn-hongkong|(ap|us|eu|me|na)-(north|south|east|west|central|northeast|northwest|southeast|southwest)-[0-9]+)$`)

func isOverseasAliyunHost(host string) bool {
	trimmed := strings.TrimSuffix(host, ".aliyuncs.com")
	if trimmed == "" || trimmed == host {
		return false
	}
	labels := strings.Split(trimmed, ".")
	last := labels[len(labels)-1]
	if strings.HasPrefix(last, "oss-") {
		region := strings.TrimSuffix(strings.TrimPrefix(last, "oss-"), "-internal")
		return region == "accelerate-overseas" || aliyunOverseasRegion.MatchString(region)
	}
	if strings.HasSuffix(last, "-intl") || last == "dashscope-us" {
		return true
	}
	if aliyunOverseasRegion.MatchString(last) {
		return true
	}
	return len(labels) >= 2 && aliyunOverseasRegion.MatchString(labels[len(labels)-2])
}

func isDomesticQwenCloudHost(host string) bool {
	trimmed := strings.TrimSuffix(host, ".qwencloudapi.com")
	if trimmed == "" || trimmed == host {
		return false
	}
	labels := strings.Split(trimmed, ".")
	region := labels[len(labels)-1]
	if region == "maas" && len(labels) >= 2 {
		region = labels[len(labels)-2]
	}
	return strings.HasPrefix(region, "cn-") && region != "cn-hongkong"
}

// isDomesticMediaSourceURL reports whether a media source URL is hosted on a
// mainland China / Tencent Cloud domestic origin that should prefer the
// Guangzhou transfer endpoint over the overseas Cloudflare Worker.
func isDomesticMediaSourceURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return false
	}
	if strings.HasSuffix(host, ".myqcloud.com") {
		if idx := strings.Index(host, ".cos."); idx >= 0 {
			region := strings.TrimSuffix(host[idx+len(".cos."):], ".myqcloud.com")
			return cosMainlandRegion.MatchString(region) || region == "accelerate" || strings.HasSuffix(region, "-fsi")
		}
		return true
	}
	if strings.HasSuffix(host, ".volces.com") || strings.HasSuffix(host, ".volcvideo.com") {
		return strings.Contains(host, "tos-cn-") || strings.Contains(host, ".cn-") || strings.HasPrefix(host, "cn-") || strings.Contains(host, "-cn-")
	}
	if strings.HasSuffix(host, ".aliyuncs.com") {
		return !isOverseasAliyunHost(host)
	}
	if strings.HasSuffix(host, ".qwencloudapi.com") {
		return isDomesticQwenCloudHost(host)
	}
	if strings.HasSuffix(host, ".klingai.com") {
		return !strings.Contains(host, "singapore") && !strings.Contains(host, "global") && !strings.Contains(host, "-sg") && !strings.Contains(host, "overseas")
	}
	for _, suffix := range []string{".cn", ".qcloud.com", ".vod-qcloud.com", ".tencentmaas.com", ".gtimg.com", ".qq.com", ".myhuaweicloud.com", ".baidubce.com", ".byteimg.com", ".minimaxi.com", ".yximgs.com", ".kwai.net", ".ksyun.com", ".shengshu-ai.com", ".kechuangai.com"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func shouldFallbackCOSTransfer(err error) bool {
	var control *videoTransferError
	if !errors.As(err, &control) {
		return false
	}
	switch control.Code {
	case "cos_object_exists", "source_invalid", "worker_receipt_invalid", "object_size_mismatch", "invalid_existing_object":
		return false
	default:
		return true
	}
}

// cosImageTransferPrimaryTimeout bounds how long a single primary Worker image
// transfer may stall before falling back to the alternate transfer endpoint
// when one is configured (preventing one stalled TCP transfer from holding an
// entire multi-layer image response past edge proxy timeouts).
var cosImageTransferPrimaryTimeout = 16 * time.Second

// cosVideoPrimaryRetryBackoff bounds the brief pause before retrying the
// overseas CF Worker once on transient PUT/egress errors (e.g. COS 522) before
// falling back to the cross-border domestic endpoint.
var cosVideoPrimaryRetryBackoff = time.Second

func isRetryableOverseasPrimaryPutError(err error) bool {
	var control *videoTransferError
	if !errors.As(err, &control) {
		return false
	}
	switch control.Code {
	case "worker_transport", "cos_stream_failed":
		return true
	case "cos_put_failed":
		return control.StorageStatus == 0 || control.StorageStatus >= 500
	default:
		return strings.HasPrefix(control.Code, "worker_http_5")
	}
}

func refreshTransferControlExpiry(payload map[string]any) map[string]any {
	if payload == nil {
		return nil
	}
	exp, ok := payload["expires_at"].(int64)
	now := time.Now().Unix()
	if !ok || exp >= now+60 {
		return payload
	}
	cloned := make(map[string]any, len(payload))
	for k, v := range payload {
		cloned[k] = v
	}
	cloned["expires_at"] = now + 90
	return cloned
}

func waitTransferRetryBackoff(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func shouldFallbackAccelerateToRegional(err error) bool {
	var control *videoTransferError
	if !errors.As(err, &control) {
		return false
	}
	if control.Code == "invalid_transfer" {
		return true
	}
	return control.Code == "cos_put_failed" && (control.StorageStatus == http.StatusBadRequest || control.StorageStatus == http.StatusForbidden)
}

func transferPayloadForEndpoint(payload map[string]any, isOverseas bool, overseasTargetURL string) map[string]any {
	if !isOverseas || overseasTargetURL == "" {
		return payload
	}
	cloned := make(map[string]any, len(payload))
	for k, v := range payload {
		cloned[k] = v
	}
	cloned["target_url"] = overseasTargetURL
	return cloned
}

func transferCOSMediaControl(ctx context.Context, d *ImageDelivery, path, domain string, payload map[string]any) (int64, error) {
	return transferCOSMediaControlWithOverseasTarget(ctx, d, path, domain, payload, "")
}

func transferCOSMediaControlWithOverseasTarget(ctx context.Context, d *ImageDelivery, path, domain string, payload map[string]any, overseasTargetURL string) (int64, error) {
	if d == nil || d.keyring == nil {
		return 0, &videoTransferError{Code: "worker_unconfigured"}
	}
	overseas := strings.TrimRight(strings.TrimSpace(d.deliveryBaseURL), "/")
	domestic := strings.TrimRight(strings.TrimSpace(d.domesticTransferURL), "/")
	sourceURL, _ := payload["source_url"].(string)
	first, second := overseas, domestic
	if isDomesticMediaSourceURL(sourceURL) {
		first, second = domestic, overseas
	}
	if first == "" {
		first, second = second, ""
	}
	if first == "" {
		return 0, &videoTransferError{Code: "worker_unconfigured"}
	}
	firstIsOverseas := first != "" && first == overseas && first != domestic
	secondIsOverseas := second != "" && second == overseas && second != domestic
	callEndpoint := func(callCtx context.Context, endpoint string, isOverseas bool, tryAccel bool) (int64, bool, error) {
		useAccel := isOverseas && tryAccel && overseasTargetURL != ""
		reqPayload := refreshTransferControlExpiry(transferPayloadForEndpoint(payload, useAccel, overseasTargetURL))
		size, err := transferVideoControlWithProxy(callCtx, endpoint, d.keyring, path, domain, reqPayload, isOverseas)
		if err != nil && useAccel && callCtx.Err() == nil && shouldFallbackAccelerateToRegional(err) {
			errCode, workerStatus, storageStatus := transferErrorTelemetry(err)
			common.SysLog(fmt.Sprintf("COS transfer accelerate rejected domain=%s code=%s worker_status=%d storage_status=%d retrying_regional=true", domain, errCode, workerStatus, storageStatus))
			regionalPayload := refreshTransferControlExpiry(payload)
			size, err = transferVideoControlWithProxy(callCtx, endpoint, d.keyring, path, domain, regionalPayload, isOverseas)
			return size, false, err
		}
		return size, useAccel, err
	}
	primaryCtx := ctx
	var cancelPrimary context.CancelFunc
	if domain == "cos-image-transfer-v1" && second != "" && second != first && cosImageTransferPrimaryTimeout > 0 {
		primaryCtx, cancelPrimary = context.WithTimeout(ctx, cosImageTransferPrimaryTimeout)
	}
	primaryStarted := time.Now()
	size, primaryUsedAccel, err := callEndpoint(primaryCtx, first, firstIsOverseas, true)
	if cancelPrimary != nil {
		cancelPrimary()
	}
	if err == nil || second == "" || second == first || ctx.Err() != nil || !shouldFallbackCOSTransfer(err) {
		return size, err
	}
	// Overseas video transfers hit occasional transient CF-to-COS 522/egress
	// glitches while the domestic fallback must pull cross-border from overseas
	// suppliers. Retry the overseas Worker once quickly before falling back.
	if domain == "cos-video-transfer-v1" && firstIsOverseas && isRetryableOverseasPrimaryPutError(err) {
		errCode, workerStatus, storageStatus := transferErrorTelemetry(err)
		common.SysLog(fmt.Sprintf("COS transfer primary transient failure domain=%s code=%s worker_status=%d storage_status=%d elapsed_ms=%d accelerate=%t retrying_primary=true", domain, errCode, workerStatus, storageStatus, time.Since(primaryStarted).Milliseconds(), primaryUsedAccel))
		if waitErr := waitTransferRetryBackoff(ctx, cosVideoPrimaryRetryBackoff); waitErr != nil {
			return 0, err
		}
		primaryStarted = time.Now()
		size, primaryUsedAccel, err = callEndpoint(ctx, first, firstIsOverseas, primaryUsedAccel)
		if err == nil || ctx.Err() != nil || !shouldFallbackCOSTransfer(err) {
			return size, err
		}
	}
	errCode, workerStatus, storageStatus := transferErrorTelemetry(err)
	common.SysLog(fmt.Sprintf("COS transfer primary failed domain=%s code=%s worker_status=%d storage_status=%d elapsed_ms=%d accelerate=%t falling_back=true", domain, errCode, workerStatus, storageStatus, time.Since(primaryStarted).Milliseconds(), primaryUsedAccel))
	fallbackSize, _, fallbackErr := callEndpoint(ctx, second, secondIsOverseas, true)
	if fallbackErr != nil {
		var firstControl, secondControl *videoTransferError
		if errors.As(err, &firstControl) && errors.As(fallbackErr, &secondControl) && secondControl.Code == "invalid_transfer" && firstControl.Code != "invalid_transfer" {
			return 0, err
		}
	}
	return fallbackSize, fallbackErr
}

func transferErrorTelemetry(err error) (string, int, int) {
	errCode := "unknown"
	workerStatus, storageStatus := 0, 0
	var control *videoTransferError
	if errors.As(err, &control) {
		if control.Code != "" {
			errCode = control.Code
		}
		workerStatus, storageStatus = control.WorkerStatus, control.StorageStatus
	}
	return errCode, workerStatus, storageStatus
}

func isLightweightOverseasControlDomain(domain string) bool {
	switch domain {
	case "cos-image-transfer-v1", "cos-video-transfer-v1", "video-transfer-v1", "r2-reference-bridge-v1", "video-archive-v1":
		return true
	default:
		return false
	}
}

func shouldUseOverseasControlProxyForMediaTransfer(req *http.Request, domain string) bool {
	if !isLightweightOverseasControlDomain(domain) || req == nil || req.URL == nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(req.URL.Hostname()), ".")
	if host == "" || host == "localhost" || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return !isDomesticMediaSourceURL(req.URL.String())
}

func transferVideoControl(ctx context.Context, baseURL string, keyring *DeliveryKeyring, path, domain string, payload map[string]any) (int64, error) {
	return transferVideoControlWithProxy(ctx, baseURL, keyring, path, domain, payload, true)
}

func transferVideoControlWithProxy(ctx context.Context, baseURL string, keyring *DeliveryKeyring, path, domain string, payload map[string]any, allowOverseasProxy bool) (int64, error) {
	if keyring == nil || baseURL == "" {
		return 0, &videoTransferError{Code: "worker_unconfigured"}
	}
	body, err := common.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("video transfer request invalid")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("video transfer endpoint invalid")
	}
	req.Header.Set("Content-Type", "application/json")
	return sendMediaTransferWithProxy(req, keyring, domain, body, allowOverseasProxy)
}

// The HMAC covers control metadata; inline bodies additionally use a signed COS
// Content-MD5. Never include provider credentials in these Worker requests.
func sendMediaTransfer(req *http.Request, keyring *DeliveryKeyring, domain string, metadata []byte) (int64, error) {
	return sendMediaTransferWithProxy(req, keyring, domain, metadata, true)
}

func sendMediaTransferWithProxy(req *http.Request, keyring *DeliveryKeyring, domain string, metadata []byte, allowOverseasProxy bool) (int64, error) {
	mac := hmac.New(sha256.New, keyring.keys[keyring.currentID])
	mac.Write([]byte(domain + "\n"))
	mac.Write(metadata)
	req.Header.Set("X-Transfer-Key-Id", keyring.currentID)
	req.Header.Set("X-Transfer-Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
	validatorKey := referenceValidationMAC(keyring.keys[keyring.currentID], referenceValidatorKeyDomain, nil)
	req.Header.Set("X-Validator-Signature", base64.RawURLEncoding.EncodeToString(referenceValidationMAC(validatorKey, domain, metadata)))
	timeout := mediaTransferClientTimeout
	maxReceiptBytes := int64(MaxManagedVideoBytes)
	if domain == "cos-image-transfer-v1" || domain == "cos-image-upload-v1" {
		timeout = 0 // The original request/job context owns CF image transfer duration.
		maxReceiptBytes = MaxGeneratedImageBytes
	}
	if domain == "cos-receipt-upload-v1" {
		timeout = 0 // Receipt publication owns the 90-second upload budget.
		maxReceiptBytes = MaxImageReceiptBytes
	}
	if domain == "mps-stage-transfer-v1" {
		timeout = 0 // Caller's staging context owns the domestic transfer budget.
		maxReceiptBytes = MediaToolVideoMaxBytes
	}
	if domain == "r2-reference-bridge-v1" {
		timeout = 0 // Caller's bridgeCtx owns the overseas reference mirror budget.
		maxReceiptBytes = 200 << 20
	}
	var client http.Client
	if allowOverseasProxy && shouldUseOverseasControlProxyForMediaTransfer(req, domain) {
		if base := common.OverseasControlHTTPClient(timeout); base != nil {
			client = *base
		}
	} else {
		client = http.Client{Timeout: timeout}
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, &videoTransferError{Code: "worker_transport"}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) > 4096 {
		if resp.StatusCode != http.StatusOK {
			return 0, &videoTransferError{Code: fmt.Sprintf("worker_http_%d", resp.StatusCode), WorkerStatus: resp.StatusCode}
		}
		return 0, &videoTransferError{Code: "worker_receipt_invalid"}
	}
	var receipt struct {
		Size             int64  `json:"size"`
		Error            string `json:"error"`
		SourceStatus     int    `json:"source_status"`
		TransferMS       int64  `json:"transfer_ms"`
		SourceHeadersMS  int64  `json:"source_headers_ms"`
		StorageStatus    int    `json:"storage_status"`
		StorageCode      string `json:"storage_code"`
		StorageRequestID string `json:"storage_request_id"`
	}
	receiptValid := common.Unmarshal(raw, &receipt) == nil
	if resp.StatusCode != http.StatusOK {
		code := fmt.Sprintf("worker_http_%d", resp.StatusCode)
		if receiptValid {
			switch receipt.Error {
			case "source_invalid", "source_too_large", "source_redirect_invalid", "source_fetch_failed", "source_read_timeout", "cos_put_failed", "cos_stream_failed", "cos_object_exists", "transfer_busy", "transfer_in_progress", "image_stream_failed", "receipt_stream_failed", "invalid_transfer", "invalid_existing_object", "object_size_mismatch", "transfer_failed", "storage_unavailable":
				code = receipt.Error
			}
			if code == "cos_object_exists" && receipt.Size > 0 && receipt.Size <= maxReceiptBytes {
				return receipt.Size, &videoTransferError{Code: code}
			}
		}
		failure := &videoTransferError{Code: code, WorkerStatus: resp.StatusCode, SourceStatus: receipt.SourceStatus}
		if receiptValid && code == "cos_put_failed" && receipt.StorageStatus >= 400 && receipt.StorageStatus <= 599 {
			failure.StorageStatus = receipt.StorageStatus
			failure.StorageCode = safeMediaStorageID(receipt.StorageCode)
			failure.StorageRequestID = safeMediaStorageRequestID(receipt.StorageRequestID)
		}
		return 0, failure
	}
	if !receiptValid || receipt.Size <= 0 || receipt.Size > maxReceiptBytes {
		return 0, &videoTransferError{Code: "worker_receipt_invalid"}
	}
	if domain == "cos-video-transfer-v1" {
		common.SysLog(fmt.Sprintf("COS remote transfer bytes=%d duration_ms=%d source_headers_ms=%d", receipt.Size, receipt.TransferMS, receipt.SourceHeadersMS))
	}
	return receipt.Size, nil
}

// DB leases survive restart. Concurrency is per master process; the queue and
// terminal publish fence are shared. No sleeps or media transfers hold a DB lock.
func StartVideoDelivery() func() {
	if !common.IsMasterNode || !common.GetEnvOrDefaultBool("SEEDANCE_MANAGED_DELIVERY", false) {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	reconcileRecentFailedManagedAudioDeliveries(ctx)
	var wg sync.WaitGroup
	count := common.GetEnvOrDefault("VIDEO_TRANSFER_CONCURRENCY", 8)
	if count < 1 {
		count = 1
	}
	if count > 8 {
		count = 8
	}
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); videoDeliveryLoop(ctx) }()
	}
	return func() { cancel(); wg.Wait() }
}

var videoDeliveryFinishContext = func() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

func withVideoDeliveryFinishContext(fn func(context.Context) error) error {
	finishCtx, cancel := videoDeliveryFinishContext()
	defer cancel()
	return fn(finishCtx)
}

func videoDeliveryLoop(ctx context.Context) {
	db := model.DB.WithContext(ctx)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		job, err := model.ClaimVideoDelivery(db, time.Now().Unix())
		if err != nil {
			common.SysLog("video delivery claim failed")
			continue
		}
		if job == nil {
			continue
		}
		attempt, cancel := context.WithTimeout(ctx, model.VideoDeliveryAttemptTimeout)
		if job.State == "cleanup" {
			err := DeleteManagedVideoObject(attempt, job.ObjectKey)
			if err == nil && job.COSState != "" {
				if cosVideoStore == nil {
					err = fmt.Errorf("COS cleanup is not configured")
				} else {
					err = cosVideoStore.Delete(attempt, job.ObjectKey)
				}
			}
			if err == nil {
				err = deleteSeedAudioExtraObjects(attempt, job.TaskID, job.ObjectKey)
			}
			cancel()
			if err == nil {
				if cancelErr := withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
					return model.CancelVideoDelivery(model.DB.WithContext(finishCtx), job)
				}); cancelErr != nil {
					common.SysLog(fmt.Sprintf("video delivery cancel persist failed job=%d", job.ID))
				}
			} else {
				if retryErr := withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
					return model.RetryVideoDelivery(model.DB.WithContext(finishCtx), job, time.Now().Unix(), "cleanup_retry")
				}); retryErr != nil {
					common.SysLog(fmt.Sprintf("video delivery cleanup retry persist failed job=%d", job.ID))
				}
			}
			continue
		}
		if job.State == "ready" {
			err := fmt.Errorf("COS video delivery is not configured")
			if cosVideoStore != nil {
				err = cosVideoStore.CopyFromManagedR2(attempt, job.ObjectKey)
			}
			cancel()
			if err == nil {
				err = withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
					return model.CompleteCOSVideoDelivery(model.DB.WithContext(finishCtx), job)
				})
			}
			if errors.Is(err, model.ErrVideoDeliveryUnavailable) {
				err = withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
					return model.ScheduleVideoDeliveryCleanup(model.DB.WithContext(finishCtx), job)
				})
				if err == nil {
					continue
				}
			}
			if err != nil {
				if retryErr := withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
					return model.RetryCOSVideoDelivery(model.DB.WithContext(finishCtx), job, time.Now().Unix())
				}); retryErr != nil {
					common.SysLog(fmt.Sprintf("COS video copy retry persist failed job=%d attempt=%d", job.ID, job.COSAttempts))
				} else {
					common.SysLog(fmt.Sprintf("COS video copy retry job=%d attempt=%d", job.ID, job.COSAttempts))
				}
			} else {
				common.SysLog(fmt.Sprintf("COS video delivery ready job=%d", job.ID))
			}
			continue
		}
		size, err := transferVideoJob(attempt, job)
		cancel()
		if err == nil {
			err = withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
				return model.CompleteVideoDelivery(model.DB.WithContext(finishCtx), job, size)
			})
			if err == nil {
				scrubSeedAudioTaskData(job.TaskID)
				CleanupMPSTransferredTaskStaging(context.Background(), job.TaskID)
				NotifyMediaWebhookWorker()
			}
		}
		if errors.Is(err, model.ErrVideoDeliveryUnavailable) {
			err = withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
				return model.ScheduleVideoDeliveryCleanup(model.DB.WithContext(finishCtx), job)
			})
			if err == nil {
				continue
			}
		}
		if err != nil {
			code := "transfer_retry"
			var control *videoTransferError
			if errors.As(err, &control) {
				code = control.Code
			}
			now := time.Now().Unix()
			if code == "result_too_large" && now < job.Deadline {
				now = job.Deadline
			}
			if code == "transfer_retry" && job.LastError != "" && now >= job.Deadline {
				code = job.LastError
			}
			var (
				billingRes   model.TaskBillingResult
				refundedTask *model.Task
			)
			if retryErr := withVideoDeliveryFinishContext(func(finishCtx context.Context) error {
				var cErr error
				billingRes, refundedTask, cErr = model.RetryVideoDeliveryWithCompensation(model.DB.WithContext(finishCtx), job, now, code)
				return cErr
			}); retryErr != nil {
				common.SysLog(fmt.Sprintf("video delivery retry persist failed job=%d attempt=%d code=%s", job.ID, job.Attempts, code))
			} else {
				common.SysLog(fmt.Sprintf("video delivery retry job=%d attempt=%d code=%s", job.ID, job.Attempts, code))
				if billingRes.Won && refundedTask != nil {
					RecordTaskBillingCommit(context.Background(), refundedTask, billingRes, refundedTask.FailReason)
					CleanupMPSTransferredTaskStaging(context.Background(), job.TaskID)
					NotifyMediaWebhookWorker()
				}
			}
		} else {
			common.SysLog(fmt.Sprintf("video delivery ready job=%d bytes=%d", job.ID, size))
		}
	}
}

func transferVideoJob(ctx context.Context, job *model.VideoDelivery) (int64, error) {
	var task model.Task
	if err := model.DB.WithContext(ctx).First(&task, job.TaskID).Error; err != nil {
		return 0, err
	}
	if task.Status != model.TaskStatusSuccess || task.ResultHidden() || task.PrivateData.ExternalVideoOutput || task.PrivateData.DirectVideoDelivery {
		return 0, model.ErrVideoDeliveryUnavailable
	}
	if time.Now().Unix() >= job.Deadline {
		if job.LastError != "" {
			return 0, &videoTransferError{Code: job.LastError}
		}
		return 0, fmt.Errorf("delivery deadline")
	}
	store, err := managedVideoStore(job.ObjectKey)
	if err != nil {
		return 0, err
	}
	if task.PrivateData.ResultObjectKey != "" && task.PrivateData.ResultObjectKey != job.ObjectKey {
		return 0, fmt.Errorf("video delivery object ownership changed")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var refreshedRemoteSize int64
	openMedia := videoMediaOpener(openVideoMedia)
	remote, remoteOK := store.(interface {
		TransferVideo(context.Context, *model.VideoDelivery) (int64, error)
	})
	if task.Platform == constant.TaskPlatformManagedAudio {
		if !common.IsCOSPrimaryVideoKey(job.ObjectKey) || cosVideoStore == nil {
			return 0, errors.New("audio cloud transfer unavailable")
		}
		return transferManagedAudio(ctx, &task, job, cosVideoStore.TransferAudio)
	}
	if task.Platform == constant.TaskPlatformArkSeedAudio {
		return transferSeedAudioJob(ctx, &task, job)
	}
	if task.Platform == constant.TaskPlatformFalUpscale {
		if task.Action != "upscale_video" || !remoteOK {
			return 0, errors.New("upscale video cloud transfer unavailable")
		}
		return transferFalUpscaleVideo(ctx, &task, job, remote.TransferVideo)
	}
	if constant.IsMPSTaskPlatform(task.Platform) {
		if task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 && !remoteOK {
			return 0, errors.New("managed media cloud transfer unavailable")
		}
		return transferMPSVideo(ctx, &task, job, remote, remoteOK)
	}
	if task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 && !remoteOK {
		return 0, errors.New("managed media cloud transfer unavailable")
	}
	if remoteOK {
		openMedia = func(ctx context.Context, source, provider, key string, google bool, proxy, rangeHeader string) (*http.Response, error) {
			u, err := url.Parse(source)
			if err == nil && u.Scheme == "https" && u.User == nil && !videoLocationContainsCredential(u, key) && !(key != "" && sameVideoContentOrigin(source, provider)) {
				fresh := *job
				fresh.SourceURL = source
				size, err := remote.TransferVideo(ctx, &fresh)
				if err != nil {
					return nil, err
				}
				refreshedRemoteSize = size
				return videoContentResponse(ctx, http.NoBody, size, "video/mp4"), nil
			}
			if task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 {
				return nil, errors.New("managed media requires an anonymous public source")
			}
			return openVideoMedia(ctx, source, provider, key, google, proxy, rangeHeader)
		}
	}
	if source, err := url.Parse(job.SourceURL); err == nil && job.SourceURL != "" && source.User == nil && !videoLocationContainsCredential(source, task.PrivateData.Key) {
		if remote, ok := store.(interface {
			TransferVideo(context.Context, *model.VideoDelivery) (int64, error)
		}); ok {
			size, transferErr := remote.TransferVideo(ctx, job)
			if transferErr == nil || common.IsCOSPrimaryVideoKey(job.ObjectKey) || task.PrivateData.MediaProtocol == ManagedMediaProtocolV1 {
				return size, transferErr
			}
			// Legacy R2 tasks may need to refresh an expired provider URL. Query
			// the same task, then hand its new public location back to CF.
			task.PrivateData.ResultURL = ""
			task.FailReason = ""
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// The source gets six minutes; the upload retains the longer parent budget.
	sourceCtx, cancelSource := context.WithTimeout(ctx, 6*time.Minute)
	defer cancelSource()
	var response *http.Response
	// Public results can be downloaded directly without querying or storing in R2.

	if response == nil {
		response, err = openVideoTaskContent(sourceCtx, &task, "", openMedia)
	}
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if refreshedRemoteSize > 0 {
		return refreshedRemoteSize, nil
	}
	return storeVideoTaskContent(ctx, job.ObjectKey, response)
}

// Upscale results use the original cloud outbox even when a source URL expires.
// Only query the existing supplier task; never enter the API media downloader,
// private spool or object PUT fallback used by other historical video tasks.
func transferFalUpscaleVideo(ctx context.Context, task *model.Task, job *model.VideoDelivery, transfer func(context.Context, *model.VideoDelivery) (int64, error)) (int64, error) {
	ctx, cancel := context.WithDeadline(ctx, time.Unix(job.Deadline, 0))
	defer cancel()
	copySource := func(source string) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !safeFalUpscaleTransferSource(task, source) {
			return 0, errors.New("upscale video cloud source unavailable")
		}
		// Keep the original object key, deadline and lease. The cloud store owns
		// source validation, immutable PUT and independent HEAD verification.
		fresh := *job
		fresh.SourceURL = source
		return transfer(ctx, &fresh)
	}
	if size, err := copySource(job.SourceURL); err == nil {
		return size, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	source, err := RefreshFalUpscaleResult(ctx, task)
	if err != nil {
		return 0, err
	}
	return copySource(source)
}

func transferManagedAudio(ctx context.Context, task *model.Task, job *model.VideoDelivery, transfer func(context.Context, *model.VideoDelivery) (int64, error)) (int64, error) {
	ctx, cancel := context.WithDeadline(ctx, time.Unix(job.Deadline, 0))
	defer cancel()
	copySource := func(source string) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !safeFalUpscaleTransferSource(task, source) {
			return 0, errors.New("audio cloud source unavailable")
		}
		fresh := *job
		fresh.SourceURL = source
		return transfer(ctx, &fresh)
	}
	initialSource := strings.TrimSpace(job.SourceURL)
	if initialSource == "" {
		initialSource = task.DirectVideoSource()
	}
	var firstErr error
	if initialSource != "" {
		var size int64
		size, firstErr = copySource(initialSource)
		if firstErr == nil {
			return size, nil
		}
	}
	if err := ctx.Err(); err != nil {
		if firstErr != nil {
			return 0, firstErr
		}
		return 0, err
	}
	source, err := RefreshManagedAudioResult(ctx, task)
	if err != nil {
		if firstErr != nil {
			return 0, firstErr
		}
		return 0, err
	}
	if source == initialSource && firstErr != nil {
		return 0, firstErr
	}
	return copySource(source)
}

// videoContentSpoolSem bounds concurrent private temp-file spools for
// provider-authenticated/inline managed videos (up to MaxManagedVideoBytes each)
// so 8 delivery workers cannot exhaust /tmp simultaneously.
var videoContentSpoolSem = make(chan struct{}, 2)

const videoContentSpoolMinFreeMargin int64 = 256 << 20

var videoContentSpoolFreeBytes = func(dir string) (uint64, bool) {
	info := common.GetDiskSpaceInfoForPath(dir)
	if info.Total == 0 {
		return 0, false
	}
	return info.Free, true
}

func ensureVideoContentSpoolHeadroom(expectedBytes int64) error {
	free, ok := videoContentSpoolFreeBytes(os.TempDir())
	if !ok {
		return nil
	}
	needed := expectedBytes
	if needed <= 0 {
		// Unknown/chunked upstream length can stream up to MaxManagedVideoBytes (2 GiB),
		// so reserve conservatively before opening the private spool.
		needed = MaxManagedVideoBytes
	}
	required := uint64(needed) + uint64(videoContentSpoolMinFreeMargin)
	if free < required {
		return fmt.Errorf("video private spool disk space insufficient")
	}
	return nil
}

// Provider-authenticated and inline results never send credentials to the CF
// worker. A bounded private spool is also a seekable S3 upload body.
func storeVideoTaskContent(ctx context.Context, key string, response *http.Response) (int64, error) {
	if response == nil || response.Body == nil || response.StatusCode != http.StatusOK || response.ContentLength > MaxManagedVideoBytes {
		return 0, fmt.Errorf("video content response invalid")
	}
	mime := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("Content-Type"), ";")[0]))
	if !validVideoContentType(mime) {
		return 0, fmt.Errorf("video content type invalid")
	}
	if mime == "" || mime == "application/octet-stream" {
		mime = "video/mp4"
	}
	select {
	case videoContentSpoolSem <- struct{}{}:
		defer func() { <-videoContentSpoolSem }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	if err := ensureVideoContentSpoolHeadroom(response.ContentLength); err != nil {
		return 0, err
	}
	file, err := os.CreateTemp("", "beefapi-video-content-*")
	if err != nil {
		return 0, fmt.Errorf("video private spool unavailable")
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), &contextReader{ctx: ctx, r: io.LimitReader(response.Body, MaxManagedVideoBytes+1)})
	closeErr := response.Body.Close() // Release any inline query admission before S3.
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, fmt.Errorf("video content close failed")
	}
	if size <= 0 || size > MaxManagedVideoBytes || (response.ContentLength >= 0 && size != response.ContentLength) {
		return 0, fmt.Errorf("video content length invalid")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("video private spool rewind failed")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	store, err := managedVideoStore(key)
	if err != nil {
		return 0, fmt.Errorf("video storage unavailable")
	}
	dataStore, err := managedVideoDataStore(key)
	if err != nil {
		return 0, err
	}
	stored, err := dataStore.Put(ctx, key, file, mime)
	if err != nil {
		return 0, err
	}
	if stored.Key != key || stored.SizeBytes != size || !strings.EqualFold(stored.SHA256Hex, fmt.Sprintf("%x", hash.Sum(nil))) {
		_ = dataStore.Delete(ctx, key)
		return 0, fmt.Errorf("video stored bytes verification failed")
	}
	meta, err := store.Head(ctx, key)
	if err != nil || meta.SizeBytes != size || !validVideoContentType(meta.ContentType) {
		_ = dataStore.Delete(ctx, key)
		return 0, fmt.Errorf("video stored object verification failed")
	}
	return size, nil
}
