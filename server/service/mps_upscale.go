package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/tencentmps"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const MPSVideoBillingMode = "mps_video_seconds"

var (
	// ErrMPSResultTooLarge indicates a settled MPS output exceeds MaxManagedVideoBytes and any settled charge has been refunded.
	ErrMPSResultTooLarge = errors.New("MPS output exceeds maximum deliverable video size")
	// ErrMPSResultTooLargeRefundPending indicates an oversize output whose post-settlement refund is still pending retry.
	ErrMPSResultTooLargeRefundPending = errors.New("MPS output exceeds maximum deliverable video size; refund pending")
	// mpsStageSpoolSem bounds concurrent temp-file spools during MPS input staging.
	mpsStageSpoolSem = make(chan struct{}, 4)

	mpsStageTotalTimeout      = model.VideoDeliveryAttemptTimeout
	mpsStageDomesticTimeout   = mediaTransferClientTimeout
	mpsStageStallTimeout      = 20 * time.Second
	mpsStageFinishGrace       = 25 * time.Second
	mpsStageHeadVerifyTimeout = 8 * time.Second
	mpsServiceSubtitleReader  = tencentmps.ReadCOSStagingSubtitle
)

// MPSStageError classifies pre-send MPS input staging failures without exposing
// internal storage hosts, presigned URLs, or raw Go net/http transport errors.
type MPSStageError struct {
	Kind string
}

func (e *MPSStageError) Error() string {
	return FormatMPSStageError(true, e)
}

// FormatMPSStageError renders a localized, user-facing pre-send failure message
// for MPS video staging where no upstream task was submitted and quota is refunded.
func FormatMPSStageError(zh bool, err error) string {
	kind := "unavailable"
	var stageErr *MPSStageError
	if errors.As(err, &stageErr) && stageErr != nil && stageErr.Kind != "" {
		kind = stageErr.Kind
	}
	switch kind {
	case "timeout":
		if zh {
			return "视频素材同步到上游超时，本次未扣费，请直接重试"
		}
		return "Video input timed out while syncing to upstream; no charge was incurred, please retry"
	case "invalid_source":
		if zh {
			return "源视频无法读取或超过 1 GiB 上限，本次未扣费，请检查视频后重试"
		}
		return "Video input must be a readable public MP4/MOV of at most 1 GiB"
	case "local_limit":
		if zh {
			return "当前链路单任务源视频上限为 200 MiB，本次未扣费，请压缩后重试"
		}
		return "Video input exceeds the 200 MiB non-domestic staging ceiling; no charge was incurred"
	default:
		if zh {
			return "视频素材准备失败，本次未扣费，请稍后重试"
		}
		return "Video input could not be staged for processing; no charge was incurred, please retry"
	}
}

// MPSChannelStorageReady verifies that the selected Tencent MPS channel has valid
// COS staging credentials and markup settings before accepting a paid operation.
func MPSChannelStorageReady(channelID int) bool {
	if channelID <= 0 {
		return false
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
		ch, err = model.GetChannelById(channelID, true)
		if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
			return false
		}
	}
	if _, ok := ch.GetSetting().MPSUpscale.EffectiveMarkup(); !ok {
		return false
	}
	keys := ch.GetKeys()
	if len(keys) == 0 && strings.TrimSpace(ch.Key) != "" {
		keys = []string{ch.Key}
	}
	if len(keys) == 0 {
		return false
	}
	for _, k := range keys {
		if _, _, _, _, err := tencentmps.ParseStorage(k); err != nil {
			return false
		}
	}
	return true
}

// HasReadyMPSAbility reports whether group has at least one enabled, non-cooling-down
// Tencent channel ability for modelName whose COS staging storage and markup are ready.
func HasReadyMPSAbility(group, modelName string) bool {
	for _, chID := range model.GetEnabledChannelIDsForAbility(group, modelName, constant.ChannelTypeTencent) {
		if MPSChannelStorageReady(chID) {
			return true
		}
	}
	return false
}

// ResolveMPSDisplayMarkup returns the effective display markup for modelName in group
// across enabled, storage-ready Tencent MPS channels. When alias smart-erase models
// (mega/watermark/privacy) are served through video-subtitle-erase without their own
// ability rows, it falls back to ready video-subtitle-erase channels and still applies
// model_markups[modelName]. When multiple ready channels exist, it returns the highest
// valid markup so displayed prices never under-quote actual charges.
func ResolveMPSDisplayMarkup(group, modelName string) float64 {
	if model.DB == nil || strings.TrimSpace(group) == "" || strings.TrimSpace(modelName) == "" {
		return ratio_setting.DefaultMPSMarkup
	}
	channelIDs := model.GetEnabledChannelIDsForAbilityIgnoringCooldown(group, modelName, constant.ChannelTypeTencent)
	if len(channelIDs) == 0 && ratio_setting.IsMPSSubtitleEraseModel(modelName) && modelName != ratio_setting.MPSSubtitleErase {
		channelIDs = model.GetEnabledChannelIDsForAbilityIgnoringCooldown(group, ratio_setting.MPSSubtitleErase, constant.ChannelTypeTencent)
	}
	found := false
	best := ratio_setting.DefaultMPSMarkup
	for _, chID := range channelIDs {
		if !MPSChannelStorageReady(chID) {
			continue
		}
		ch, err := model.CacheGetChannel(chID)
		if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
			ch, err = model.GetChannelById(chID, true)
			if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
				continue
			}
		}
		m, ok := ch.GetSetting().MPSUpscale.EffectiveMarkupForModel(modelName)
		if !ok {
			continue
		}
		if !found || m > best {
			best = m
			found = true
		}
	}
	return best
}

// MPSDomesticTransferConfigured reports whether the process has a keyring and
// Guangzhou intranet COS-to-COS domestic transfer endpoint configured, which is
// required to stage >200 MiB..1 GiB MPS inputs without spooling on the API host.
func MPSDomesticTransferConfigured() bool {
	delivery := getImageDelivery()
	return delivery != nil && delivery.keyring != nil && strings.TrimSpace(delivery.domesticTransferURL) != ""
}

// MPSChannelDomesticStageReady reports whether channelID can stage >200 MiB..1 GiB
// tool videos via the Guangzhou intranet COS-to-COS transfer path (no channel proxy,
// mainland COS staging region, and domestic transfer configured).
func MPSChannelDomesticStageReady(channelID int) bool {
	if !MPSDomesticTransferConfigured() || !MPSChannelStorageReady(channelID) {
		return false
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
		ch, err = model.GetChannelById(channelID, true)
		if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
			return false
		}
	}
	if strings.TrimSpace(ch.GetSetting().Proxy) != "" {
		return false
	}
	keys := ch.GetKeys()
	if len(keys) == 0 && strings.TrimSpace(ch.Key) != "" {
		keys = []string{ch.Key}
	}
	if len(keys) == 0 {
		return false
	}
	for _, k := range keys {
		region, _, _, _, err := tencentmps.ParseStorage(k)
		if err != nil || !cosMainlandRegion.MatchString(region) {
			return false
		}
	}
	return true
}

// HasReadyMPSDomesticStageAbility reports whether group has at least one ready
// Tencent MPS channel for modelName capable of staging >200 MiB..1 GiB inputs.
func HasReadyMPSDomesticStageAbility(group, modelName string) bool {
	for _, chID := range model.GetEnabledChannelIDsForAbility(group, modelName, constant.ChannelTypeTencent) {
		if MPSChannelDomesticStageReady(chID) {
			return true
		}
	}
	return false
}

// FormatMediaDurationLimitZh renders a server-enforced video duration limit in
// user-facing Chinese, e.g. "10 分钟 / 600 秒" or "90 秒".
func FormatMediaDurationLimitZh(seconds float64) string {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return "限制时长"
	}
	sec := int(math.Round(seconds))
	if sec >= 60 && sec%60 == 0 {
		return fmt.Sprintf("%d 分钟 / %d 秒", sec/60, sec)
	}
	return fmt.Sprintf("%d 秒", sec)
}

// FormatExceededDurationSecZh avoids confusing rounded copy like "60 秒超过 60 秒"
// when the measured duration is e.g. 60.4s against a 60s ceiling.
func FormatExceededDurationSecZh(actual, limit float64) string {
	if actual > limit && math.Round(actual) <= limit {
		return fmt.Sprintf("%.1f", actual)
	}
	return fmt.Sprintf("%.0f", actual)
}

// receiptProgressIntForStatus projects task.Progress onto the OpenAPI integer
// 0..100 contract used by VideoTask.progress and MediaTaskProjection.metadata.progress.
// Non-terminal states cap values >= 100 at 99 so delivery-pending tasks never look finished.
func receiptProgressIntForStatus(taskProgress, publicStatus string) (int, bool) {
	if publicStatus == "completed" {
		return 100, true
	}
	if publicStatus != "in_progress" {
		return 0, false
	}
	raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(taskProgress), "%"))
	if raw == "" {
		return 0, false
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, false
	}
	if val >= 100 {
		return 99, true
	}
	pct := int(math.Round(val))
	if pct < 1 {
		return 1, true
	}
	if pct > 99 {
		return 99, true
	}
	return pct, true
}

// InspectMPSSourceVideo probes source video dimensions, duration, and frame rate
// via the isolated reference validator when configured, falling back to bounded
// DNS-pinned MP4/MOV header Range reads.
func InspectMPSSourceVideo(ctx context.Context, videoURL string, maxDurationSec float64) (UpscaleSourceMeta, error) {
	meta, err := LoadManagedToolVideo(ctx, videoURL)
	if err != nil {
		if IsUpscaleSourceUnavailable(err) {
			return UpscaleSourceMeta{}, &sourceProbeUnavailableError{msg: "video source could not be verified in time; please retry", cause: err}
		}
		return UpscaleSourceMeta{}, fmt.Errorf("视频无法读取或不符合要求，请使用有效 MP4/MOV 视频（最长 %s、1 GiB 以内）", FormatMediaDurationLimitZh(maxDurationSec))
	}
	if meta.Width <= 0 || meta.Height <= 0 || meta.DurationSeconds <= 0 {
		return UpscaleSourceMeta{}, fmt.Errorf("视频尺寸或时长无效，请重新导入有效 MP4/MOV 视频后重试")
	}
	if meta.DurationSeconds > maxDurationSec {
		return UpscaleSourceMeta{}, fmt.Errorf("视频时长为 %s 秒，超过当前模型上限（最长 %s），请裁剪视频或切换支持更长时长的模型", FormatExceededDurationSecZh(meta.DurationSeconds, maxDurationSec), FormatMediaDurationLimitZh(maxDurationSec))
	}
	return UpscaleSourceMeta{
		Width:           meta.Width,
		Height:          meta.Height,
		DurationSeconds: meta.DurationSeconds,
		FrameRate:       meta.FrameRate,
		Mime:            meta.Mime,
	}, nil
}

// StageMPSSourceVideo stages a verified public source video into the transient MPS
// COS prefix with an explicit .mp4/.mov suffix so SmartEraseTask runs via CosInputInfo
// without exposing signed query tokens or failing .{format} substitution on extensionless URLs.
// Domestic sources prefer the HMAC-authenticated mainland transfer endpoint and fall back
// seamlessly to bounded local spooling plus retried HTTP/1.1 COS uploads.
func StageMPSSourceVideo(ctx context.Context, channelKey, proxy, publicTaskID, videoURL, ext string) error {
	if strings.TrimSpace(publicTaskID) == "" {
		return &MPSStageError{Kind: "unavailable"}
	}
	region, bucket, secretID, secretKey, err := tencentmps.ParseStorage(channelKey)
	if err != nil {
		return &MPSStageError{Kind: "unavailable"}
	}
	verifyClient, err := GetHttpClientWithProxy(proxy)
	if err != nil {
		return &MPSStageError{Kind: "unavailable"}
	}
	stageCtx, cancel := context.WithTimeout(ctx, mpsStageTotalTimeout)
	defer cancel()

	s := system_setting.GetFetchSetting()
	policy, err := common.NewSSRFProtection(false, s.DomainFilterMode, s.IpFilterMode, s.DomainList, s.IpList, s.AllowedPorts, true)
	if err != nil {
		return &MPSStageError{Kind: "unavailable"}
	}
	if err := validateReferenceVideoURL(videoURL, policy); err != nil {
		return &MPSStageError{Kind: "invalid_source"}
	}

	contentType := "video/mp4"
	if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(ext), "."), "mov") {
		contentType = "video/quicktime"
	}
	objectKey := tencentmps.StagingInputObjectKey(publicTaskID, ext)

	staged, domesticErr := tryDomesticMPSStageTransfer(stageCtx, verifyClient, proxy, region, bucket, objectKey, secretID, secretKey, publicTaskID, videoURL)
	if staged {
		return nil
	}

	select {
	case mpsStageSpoolSem <- struct{}{}:
		defer func() { <-mpsStageSpoolSem }()
	case <-stageCtx.Done():
		stageErr := classifyMPSStageFailure(ctx, stageCtx, stageCtx.Err(), false)
		logger.LogWarn(ctx, fmt.Sprintf("MPS input staging spool wait failed task=%s kind=%s region=%s", publicTaskID, stageErr.Kind, region))
		return stageErr
	}

	spool, err := os.CreateTemp("", "mps-stage-*.bin")
	if err != nil {
		return &MPSStageError{Kind: "unavailable"}
	}
	spoolName := spool.Name()
	defer func() {
		_ = spool.Close()
		_ = os.Remove(spoolName)
	}()

	written, downloadStalled, dlErr := downloadMPSSourceToSpool(stageCtx, policy, videoURL, spool, domesticErr)
	if dlErr != nil {
		var stageErr *MPSStageError
		if !errors.As(dlErr, &stageErr) {
			stageErr = classifyMPSStageFailure(ctx, stageCtx, dlErr, downloadStalled)
		}
		logger.LogWarn(ctx, fmt.Sprintf("MPS input staging source download failed task=%s kind=%s region=%s", publicTaskID, stageErr.Kind, region))
		return stageErr
	}

	uploadStalled, upErr := uploadMPSSpooledObject(stageCtx, verifyClient, proxy, region, bucket, objectKey, contentType, spool, written, secretID, secretKey)
	if upErr != nil {
		stageErr := classifyMPSStageFailure(ctx, stageCtx, upErr, uploadStalled)
		logger.LogWarn(ctx, fmt.Sprintf("MPS input staging COS upload failed task=%s kind=%s region=%s bytes=%d", publicTaskID, stageErr.Kind, region, written))
		return stageErr
	}
	return nil
}

type stallWatchdogReader struct {
	r           io.Reader
	expected    int64
	read        int64
	stallWindow time.Duration
	finishGrace time.Duration
	timer       *time.Timer
}

func newStallWatchdogReader(r io.Reader, expected int64, stallWindow, finishGrace time.Duration, onStall func()) *stallWatchdogReader {
	return &stallWatchdogReader{
		r:           r,
		expected:    expected,
		stallWindow: stallWindow,
		finishGrace: finishGrace,
		timer:       time.AfterFunc(stallWindow, onStall),
	}
}

func (w *stallWatchdogReader) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.read += int64(n)
		if w.expected > 0 && w.read >= w.expected && w.finishGrace > 0 {
			w.timer.Reset(w.finishGrace)
		} else {
			w.timer.Reset(w.stallWindow)
		}
	} else if err == io.EOF && w.finishGrace > 0 {
		w.timer.Reset(w.finishGrace)
	}
	return n, err
}

func (w *stallWatchdogReader) Close() {
	if w != nil && w.timer != nil {
		w.timer.Stop()
	}
}

func tryDomesticMPSStageTransfer(stageCtx context.Context, verifyClient *http.Client, proxy, region, bucket, objectKey, secretID, secretKey, publicTaskID, videoURL string) (bool, *MPSStageError) {
	if strings.TrimSpace(proxy) != "" || !cosMainlandRegion.MatchString(region) || !isDomesticMediaSourceURL(videoURL) {
		return false, nil
	}
	delivery := getImageDelivery()
	if delivery == nil || delivery.keyring == nil {
		return false, nil
	}
	domestic := strings.TrimRight(strings.TrimSpace(delivery.domesticTransferURL), "/")
	if domestic == "" {
		return false, nil
	}
	targetURL, err := tencentmps.PresignCOSPutStagingURL(region, bucket, objectKey, secretID, secretKey, time.Now(), mediaTransferVideoPutTTL)
	if err != nil {
		return false, &MPSStageError{Kind: "unavailable"}
	}
	domesticCtx, cancel := context.WithTimeout(stageCtx, mpsStageDomesticTimeout)
	defer cancel()
	payload := map[string]any{
		"object_key": objectKey,
		"source_url": videoURL,
		"target_url": targetURL,
		"expires_at": time.Now().Unix() + 90,
		"max_bytes":  MediaToolVideoMaxBytes,
	}
	size, transferErr := transferVideoControl(domesticCtx, domestic, delivery.keyring, "/internal/mps-stage-transfer", "mps-stage-transfer-v1", payload)
	if transferErr != nil {
		var control *videoTransferError
		if !errors.As(transferErr, &control) || control == nil || control.Code != "cos_object_exists" || size <= 0 {
			code := "request_failed"
			var workerStatus, storageStatus int
			if control != nil {
				if control.Code != "" {
					code = control.Code
				}
				workerStatus = control.WorkerStatus
				storageStatus = control.StorageStatus
			}
			logger.LogWarn(stageCtx, fmt.Sprintf("MPS domestic stage transfer unavailable task=%s code=%s worker_status=%d storage_status=%d falling_back=true", publicTaskID, code, workerStatus, storageStatus))
			kind := "unavailable"
			if errors.Is(domesticCtx.Err(), context.DeadlineExceeded) || workerStatus == http.StatusGatewayTimeout || workerStatus == http.StatusRequestTimeout {
				kind = "timeout"
			}
			return false, &MPSStageError{Kind: kind}
		}
	}
	headCtx, headCancel := context.WithTimeout(stageCtx, mpsStageHeadVerifyTimeout)
	defer headCancel()
	headSize, _, headErr := tencentmps.HeadCOSStagingObject(headCtx, verifyClient, region, bucket, objectKey, secretID, secretKey, time.Now())
	if headErr != nil || headSize != size || headSize <= 0 || headSize > MediaToolVideoMaxBytes {
		_ = tencentmps.DeleteCOSStagingObject(headCtx, verifyClient, region, bucket, objectKey, secretID, secretKey, time.Now())
		logger.LogWarn(stageCtx, fmt.Sprintf("MPS domestic stage transfer verify mismatch task=%s falling_back=true", publicTaskID))
		return false, &MPSStageError{Kind: "unavailable"}
	}
	return true, nil
}

func downloadMPSSourceToSpool(stageCtx context.Context, policy *common.SSRFProtection, videoURL string, spool *os.File, domesticErr *MPSStageError) (int64, bool, error) {
	var lastErr error
	anyStalled := false
	for attempt := 0; attempt < 2; attempt++ {
		if err := stageCtx.Err(); err != nil {
			return 0, anyStalled, err
		}
		if err := spool.Truncate(0); err != nil {
			return 0, anyStalled, &MPSStageError{Kind: "unavailable"}
		}
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			return 0, anyStalled, &MPSStageError{Kind: "unavailable"}
		}
		srcClient, err := newProtectedDownloadClient(policy)
		if err != nil {
			return 0, anyStalled, &MPSStageError{Kind: "unavailable"}
		}
		closeIdle := func() {}
		if transport, ok := srcClient.Transport.(*http.Transport); ok {
			transport.ForceAttemptHTTP2 = false
			transport.DisableKeepAlives = true
			transport.ResponseHeaderTimeout = mpsStageStallTimeout
			closeIdle = transport.CloseIdleConnections
		}
		srcClient.Timeout = 0
		srcClient.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many video redirects")
			}
			return validateReferenceVideoURL(next.URL.String(), policy)
		}

		attemptCtx, attemptCancel := context.WithCancel(stageCtx)
		var stalled atomic.Bool
		req, reqErr := http.NewRequestWithContext(attemptCtx, http.MethodGet, videoURL, nil)
		if reqErr != nil {
			attemptCancel()
			closeIdle()
			return 0, anyStalled, &MPSStageError{Kind: "invalid_source"}
		}
		req.Header.Set("Accept", "video/mp4,video/quicktime,video/*;q=0.8")
		req.Header.Set("Accept-Encoding", "identity")
		resp, doErr := srcClient.Do(req)
		if doErr != nil {
			if errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
				anyStalled = true
			}
			attemptCancel()
			closeIdle()
			lastErr = doErr
			continue
		}
		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			_ = resp.Body.Close()
			attemptCancel()
			closeIdle()
			if status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooManyRequests {
				return 0, anyStalled, &MPSStageError{Kind: "invalid_source"}
			}
			lastErr = fmt.Errorf("source video HTTP %d", status)
			continue
		}
		// Keep the API-host local spool fallback bounded at 200 MiB to protect host disk
		// and outbound bandwidth; >200 MiB..1 GiB tool videos stream COS-to-COS via the
		// Guangzhou intranet transfer path above with zero API-host payload bytes.
		if resp.ContentLength > MediaToolVideoMaxBytes {
			_ = resp.Body.Close()
			attemptCancel()
			closeIdle()
			return 0, anyStalled, &MPSStageError{Kind: "invalid_source"}
		}
		if resp.ContentLength > SeedanceReferenceVideoMaxBytes {
			_ = resp.Body.Close()
			attemptCancel()
			closeIdle()
			if domesticErr != nil {
				return 0, anyStalled, domesticErr
			}
			return 0, anyStalled, &MPSStageError{Kind: "local_limit"}
		}
		watchdog := newStallWatchdogReader(resp.Body, resp.ContentLength, mpsStageStallTimeout, 0, func() {
			stalled.Store(true)
			attemptCancel()
		})
		written, copyErr := io.Copy(spool, io.LimitReader(watchdog, SeedanceReferenceVideoMaxBytes+1))
		watchdog.Close()
		_ = resp.Body.Close()
		if stalled.Load() || errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
			anyStalled = true
		}
		attemptCancel()
		closeIdle()
		if copyErr == nil && written <= 0 {
			return 0, anyStalled, &MPSStageError{Kind: "invalid_source"}
		}
		if written > SeedanceReferenceVideoMaxBytes {
			if domesticErr != nil {
				return 0, anyStalled, domesticErr
			}
			return 0, anyStalled, &MPSStageError{Kind: "local_limit"}
		}
		if copyErr == nil && (resp.ContentLength <= 0 || written == resp.ContentLength) {
			return written, anyStalled, nil
		}
		if copyErr != nil {
			lastErr = copyErr
		} else {
			lastErr = io.ErrUnexpectedEOF
		}
	}
	return 0, anyStalled, lastErr
}

func newMPSStagingUploadClient(proxyURL string) (*http.Client, func(), error) {
	base, err := GetHttpClientWithProxy(proxyURL)
	if err != nil {
		return nil, nil, err
	}
	if base == nil {
		tr := &http.Transport{
			ForceAttemptHTTP2:     false,
			DisableKeepAlives:     true,
			DialContext:           relayDialContext(),
			TLSHandshakeTimeout:   relayTLSHandshakeTimeout,
			ResponseHeaderTimeout: mpsStageFinishGrace,
			ExpectContinueTimeout: relayExpectContinueTimeout,
		}
		return &http.Client{Transport: tr}, tr.CloseIdleConnections, nil
	}
	if tr, ok := base.Transport.(*http.Transport); ok && tr != nil {
		cloned := tr.Clone()
		cloned.ForceAttemptHTTP2 = false
		cloned.DisableKeepAlives = true
		cloned.MaxIdleConns = 1
		cloned.MaxIdleConnsPerHost = 1
		cloned.ResponseHeaderTimeout = mpsStageFinishGrace
		return &http.Client{Transport: cloned}, cloned.CloseIdleConnections, nil
	}
	copied := *base
	copied.Timeout = 0
	return &copied, func() {}, nil
}

func nonRetryableMPSStagePutError(err error) bool {
	if err == nil {
		return false
	}
	const prefix = "MPS staging object PUT HTTP "
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		return false
	}
	code, parseErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(msg, prefix)))
	return parseErr == nil && code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
}

func uploadMPSSpooledObject(stageCtx context.Context, verifyClient *http.Client, proxy, region, bucket, objectKey, contentType string, spool *os.File, written int64, secretID, secretKey string) (bool, error) {
	var lastErr error
	anyStalled := false
	for attempt := 0; attempt < 3; attempt++ {
		if err := stageCtx.Err(); err != nil {
			return anyStalled, err
		}
		if _, seekErr := spool.Seek(0, io.SeekStart); seekErr != nil {
			return anyStalled, seekErr
		}
		putClient, closePut, clientErr := newMPSStagingUploadClient(proxy)
		if clientErr != nil {
			return anyStalled, clientErr
		}
		attemptCtx, attemptCancel := context.WithCancel(stageCtx)
		var stalled atomic.Bool
		watchdog := newStallWatchdogReader(io.LimitReader(spool, written), written, mpsStageStallTimeout, mpsStageFinishGrace, func() {
			stalled.Store(true)
			attemptCancel()
		})
		putErr := tencentmps.PutCOSStagingObject(attemptCtx, putClient, region, bucket, objectKey, contentType, watchdog, written, secretID, secretKey, time.Now())
		watchdog.Close()
		if stalled.Load() || errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
			anyStalled = true
		}
		attemptCancel()
		closePut()
		if putErr == nil {
			return anyStalled, nil
		}
		lastErr = putErr
		if stageCtx.Err() == nil {
			headCtx, headCancel := context.WithTimeout(stageCtx, mpsStageHeadVerifyTimeout)
			headSize, _, headErr := tencentmps.HeadCOSStagingObject(headCtx, verifyClient, region, bucket, objectKey, secretID, secretKey, time.Now())
			headCancel()
			if headErr == nil && headSize == written {
				return anyStalled, nil
			}
		}
		if nonRetryableMPSStagePutError(putErr) || attempt == 2 {
			break
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-timer.C:
		case <-stageCtx.Done():
			timer.Stop()
			return anyStalled, stageCtx.Err()
		}
	}
	return anyStalled, lastErr
}

func classifyMPSStageFailure(parentCtx, stageCtx context.Context, err error, stalled bool) *MPSStageError {
	if parentCtx != nil && parentCtx.Err() != nil && !errors.Is(parentCtx.Err(), context.DeadlineExceeded) {
		return &MPSStageError{Kind: "unavailable"}
	}
	if stalled || errors.Is(err, context.DeadlineExceeded) || (stageCtx != nil && errors.Is(stageCtx.Err(), context.DeadlineExceeded)) {
		return &MPSStageError{Kind: "timeout"}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &MPSStageError{Kind: "timeout"}
	}
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "deadline exceeded") || strings.Contains(lower, "timeout") {
			return &MPSStageError{Kind: "timeout"}
		}
	}
	return &MPSStageError{Kind: "unavailable"}
}

// CleanupMPSStagedInput performs best-effort deletion of transient staged input objects.
func CleanupMPSStagedInput(ctx context.Context, channelKey, proxy, publicTaskID string) {
	if strings.TrimSpace(publicTaskID) == "" {
		return
	}
	region, bucket, secretID, secretKey, err := tencentmps.ParseStorage(channelKey)
	if err != nil {
		return
	}
	client, err := GetHttpClientWithProxy(proxy)
	if err != nil {
		return
	}
	cleanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	now := time.Now()
	for _, ext := range []string{"mp4", "mov"} {
		_ = tencentmps.DeleteCOSStagingObject(cleanCtx, client, region, bucket, tencentmps.StagingInputObjectKey(publicTaskID, ext), secretID, secretKey, now)
	}
}

// CleanupMPSStagedInputForTask cleans up any staged COS input object held by a terminal MPS task.
func CleanupMPSStagedInputForTask(ctx context.Context, task *model.Task) {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) || strings.TrimSpace(task.TaskID) == "" {
		return
	}
	ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(task)
	if err != nil {
		return
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return
	}
	cleanCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	now := time.Now()
	for _, ext := range []string{"mp4", "mov"} {
		_ = tencentmps.DeleteCOSStagingObject(cleanCtx, client, region, bucket, tencentmps.StagingInputObjectKey(task.TaskID, ext), secretID, secretKey, now)
	}
}

// CleanupMPSTransferredTaskStaging deletes transient COS staging objects only after
// CompleteVideoDelivery has durably committed the managed object receipt.
func CleanupMPSTransferredTaskStaging(ctx context.Context, taskRowID int64) {
	if taskRowID <= 0 || model.DB == nil {
		return
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).First(&task, taskRowID).Error; err != nil || !constant.IsMPSTaskPlatform(task.Platform) {
		return
	}
	ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(&task)
	if err != nil {
		return
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return
	}
	cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now()
	if path, pathErr := mpsStagingPathFromTask(cleanCtx, &task); pathErr == nil {
		if delErr := tencentmps.DeleteCOSStagingObject(cleanCtx, client, region, bucket, path, secretID, secretKey, now); delErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("MPS staging object cleanup deferred for task %s", task.TaskID))
		}
	}
	hexID := tencentmps.StagingObjectHex(task.TaskID)
	for _, ext := range []string{"mp4", "mov"} {
		_ = tencentmps.DeleteCOSStagingObject(cleanCtx, client, region, bucket, tencentmps.StagingPrefix+hexID+"."+ext, secretID, secretKey, now)
		_ = tencentmps.DeleteCOSStagingObject(cleanCtx, client, region, bucket, tencentmps.StagingInputObjectKey(task.TaskID, ext), secretID, secretKey, now)
	}
	cleanupMPSTaskSubtitleStaging(cleanCtx, &task, client, region, bucket, secretID, secretKey, now)
}

// MPSSubtitleSnapshot is the canonical JSON schema persisted in task.Data for
// SmartErase OCR / translated subtitle artifacts across polling and task projection.
type MPSSubtitleSnapshot struct {
	SubtitleFormat        string `json:"subtitle_format,omitempty"`
	OriginSubtitlePath    string `json:"origin_subtitle_path,omitempty"`
	OriginSubtitleText    string `json:"origin_subtitle_text,omitempty"`
	TranslateSubtitlePath string `json:"translate_subtitle_path,omitempty"`
	TranslateSubtitleText string `json:"translate_subtitle_text,omitempty"`
	TranslateDstLang      string `json:"translate_dst_lang,omitempty"`
}

// MPSSmartEraseSubtitles holds extracted and/or translated subtitle files persisted in task.Data.
type MPSSmartEraseSubtitles struct {
	Format                string `json:"format,omitempty"`
	OriginText            string `json:"origin_text,omitempty"`
	TranslatedText        string `json:"translated_text,omitempty"`
	TargetLang            string `json:"target_lang,omitempty"`
	OriginStagingPath     string `json:"-"`
	TranslatedStagingPath string `json:"-"`
}

func mpsSubtitlesFromTask(ctx context.Context, task *model.Task) *MPSSmartEraseSubtitles {
	if task == nil || task.Platform != constant.TaskPlatformMPSSubtitleErase {
		return nil
	}
	rawData := task.Data
	if len(rawData) == 0 && model.DB != nil && task.ID > 0 {
		var row struct {
			Data []byte
		}
		if err := model.DB.WithContext(ctx).Model(&model.Task{}).Select("data").Where("id = ?", task.ID).Scan(&row).Error; err == nil {
			rawData = row.Data
		}
	}
	if len(rawData) == 0 {
		return nil
	}
	var snap MPSSubtitleSnapshot
	if common.Unmarshal(rawData, &snap) != nil {
		return nil
	}
	if model.DB != nil && task.ID > 0 && ((snap.OriginSubtitlePath != "" && snap.OriginSubtitleText == "") || (snap.TranslateSubtitlePath != "" && snap.TranslateSubtitleText == "")) {
		var row struct {
			Data []byte
		}
		if err := model.DB.WithContext(ctx).Model(&model.Task{}).Select("data").Where("id = ?", task.ID).Scan(&row).Error; err == nil && len(row.Data) > 0 {
			var refreshed MPSSubtitleSnapshot
			if common.Unmarshal(row.Data, &refreshed) == nil {
				task.Data = row.Data
				snap = refreshed
			}
		}
	}
	if snap.OriginSubtitleText == "" && snap.TranslateSubtitleText == "" && snap.OriginSubtitlePath == "" && snap.TranslateSubtitlePath == "" {
		return nil
	}
	format := strings.ToLower(strings.TrimSpace(snap.SubtitleFormat))
	if format == "" {
		if _, f, ok := tencentmps.ValidStagingSubtitlePath(snap.OriginSubtitlePath); ok {
			format = f
		} else if _, f2, ok2 := tencentmps.ValidStagingSubtitlePath(snap.TranslateSubtitlePath); ok2 {
			format = f2
		} else {
			format = "srt"
		}
	}
	return &MPSSmartEraseSubtitles{
		Format:                format,
		OriginText:            snap.OriginSubtitleText,
		TranslatedText:        snap.TranslateSubtitleText,
		TargetLang:            strings.TrimSpace(snap.TranslateDstLang),
		OriginStagingPath:     snap.OriginSubtitlePath,
		TranslatedStagingPath: snap.TranslateSubtitlePath,
	}
}

// persistMPSTaskSubtitles atomically merges hydrated subtitle text into the locked
// task.Data JSON row (SELECT ... FOR UPDATE) without clobbering output_path or
// concurrently hydrated sibling subtitle fields.
func persistMPSTaskSubtitles(ctx context.Context, task *model.Task, subs *MPSSmartEraseSubtitles) (originPersisted bool, transPersisted bool) {
	if task == nil || subs == nil || model.DB == nil || task.ID <= 0 {
		return false, false
	}
	var committedData []byte
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "data").First(&current, task.ID).Error; err != nil {
			return err
		}
		if len(current.Data) == 0 {
			return errors.New("MPS task data snapshot is empty")
		}
		doc := map[string]any{}
		if err := common.Unmarshal(current.Data, &doc); err != nil {
			return err
		}
		if subs.Format != "" {
			doc["subtitle_format"] = subs.Format
		} else if existingFmt, ok := doc["subtitle_format"].(string); ok && existingFmt != "" {
			subs.Format = existingFmt
		}
		if subs.OriginText != "" {
			doc["origin_subtitle_text"] = subs.OriginText
		} else if existingOrigin, ok := doc["origin_subtitle_text"].(string); ok && existingOrigin != "" {
			subs.OriginText = existingOrigin
		}
		if subs.TranslatedText != "" {
			doc["translate_subtitle_text"] = subs.TranslatedText
		} else if existingTrans, ok := doc["translate_subtitle_text"].(string); ok && existingTrans != "" {
			subs.TranslatedText = existingTrans
		}
		if subs.TargetLang != "" {
			doc["translate_dst_lang"] = subs.TargetLang
		} else if existingLang, ok := doc["translate_dst_lang"].(string); ok && existingLang != "" {
			subs.TargetLang = existingLang
		}
		encoded, err := common.Marshal(doc)
		if err != nil {
			return err
		}
		res := tx.Model(&model.Task{}).Where("id = ?", current.ID).Update("data", encoded)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		originTxt, _ := doc["origin_subtitle_text"].(string)
		transTxt, _ := doc["translate_subtitle_text"].(string)
		originPersisted = originTxt != ""
		transPersisted = transTxt != ""
		committedData = encoded
		return nil
	})
	if err != nil {
		return false, false
	}
	task.Data = committedData
	return originPersisted, transPersisted
}

func readServiceSubtitleWithRetry(ctx context.Context, client *http.Client, region, bucket, cleanPath, secretID, secretKey string, now time.Time) (string, string, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		txt, fmtExt, err := mpsServiceSubtitleReader(readCtx, client, region, bucket, cleanPath, secretID, secretKey, now)
		cancel()
		if err == nil && txt != "" {
			return txt, fmtExt, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return "", "", lastErr
}

func hydrateMissingMPSSubtitles(ctx context.Context, subs *MPSSmartEraseSubtitles, client *http.Client, region, bucket, secretID, secretKey string, now time.Time) bool {
	if subs == nil || client == nil {
		return false
	}
	changed := false
	if subs.OriginText == "" && subs.OriginStagingPath != "" {
		if cleanPath, _, ok := tencentmps.ValidStagingSubtitlePath(subs.OriginStagingPath); ok {
			if txt, fmtExt, err := readServiceSubtitleWithRetry(ctx, client, region, bucket, cleanPath, secretID, secretKey, now); err == nil && txt != "" {
				subs.OriginText = txt
				if subs.Format == "" {
					subs.Format = fmtExt
				}
				changed = true
			}
		}
	}
	if subs.TranslatedText == "" && subs.TranslatedStagingPath != "" {
		if cleanPath, _, ok := tencentmps.ValidStagingSubtitlePath(subs.TranslatedStagingPath); ok {
			if txt, fmtExt, err := readServiceSubtitleWithRetry(ctx, client, region, bucket, cleanPath, secretID, secretKey, now); err == nil && txt != "" {
				subs.TranslatedText = txt
				if subs.Format == "" {
					subs.Format = fmtExt
				}
				changed = true
			}
		}
	}
	return changed
}

// cleanupMPSTaskSubtitleStaging ensures paid OCR/translated subtitle objects are never deleted
// from COS before their respective text has been durably persisted in task.Data.
func cleanupMPSTaskSubtitleStaging(ctx context.Context, task *model.Task, client *http.Client, region, bucket, secretID, secretKey string, now time.Time) {
	subs := mpsSubtitlesFromTask(ctx, task)
	if subs == nil {
		return
	}
	originPersisted := subs.OriginText != ""
	transPersisted := subs.TranslatedText != ""
	if (subs.OriginStagingPath != "" && !originPersisted) || (subs.TranslatedStagingPath != "" && !transPersisted) {
		if hydrateMissingMPSSubtitles(ctx, subs, client, region, bucket, secretID, secretKey, now) {
			originPersisted, transPersisted = persistMPSTaskSubtitles(ctx, task, subs)
		}
	}
	if cleanOrigin, _, ok := tencentmps.ValidStagingSubtitlePath(subs.OriginStagingPath); ok {
		if originPersisted {
			_ = tencentmps.DeleteCOSStagingObject(ctx, client, region, bucket, cleanOrigin, secretID, secretKey, now)
		} else {
			logger.LogWarn(ctx, fmt.Sprintf("MPS origin subtitle staging retained pending hydration task=%s", task.TaskID))
		}
	}
	if cleanTrans, _, ok := tencentmps.ValidStagingSubtitlePath(subs.TranslatedStagingPath); ok {
		if transPersisted {
			_ = tencentmps.DeleteCOSStagingObject(ctx, client, region, bucket, cleanTrans, secretID, secretKey, now)
		} else {
			logger.LogWarn(ctx, fmt.Sprintf("MPS translated subtitle staging retained pending hydration task=%s", task.TaskID))
		}
	}
}

// GetMPSTaskSubtitles returns extracted/translated subtitle content for a completed SmartErase task,
// falling back to a bounded COS staging read (and transactionally persisting into task.Data) if poll-time hydration missed it.
func GetMPSTaskSubtitles(ctx context.Context, task *model.Task) (*MPSSmartEraseSubtitles, bool) {
	if task == nil || task.Platform != constant.TaskPlatformMPSSubtitleErase || task.Status != model.TaskStatusSuccess || task.ResultHidden() {
		return nil, false
	}
	subs := mpsSubtitlesFromTask(ctx, task)
	if subs == nil {
		return nil, false
	}
	if (subs.OriginText == "" && subs.OriginStagingPath != "") || (subs.TranslatedText == "" && subs.TranslatedStagingPath != "") {
		if ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(task); err == nil {
			if client, clientErr := GetHttpClientWithProxy(ch.GetSetting().Proxy); clientErr == nil {
				hydrateCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				now := time.Now()
				if hydrateMissingMPSSubtitles(hydrateCtx, subs, client, region, bucket, secretID, secretKey, now) {
					originPersisted, transPersisted := persistMPSTaskSubtitles(ctx, task, subs)
					if task.PrivateData.VideoDeliveryState == "ready" {
						if cleanOrigin, _, ok := tencentmps.ValidStagingSubtitlePath(subs.OriginStagingPath); ok && originPersisted {
							_ = tencentmps.DeleteCOSStagingObject(hydrateCtx, client, region, bucket, cleanOrigin, secretID, secretKey, now)
						}
						if cleanTrans, _, ok := tencentmps.ValidStagingSubtitlePath(subs.TranslatedStagingPath); ok && transPersisted {
							_ = tencentmps.DeleteCOSStagingObject(hydrateCtx, client, region, bucket, cleanTrans, secretID, secretKey, now)
						}
					}
				}
			}
		}
	}
	if subs.OriginText == "" && subs.TranslatedText == "" {
		return nil, false
	}
	return subs, true
}

// IsSmartEraseRoute reports whether requestPath targets the unified /v1/video-smart-erase/* surface.
func IsSmartEraseRoute(requestPath string) bool {
	return strings.HasPrefix(requestPath, "/v1/video-smart-erase/")
}

// MPSEraseReceiptForRoute selects the smart-erase or subtitle-erase receipt envelope for requestPath.
func MPSEraseReceiptForRoute(ctx context.Context, task *model.Task, requestPath string) map[string]any {
	if IsSmartEraseRoute(requestPath) {
		return MPSSmartEraseReceipt(ctx, task)
	}
	return MPSSubtitleEraseReceipt(ctx, task)
}

// MediaUpscaleReceipt returns the unified receipt for /v1/media-upscale/tasks*.
func MediaUpscaleReceipt(ctx context.Context, task *model.Task) map[string]any {
	if task != nil && task.Platform == constant.TaskPlatformMPSUpscale {
		return buildMPSTaskReceipt(ctx, task, "media.upscale.task", "/v1/media-upscale/tasks/"+task.TaskID, "upscale_failed")
	}
	return FalUpscaleReceipt(ctx, task)
}

// MPSSubtitleEraseReceipt returns the receipt for /v1/video-subtitle-erase/tasks*.
func MPSSubtitleEraseReceipt(ctx context.Context, task *model.Task) map[string]any {
	return buildMPSTaskReceipt(ctx, task, "video.subtitle_erase.task", "/v1/video-subtitle-erase/tasks/"+task.TaskID, "subtitle_erase_failed")
}

// MPSSmartEraseReceipt returns the receipt for /v1/video-smart-erase/tasks*.
func MPSSmartEraseReceipt(ctx context.Context, task *model.Task) map[string]any {
	return buildMPSTaskReceipt(ctx, task, "video.smart_erase.task", "/v1/video-smart-erase/tasks/"+task.TaskID, "smart_erase_failed")
}

func buildMPSTaskReceipt(ctx context.Context, task *model.Task, objectName, pollURL, failCode string) map[string]any {
	usage := model.TaskUsageDisplayOf(task)
	out := map[string]any{
		"id":             task.TaskID,
		"task_id":        task.TaskID,
		"object":         objectName,
		"model":          task.Properties.OriginModelName,
		"media_type":     "video",
		"status":         task.Status.ToVideoStatus(),
		"created_at":     task.SubmitTime,
		"poll_url":       pollURL,
		"quota":          task.Quota,
		"reserved_quota": usage.ReservedQuota,
		"charged_quota":  usage.ChargedQuota,
		"usage_state":    usage.State,
	}
	switch task.Status {
	case model.TaskStatusSubmitting:
		out["status"] = "queued"
	case model.TaskStatusReconciling:
		out["status"] = "unknown"
	case model.TaskStatusSuccess:
		out["generation_status"], out["delivery_status"] = "completed", "pending"
		out["status"] = "in_progress"
		if task.PrivateData.VideoDeliveryState == "failed" {
			errCode := task.PrivateData.VideoDeliveryErrorCode
			if errCode == "" {
				errCode = "delivery_failed"
			}
			if CompensateFailedMPSVideoDelivery(ctx, task.ID, errCode) && model.DB != nil && task.ID > 0 {
				var refreshed model.Task
				if model.DB.WithContext(ctx).First(&refreshed, task.ID).Error == nil {
					*task = refreshed
					usage = model.TaskUsageDisplayOf(task)
					out["quota"] = task.Quota
					out["reserved_quota"] = usage.ReservedQuota
					out["charged_quota"] = usage.ChargedQuota
					out["usage_state"] = usage.State
				}
			}
			out["status"], out["delivery_status"] = "failed", "failed"
			if task.PrivateData.BillingState == model.TaskBillingRefunded {
				out["billing_status"] = "refunded"
			} else {
				out["billing_status"] = "settled"
			}
			out["error"] = map[string]string{
				"code":    mpsPublicDeliveryErrorCode(errCode, "delivery_failed"),
				"message": mpsDeliveryFailureMessage(task, errCode),
			}
			return out
		} else if task.PrivateData.VideoDeliveryState != "" || task.PrivateData.MediaProtocol == constant.ManagedMediaProtocolV1 {
			if resultURL, err := MPSVideoResultURL(ctx, task); err == nil {
				out["status"], out["delivery_status"], out["result_url"] = "completed", "ready", resultURL
			}
		} else {
			ready, tooLarge := checkMPSStagingStatus(ctx, task)
			if ready {
				contentPath := pollURL + "/content"
				out["status"], out["delivery_status"] = "completed", "ready"
				out["result_url"], out["content_url"] = standaloneMPSResultURL(contentPath), contentPath
			} else if tooLarge {
				if CompensateFailedMPSVideoDelivery(ctx, task.ID, "result_too_large") && model.DB != nil && task.ID > 0 {
					var refreshed model.Task
					if model.DB.WithContext(ctx).First(&refreshed, task.ID).Error == nil {
						*task = refreshed
						usage = model.TaskUsageDisplayOf(task)
						out["quota"] = task.Quota
						out["reserved_quota"] = usage.ReservedQuota
						out["charged_quota"] = usage.ChargedQuota
						out["usage_state"] = usage.State
					}
				}
				out["status"], out["delivery_status"] = "failed", "failed"
				if task.PrivateData.BillingState == model.TaskBillingRefunded {
					out["billing_status"] = "refunded"
				} else {
					out["billing_status"] = "settled"
				}
				out["error"] = map[string]string{
					"code":    "result_too_large",
					"message": mpsDeliveryFailureMessage(task, "result_too_large"),
				}
				return out
			}
		}
		out["billing_status"] = "settled"
		if task.Platform == constant.TaskPlatformMPSSubtitleErase {
			if subs, ok := GetMPSTaskSubtitles(ctx, task); ok {
				subMap := map[string]any{
					"format": subs.Format,
				}
				if subs.OriginText != "" {
					subMap["origin_text"] = subs.OriginText
					subMap["origin_url"] = standaloneMPSResultURL(pollURL + "/subtitles?kind=origin")
				}
				if subs.TranslatedText != "" {
					subMap["translated_text"] = subs.TranslatedText
					subMap["translated_url"] = standaloneMPSResultURL(pollURL + "/subtitles?kind=translated")
				}
				if subs.TargetLang != "" {
					subMap["target_lang"] = subs.TargetLang
				}
				out["subtitles"] = subMap
			}
		}
	case model.TaskStatusFailure:
		if task.PrivateData.BillingState == model.TaskBillingRefunded {
			out["billing_status"] = "refunded"
		}
		errCode := failCode
		if task.PrivateData.VideoDeliveryState == "failed" {
			out["delivery_status"] = "failed"
			errCode = mpsPublicDeliveryErrorCode(task.PrivateData.VideoDeliveryErrorCode, "delivery_failed")
		}
		out["error"] = map[string]string{
			"code":    errCode,
			"message": task.PublicFailReason(),
		}
	}
	if pct, ok := receiptProgressIntForStatus(task.Progress, fmt.Sprint(out["status"])); ok {
		out["progress"] = pct
	}
	return out
}

func mpsPublicDeliveryErrorCode(stored, fallback string) string {
	if stored == "result_too_large" {
		return "result_too_large"
	}
	return fallback
}

func mpsDeliveryFailureMessage(task *model.Task, code string) string {
	if task != nil && task.PrivateData.BillingState == model.TaskBillingRefunded {
		return model.MPSDeliveryRefundReason(code)
	}
	if task != nil && task.PrivateData.BillingState == model.TaskBillingSettled {
		return model.MPSDeliveryRefundPendingReason(code)
	}
	if code == "result_too_large" {
		return "输出视频体积超过单任务交付上限（2 GiB）"
	}
	return "输出视频保存失败"
}

func standaloneMPSResultURL(contentPath string) string {
	if trimmed := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"); trimmed != "" {
		if base, err := url.Parse(trimmed); err == nil && (base.Scheme == "https" || base.Scheme == "http") && base.Host != "" && base.User == nil && base.RawQuery == "" && base.Fragment == "" {
			return base.String() + contentPath
		}
	}
	return contentPath
}

// CompensateFailedMPSVideoDelivery atomically marks a settled MPS task's delivery
// failed, persists the delivery error code, refunds the settled CNY quota back
// to the user's enterprise wallet and token inside one DB transaction, and
// deletes the transient COS staging objects after commit.
func CompensateFailedMPSVideoDelivery(ctx context.Context, taskRowID int64, code string) bool {
	if taskRowID <= 0 || model.DB == nil {
		return false
	}
	if strings.TrimSpace(code) == "" {
		code = "delivery_failed"
	}
	reason := model.MPSDeliveryRefundReason(code)
	var (
		billingRes   model.TaskBillingResult
		refundedTask model.Task
	)
	err := model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, taskRowID).Error; err != nil {
			return err
		}
		if !constant.IsMPSTaskPlatform(current.Platform) || current.Status != model.TaskStatusSuccess || current.PrivateData.BillingState != model.TaskBillingSettled {
			return nil
		}
		current.PrivateData.VideoDeliveryState = "failed"
		current.PrivateData.VideoDeliveryErrorCode = code
		if err := tx.Model(&model.Task{}).Where("id = ?", current.ID).Update("private_data", current.PrivateData).Error; err != nil {
			return err
		}
		refund := current
		refund.Status = model.TaskStatusFailure
		refund.FailReason = reason
		refund.FinishTime = time.Now().Unix()
		res, err := model.CompleteTaskBillingWithDB(tx, &refund, model.TaskStatusSuccess, 0, true)
		if err != nil {
			return err
		}
		if res.Won {
			billingRes = res
			refundedTask = refund
		}
		return nil
	})
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("MPS post-settlement refund failed task_row=%d err=%v", taskRowID, err))
		return false
	}
	if billingRes.Won {
		model.PublishTaskBillingCommit(&refundedTask, billingRes)
		RecordTaskBillingCommit(ctx, &refundedTask, billingRes, reason)
		CleanupMPSTransferredTaskStaging(ctx, refundedTask.ID)
	}
	return billingRes.Won
}

func isMPSVideoTask(task *model.Task) bool {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) {
		return false
	}
	bc := task.PrivateData.BillingContext
	return bc != nil && bc.VideoSecondBilling != nil && bc.VideoSecondBilling["billing_mode"] == MPSVideoBillingMode
}

func mpsVideoFinalQuota(task *model.Task, result *relaycommon.TaskInfo) (int, error) {
	if !isMPSVideoTask(task) || result == nil || result.TaskID != task.GetUpstreamTaskID() {
		return 0, fmt.Errorf("MPS task is missing its billing snapshot or identity")
	}
	bc := task.PrivateData.BillingContext
	if bc.BillingCurrency != "CNY" && bc.BillingCurrency != "USD" {
		return 0, fmt.Errorf("MPS billing requires a CNY or USD wallet snapshot")
	}
	billing := bc.VideoSecondBilling
	sourceSeconds, _ := billing["source_seconds"].(float64)
	seconds := result.BillableSeconds
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		seconds = sourceSeconds
	}
	if seconds <= 0 {
		return 0, fmt.Errorf("MPS completion is missing billable duration")
	}
	var amount float64
	var err error
	priceKey := "output_price_cny"
	if bc.BillingCurrency == "USD" {
		priceKey = "output_price_usd"
		rateUSDPerMin, _ := billing["rate_usd_per_minute"].(float64)
		amount, err = ratio_setting.MPSVideoSellUSD(rateUSDPerMin, 1.0, seconds)
	} else {
		ratePerMin, _ := billing["rate_cny_per_minute"].(float64)
		markup, _ := billing["markup"].(float64)
		amount, err = ratio_setting.MPSVideoSellCNY(ratePerMin, markup, seconds)
	}
	if err != nil {
		return 0, err
	}
	quota := amount * common.QuotaPerUnit
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota > float64(math.MaxInt) {
		return 0, fmt.Errorf("MPS settlement exceeds quota limits")
	}
	billing["output_seconds"] = math.Max(1.0, seconds)
	billing[priceKey] = amount
	return common.QuotaFromFloat(quota), nil
}

// MPSVideoResultURL resolves a short-lived managed object store URL for a settled MPS video task.
// Standalone MPS tasks without managed object delivery never expose presigned COS staging URLs
// in receipts or redirects; their bytes are streamed through StreamMPSStagingContent instead.
func MPSVideoResultURL(ctx context.Context, task *model.Task) (string, error) {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess || task.ResultHidden() || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) {
		return "", model.ErrVideoDeliveryUnavailable
	}
	if task.PrivateData.VideoDeliveryState != "ready" || strings.TrimSpace(task.PrivateData.ResultObjectKey) == "" {
		return "", model.ErrVideoDeliveryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return managedVideoTaskURL(ctx, task.PrivateData.ResultObjectKey)
}

// VerifyMPSStagingReady checks that a settled standalone MPS task has a readable staging object
// within MaxManagedVideoBytes without returning any COS bucket or credential URL.
func VerifyMPSStagingReady(ctx context.Context, task *model.Task) bool {
	ready, _ := checkMPSStagingStatus(ctx, task)
	return ready
}

func checkMPSStagingStatus(ctx context.Context, task *model.Task) (ready bool, tooLarge bool) {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess || task.ResultHidden() || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) {
		return false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := presignMPSStagingTaskObject(ctx, task, true)
	if errors.Is(err, ErrMPSResultTooLarge) {
		return false, true
	}
	return err == nil, false
}

func headMPSStagingObjectWithAlt(ctx context.Context, client *http.Client, region, bucket, path, publicTaskID, secretID, secretKey string, now time.Time) (string, int64, string, error) {
	size, contentType, headErr := tencentmps.HeadCOSStagingObject(ctx, client, region, bucket, path, secretID, secretKey, now)
	if headErr == nil {
		return path, size, contentType, nil
	}
	var alt string
	if strings.HasSuffix(path, ".mp4") {
		alt = strings.TrimSuffix(path, ".mp4") + ".mov"
	} else if strings.HasSuffix(path, ".mov") {
		alt = strings.TrimSuffix(path, ".mov") + ".mp4"
	}
	if alt != "" {
		if altClean, ok := tencentmps.ValidStagingOutputPath(alt, publicTaskID); ok {
			if altSize, altType, altErr := tencentmps.HeadCOSStagingObject(ctx, client, region, bucket, altClean, secretID, secretKey, now); altErr == nil {
				return altClean, altSize, altType, nil
			}
		}
	}
	return path, size, contentType, headErr
}

// StreamMPSStagingContent streams a settled standalone MPS video directly from COS staging
// so neither the COS bucket host nor X-Amz-Credential=<SecretId> is ever disclosed to callers.
func StreamMPSStagingContent(ctx context.Context, w http.ResponseWriter, r *http.Request, task *model.Task) error {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess || task.ResultHidden() || (task.PrivateData.BillingState != "" && task.PrivateData.BillingState != model.TaskBillingSettled) {
		return model.ErrVideoDeliveryUnavailable
	}
	ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(task)
	if err != nil {
		return model.ErrVideoDeliveryUnavailable
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return model.ErrVideoDeliveryUnavailable
	}
	path, err := mpsStagingPathFromTask(ctx, task)
	if err != nil {
		return model.ErrVideoDeliveryUnavailable
	}
	now := time.Now()
	path, size, contentType, headErr := headMPSStagingObjectWithAlt(ctx, client, region, bucket, path, task.TaskID, secretID, secretKey, now)
	if headErr != nil || size <= 0 {
		return model.ErrVideoDeliveryUnavailable
	}
	if size > MaxManagedVideoBytes {
		if CompensateFailedMPSVideoDelivery(ctx, task.ID, "result_too_large") {
			return ErrMPSResultTooLarge
		}
		if model.DB != nil && task.ID > 0 {
			var current model.Task
			if model.DB.WithContext(ctx).First(&current, task.ID).Error == nil && current.PrivateData.BillingState != model.TaskBillingSettled {
				return ErrMPSResultTooLarge
			}
		}
		return ErrMPSResultTooLargeRefundPending
	}
	rangeHeader := ""
	if r != nil {
		rangeHeader = r.Header.Get("Range")
	}
	resp, err := tencentmps.GetCOSStagingObject(ctx, client, region, bucket, path, secretID, secretKey, rangeHeader, time.Now())
	if err != nil {
		return model.ErrVideoDeliveryUnavailable
	}
	defer resp.Body.Close()
	if strings.TrimSpace(contentType) == "" {
		contentType = resp.Header.Get("Content-Type")
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "video/") {
		if strings.HasSuffix(path, ".mov") {
			contentType = "video/quicktime"
		} else {
			contentType = "video/mp4"
		}
	}
	w.Header().Set("Content-Type", contentType)
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if val := resp.Header.Get(h); val != "" {
			w.Header().Set(h, val)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, MaxManagedVideoBytes))
	return nil
}

func mpsStagingPathFromTask(ctx context.Context, task *model.Task) (string, error) {
	var candidates []string
	if bc := task.PrivateData.BillingContext; bc != nil && bc.VideoSecondBilling != nil {
		if p, ok := bc.VideoSecondBilling["output_path"].(string); ok && p != "" {
			candidates = append(candidates, p)
		}
		if ext, ok := bc.VideoSecondBilling["output_ext"].(string); ok && ext != "" {
			candidates = append(candidates, tencentmps.StagingPrefix+tencentmps.StagingObjectHex(task.TaskID)+"."+strings.TrimPrefix(ext, "."))
		}
	}
	rawData := task.Data
	if len(rawData) == 0 && model.DB != nil && task.ID > 0 {
		var row struct {
			Data []byte
		}
		if err := model.DB.WithContext(ctx).Model(&model.Task{}).Select("data").Where("id = ?", task.ID).Scan(&row).Error; err == nil {
			rawData = row.Data
		}
	}
	if len(rawData) > 0 {
		var payload struct {
			OutputPath string `json:"output_path"`
		}
		if common.Unmarshal(rawData, &payload) == nil && payload.OutputPath != "" {
			candidates = append([]string{payload.OutputPath}, candidates...)
		}
	}
	candidates = append(candidates,
		tencentmps.StagingPrefix+tencentmps.StagingObjectHex(task.TaskID)+".mp4",
		tencentmps.StagingPrefix+tencentmps.StagingObjectHex(task.TaskID)+".mov",
	)
	seen := map[string]bool{}
	for _, raw := range candidates {
		if clean, ok := tencentmps.ValidStagingOutputPath(raw, task.TaskID); ok && !seen[clean] {
			return clean, nil
		}
		seen[raw] = true
	}
	return "", errors.New("MPS staging output path is unavailable")
}

func resolveMPSTaskStorage(task *model.Task) (ch *model.Channel, region, bucket, secretID, secretKey string, err error) {
	ch, err = model.GetChannelById(task.ChannelId, true)
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeTencent {
		return nil, "", "", "", "", errors.New("original MPS channel is unavailable")
	}
	key := task.PrivateData.Key
	if key == "" {
		if ch.ChannelInfo.IsMultiKey {
			return nil, "", "", "", "", errors.New("original MPS credential is unavailable")
		}
		key = ch.Key
	}
	region, bucket, secretID, secretKey, err = tencentmps.ParseStorage(key)
	if err != nil {
		return nil, "", "", "", "", err
	}
	return ch, region, bucket, secretID, secretKey, nil
}

func presignMPSStagingTaskObject(ctx context.Context, task *model.Task, verifyHead bool) (string, error) {
	ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(task)
	if err != nil {
		return "", err
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return "", err
	}
	path, err := mpsStagingPathFromTask(ctx, task)
	if err != nil {
		return "", err
	}
	now := time.Now()
	if verifyHead {
		var size int64
		var headErr error
		path, size, _, headErr = headMPSStagingObjectWithAlt(ctx, client, region, bucket, path, task.TaskID, secretID, secretKey, now)
		if headErr != nil || size <= 0 {
			return "", model.ErrVideoDeliveryUnavailable
		}
		if size > MaxManagedVideoBytes {
			return "", ErrMPSResultTooLarge
		}
	}
	return tencentmps.PresignCOSGetURL(region, bucket, path, secretID, secretKey, now, managedVideoReadTTL)
}

func transferMPSVideo(ctx context.Context, task *model.Task, job *model.VideoDelivery, remote interface {
	TransferVideo(context.Context, *model.VideoDelivery) (int64, error)
}, remoteOK bool) (int64, error) {
	ctx, cancel := context.WithDeadline(ctx, time.Unix(job.Deadline, 0))
	defer cancel()

	// If a previous attempt already stored the managed video object before DB commit
	// failed transiently, complete directly from the stored object without re-reading staging.
	if store, storeErr := managedVideoStore(job.ObjectKey); storeErr == nil && store != nil {
		if meta, headStoreErr := store.Head(ctx, job.ObjectKey); headStoreErr == nil && meta.SizeBytes > 0 && meta.SizeBytes <= MaxManagedVideoBytes && validVideoContentType(meta.ContentType) {
			return meta.SizeBytes, nil
		}
	}

	ch, region, bucket, secretID, secretKey, err := resolveMPSTaskStorage(task)
	if err != nil {
		return 0, err
	}
	path, err := mpsStagingPathFromTask(ctx, task)
	if err != nil {
		return 0, err
	}
	client, err := GetHttpClientWithProxy(ch.GetSetting().Proxy)
	if err != nil {
		return 0, err
	}
	now := time.Now()
	path, size, _, headErr := headMPSStagingObjectWithAlt(ctx, client, region, bucket, path, task.TaskID, secretID, secretKey, now)
	if headErr == nil && size > MaxManagedVideoBytes {
		return 0, &videoTransferError{Code: "result_too_large"}
	}
	presigned, err := tencentmps.PresignCOSGetURL(region, bucket, path, secretID, secretKey, now, 10*time.Minute)
	if err != nil {
		return 0, err
	}

	var copiedBytes int64
	if remoteOK {
		fresh := *job
		fresh.SourceURL = presigned
		copiedBytes, err = remote.TransferVideo(ctx, &fresh)
		// When COSVideoStore is configured without a remote Cloudflare/COS copier
		// endpoint (e.g. direct S3 credentials only), fall back to bounded spool Put.
		if err != nil && !getImageDelivery().hasCOSTransferEndpoint() && task.PrivateData.MediaProtocol != ManagedMediaProtocolV1 {
			remoteOK = false
		}
	}
	if !remoteOK {
		sourceCtx, cancelSource := context.WithTimeout(ctx, 6*time.Minute)
		defer cancelSource()
		copyClient := *client
		copyClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		req, reqErr := http.NewRequestWithContext(sourceCtx, http.MethodGet, presigned, nil)
		if reqErr != nil {
			return 0, reqErr
		}
		resp, doErr := copyClient.Do(req)
		if doErr != nil {
			return 0, doErr
		}
		defer resp.Body.Close()
		copiedBytes, err = storeVideoTaskContent(ctx, job.ObjectKey, resp)
	}
	if err != nil {
		return 0, err
	}
	return copiedBytes, nil
}

func RecoverMPSDelivery(ctx context.Context, task *model.Task) error {
	if task == nil || !constant.IsMPSTaskPlatform(task.Platform) || task.Status != model.TaskStatusSuccess {
		return model.ErrVideoDeliveryUnavailable
	}
	if task.PrivateData.VideoDeliveryState == "failed" {
		if task.PrivateData.VideoDeliveryErrorCode == "result_too_large" {
			if CompensateFailedMPSVideoDelivery(ctx, task.ID, "result_too_large") || task.PrivateData.BillingState != model.TaskBillingSettled {
				return ErrMPSResultTooLarge
			}
			return ErrMPSResultTooLargeRefundPending
		}
		state, err := model.RetryFailedVideoDelivery(model.DB.WithContext(ctx), task.TaskID)
		if err != nil {
			return err
		}
		task.PrivateData.VideoDeliveryState = state
		return nil
	}
	if common.GetEnvOrDefaultBool("SEEDANCE_MANAGED_DELIVERY", false) || task.PrivateData.MediaProtocol == constant.ManagedMediaProtocolV1 {
		return model.EnsureVideoDelivery(model.DB.WithContext(ctx), task)
	}
	return nil
}
