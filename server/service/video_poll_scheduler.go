package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

const (
	videoPollErrorCodeEmptyOutput     = "empty_output"
	videoPollEmptyOutputFailThreshold = 8
)

type ContextTaskPollingAdaptor interface {
	FetchTaskWithContext(context.Context, string, string, map[string]any, string) (*http.Response, error)
}

type ContextTaskResultParser interface {
	ParseTaskResultWithContext(context.Context, []byte) (*relaycommon.TaskInfo, error)
}

func parsePolledTaskResult(ctx context.Context, adaptor TaskPollingAdaptor, body []byte) (*relaycommon.TaskInfo, error) {
	if parser, ok := adaptor.(ContextTaskResultParser); ok {
		return parser.ParseTaskResultWithContext(ctx, body)
	}
	return adaptor.ParseTaskResult(body)
}

type videoPollHTTPError struct {
	Status     int
	RetryAfter time.Duration
	Cause      error
}

func (e *videoPollHTTPError) Error() string { return fmt.Sprintf("video status HTTP %d", e.Status) }
func (e *videoPollHTTPError) Unwrap() error { return e.Cause }
func videoPollRetryAfter(value string, now time.Time) time.Duration {
	if n, err := strconv.Atoi(value); err == nil && n > 0 {
		return time.Duration(min(n, 86400)) * time.Second
	}
	if t, err := http.ParseTime(value); err == nil && t.After(now) {
		return min(t.Sub(now), 24*time.Hour)
	}
	return 0
}
func videoPollDelay(failures int, interval time.Duration, retryAfter time.Duration) time.Duration {
	if failures == 0 {
		return interval + time.Duration(common.GetRandomInt(int(interval/5/time.Millisecond)+1))*time.Millisecond
	}
	base := interval
	for i := 1; i < failures && base < 5*time.Minute; i++ {
		base *= 2
	}
	base = min(base, 5*time.Minute)
	// Equal jitter preserves a nonzero floor; Retry-After is never shortened.
	return max(base/2+time.Duration(common.GetRandomInt(int(base/2/time.Millisecond)+1))*time.Millisecond, retryAfter)
}

type videoPollConfig struct {
	ImagesOnly                 bool
	Workers, PerChannel        int
	Interval, CallbackInterval time.Duration
	Timeout, Spacing           time.Duration
	ChannelSpacing             map[int]time.Duration
}

func videoPollingConfig() videoPollConfig {
	bounded := func(name string, def, lo, hi int) int { return min(hi, max(lo, common.GetEnvOrDefault(name, def))) }
	cfg := videoPollConfig{
		Workers:          bounded("VIDEO_POLL_WORKERS", 8, 1, 32),
		PerChannel:       bounded("VIDEO_POLL_PER_CHANNEL", 4, 1, 16),
		Interval:         time.Duration(bounded("VIDEO_POLL_INTERVAL_SECONDS", 5, 2, 60)) * time.Second,
		CallbackInterval: time.Duration(bounded("VIDEO_POLL_CALLBACK_INTERVAL_SECONDS", 15, 5, 120)) * time.Second,
		Timeout:          time.Duration(bounded("VIDEO_POLL_TIMEOUT_SECONDS", 10, 2, 60)) * time.Second,
		Spacing:          time.Second / time.Duration(bounded("VIDEO_POLL_CHANNEL_QPS", 2, 1, 50)),
	}
	var overrides map[string]int
	if err := common.UnmarshalJsonStr(common.GetEnvOrDefaultString("VIDEO_POLL_CHANNEL_QPS_OVERRIDES", "{}"), &overrides); err != nil {
		common.SysLog("video_poll_invalid_qps_overrides")
	} else {
		cfg.ChannelSpacing = make(map[int]time.Duration)
		for channel, qps := range overrides {
			id, err := strconv.Atoi(channel)
			if err == nil && id > 0 && qps >= 1 && qps <= 50 {
				cfg.ChannelSpacing[id] = time.Second / time.Duration(qps)
			}
		}
	}
	return cfg
}
func (cfg videoPollConfig) spacing(channel int) time.Duration {
	if spacing := cfg.ChannelSpacing[channel]; spacing > 0 {
		return spacing
	}
	return cfg.Spacing
}
func VideoPollingEnabled() bool {
	return common.GetEnvOrDefaultBool("VIDEO_POLL_SCHEDULER_ENABLED", false)
}

type videoPollResult struct {
	job        model.VideoPoll
	retryAfter time.Duration
}

// The coordinator owns all capacity counters. Workers never block on a channel
// semaphore, so a slow supplier cannot occupy the global queue with waiting jobs.
func runVideoPollScheduler(ctx context.Context, cfg videoPollConfig) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	done := make(chan videoPollResult, cfg.Workers)
	active := 0
	channelActive := map[int]int{}
	nextStart := map[int]time.Time{}
	var wg sync.WaitGroup
	defer wg.Wait()
	var cursor int64
	var upscaleCursor int64
	nextDiscovery := time.Time{}
	nextUpscaleDiscovery := time.Time{}
	nextDispatch := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-videoPollWakeupCh:
			nextDispatch = time.Time{}
		case r := <-done:
			active--
			nextDispatch = time.Time{}
			channelActive[r.job.ChannelID]--
			if r.retryAfter > 0 {
				nextStart[r.job.ChannelID] = maxTime(nextStart[r.job.ChannelID], time.Now().Add(r.retryAfter))
			}
		case now := <-ticker.C:
			if now.After(nextDiscovery) {
				if !cfg.ImagesOnly {
					qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
					next, err := model.DiscoverVideoPolls(qctx, cursor, 250)
					cancel()
					if err == nil {
						cursor = next
						if next != 0 {
							nextDispatch = time.Time{}
						}
					} else {
						common.SysLog("video_poll_discovery_failed")
					}
				}
				// Completed legacy upscales need storage even in ImagesOnly mode
				// and after their existing invoice poll has become inactive.
				if now.After(nextUpscaleDiscovery) {
					qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
					next, err := reconcileHistoricalFalUpscaleDeliveries(qctx, upscaleCursor, 250)
					cancel()
					// A timed-out page still reports its completed prefix. Retain
					// progress so repeated short budgets cannot starve later IDs.
					upscaleCursor = next
					if err != nil {
						common.SysLog("fal_upscale_delivery_discovery_failed")
					}
					nextUpscaleDiscovery = now.Add(time.Second)
					if next == 0 || err != nil {
						nextUpscaleDiscovery = now.Add(time.Minute)
					}
				}
				nextDiscovery = now.Add(time.Second)
			}
			// Discovery may have inserted rows after the ticker timestamp.
			now = time.Now()
			if active >= cfg.Workers || now.Before(nextDispatch) {
				continue
			}
			excluded := make([]int, 0)
			for ch, n := range channelActive {
				if n >= cfg.PerChannel || now.Before(nextStart[ch]) {
					excluded = append(excluded, ch)
				}
			}
			qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			due := model.DueVideoPollChannels
			if cfg.ImagesOnly {
				due = func(ctx context.Context, now int64, excluded []int, limit int, perChannel ...int) ([]int, error) {
					return model.DueImagePollChannels(ctx, now, excluded, limit, perChannel[0])
				}
			}
			channels, err := due(qctx, now.UnixMilli(), excluded, cfg.Workers-active, cfg.PerChannel)
			cancel()
			if err != nil {
				common.SysLog("video_poll_due_query_failed")
				continue
			}
			nextDispatch = now.Add(time.Second)
			for ch, n := range channelActive {
				if n < cfg.PerChannel && nextStart[ch].After(now) && nextStart[ch].Before(nextDispatch) {
					nextDispatch = nextStart[ch]
				}
			}
			for _, ch := range channels {
				qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				job, err := model.ClaimVideoPoll(qctx, ch, now.UnixMilli(), max(cfg.Timeout, 2*time.Minute)+30*time.Second, cfg.Workers, cfg.PerChannel, cfg.spacing(ch), cfg.ImagesOnly)
				cancel()
				if err != nil || job == nil {
					continue
				}
				active++
				nextDispatch = time.Time{}
				channelActive[ch]++
				// Use the admitted database timestamp, including lock wait, for the
				// local scheduling hint as well as the authoritative DB gate.
				admittedAt := time.UnixMilli(job.LeaseUntil).Add(-max(cfg.Timeout, 2*time.Minute) - 30*time.Second)
				nextStart[ch] = admittedAt.Add(cfg.spacing(ch))
				wg.Add(1)
				go func(job model.VideoPoll) { defer wg.Done(); r := executeVideoPollSafely(ctx, cfg, job); done <- r }(*job)
			}
		}
	}
}
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

var (
	videoPollEscapedSlash   = strings.NewReplacer(`\/`, `/`, `\u002f`, `/`, `\u002F`, `/`)
	videoPollSchemeURLPat   = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>)\]]+`)
	videoPollAuthHeaderPat  = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[^\s,;'"&)\]]+`)
	videoPollTokenPrefixPat = regexp.MustCompile(`(?i)\b(?:sk-[A-Za-z0-9_-]{8,}|AKID[A-Za-z0-9]{8,})\b`)
	videoPollKVSecretPat    = regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|token|secret|password|passwd|authorization)["']?\s*[:=]\s*["']?(?:(?:Bearer|Basic)\s+)?[^\s,;'"&)\]}]+["']?`)
)

func sanitizeVideoPollErrorDetail(raw string, secrets ...string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(raw, ""))
	for _, secret := range secrets {
		for _, line := range strings.FieldsFunc(secret, func(r rune) bool { return r == '\n' || r == '\r' }) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			cleaned = strings.ReplaceAll(cleaned, trimmed, "[REDACTED]")
			if strings.Contains(trimmed, "|") {
				for _, seg := range strings.Split(trimmed, "|") {
					seg = strings.TrimSpace(seg)
					if len(seg) >= 6 {
						cleaned = strings.ReplaceAll(cleaned, seg, "[REDACTED]")
					}
				}
			}
		}
	}
	cleaned = relaycommon.SanitizePollFailureReason(cleaned)
	if strings.Contains(cleaned, "://") || strings.Contains(cleaned, `:\/\/`) || strings.Contains(strings.ToLower(cleaned), `\u002f`) {
		normalized := videoPollEscapedSlash.Replace(cleaned)
		if videoPollSchemeURLPat.MatchString(normalized) {
			cleaned = videoPollSchemeURLPat.ReplaceAllString(normalized, "")
		}
	}
	cleaned = videoPollAuthHeaderPat.ReplaceAllString(cleaned, "$1 [REDACTED]")
	cleaned = videoPollTokenPrefixPat.ReplaceAllString(cleaned, "[REDACTED]")
	cleaned = videoPollKVSecretPat.ReplaceAllString(cleaned, "$1=[REDACTED]")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if utf8.RuneCountInString(cleaned) <= model.VideoPollMaxErrorDetailRunes {
		return cleaned
	}
	return strings.TrimSpace(string([]rune(cleaned)[:model.VideoPollMaxErrorDetailRunes]))
}

func executeVideoPollSafely(parent context.Context, cfg videoPollConfig, job model.VideoPoll) (res videoPollResult) {
	began := time.Now()
	res = videoPollResult{job: job}
	defer func() {
		if rec := recover(); rec != nil {
			detail := sanitizeVideoPollErrorDetail(fmt.Sprint(rec))
			common.SysError(fmt.Sprintf("video_poll_worker_panic task=%d channel=%d panic=%s", job.TaskID, job.ChannelID, detail))
			delay := videoPollDelay(job.Failures+1, cfg.Interval, 0)
			finishCtx, finishCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer finishCancel()
			if err := model.FinishVideoPoll(finishCtx, job, time.Now().Add(delay).UnixMilli(), time.Since(began).Milliseconds(), 0, "panic", detail, false); err != nil {
				common.SysLog("video_poll_schedule_write_failed")
			}
			res = videoPollResult{job: job}
		}
	}()
	return executeVideoPoll(parent, cfg, job)
}

func executeVideoPoll(parent context.Context, cfg videoPollConfig, job model.VideoPoll) videoPollResult {
	began := time.Now()
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	ctx = model.WithVideoPollLease(ctx, job)
	var task model.Task
	err := model.DB.WithContext(ctx).First(&task, job.TaskID).Error
	terminal := false
	httpCode := 0
	code := ""
	detail := ""
	channelKey := ""
	retryAfter := time.Duration(0)
	if err == nil {
		terminal = task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		if task.FalUpscaleInvoicePending() {
			err = reconcileFalUpscaleInvoice(ctx, &task)
			terminal = !task.FalUpscaleInvoicePending()
		} else if !terminal && task.PrivateData.ImageRecovery != nil {
			// Skip polling while acceptance is still unresolved so local
			// reconciliation guards do not masquerade as upstream query errors.
			if task.Status != model.TaskStatusSubmitting && task.Status != model.TaskStatusReconciling && strings.TrimSpace(task.PrivateData.UpstreamTaskID) != "" {
				imageCtx, imageCancel := context.WithTimeout(parent, 2*time.Minute)
				imageCtx = model.WithVideoPollLease(imageCtx, job)
				var ch model.Channel
				err = model.DB.WithContext(imageCtx).First(&ch, task.ChannelId).Error
				if err == nil {
					channelKey = ch.Key
					err = PollSyncImage(imageCtx, &task, &ch)
				}
				imageCancel()
				terminal = task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
			}
		} else if !terminal && task.Status != model.TaskStatusSubmitting && task.Status != model.TaskStatusReconciling {
			var ch *model.Channel
			var adaptor TaskPollingAdaptor
			ch = &model.Channel{}
			err = model.DB.WithContext(ctx).First(ch, task.ChannelId).Error
			if err == nil {
				channelKey = ch.Key
				adaptor = GetTaskAdaptorFunc(task.Platform)
				if adaptor == nil {
					err = errors.New("missing video poll adaptor")
				} else if _, ok := adaptor.(ContextTaskPollingAdaptor); !ok {
					err = errors.New("video poll adaptor lacks cancellation")
				} else {
					info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: ch.GetBaseURL()}}
					info.ApiKey = ch.Key
					adaptor.Init(info)
					err = updateVideoSingleTask(ctx, adaptor, ch, task.GetUpstreamTaskID(), map[string]*model.Task{task.GetUpstreamTaskID(): &task})
				}
			}
			// If the upstream persistently reports terminal success with no
			// deliverable media URL past the grace window, fail and refund
			// through the standard CAS billing path instead of polling forever.
			if err != nil &&
				adaptor != nil &&
				errors.Is(err, relaycommon.ErrTerminalSuccessMissingOutput) &&
				job.LastErrorCode == videoPollErrorCodeEmptyOutput &&
				job.Failures >= videoPollEmptyOutputFailThreshold-1 &&
				taskRefundAllowed(&task) {
				fromStatus := task.Status
				if fromStatus != model.TaskStatusSuccess && fromStatus != model.TaskStatusFailure {
					task.Status = model.TaskStatusFailure
					task.Progress = taskcommon.ProgressComplete
					if task.FinishTime == 0 {
						task.FinishTime = time.Now().Unix()
					}
					task.PrivateData.FailureErrorCode = relaycommon.UpstreamEmptyOutputErrorCode
					task.FailReason = relaycommon.UpstreamEmptyOutputPublicMessage
					failInfo := &relaycommon.TaskInfo{
						TaskID:    task.GetUpstreamTaskID(),
						Status:    model.TaskStatusFailure,
						Progress:  taskcommon.ProgressComplete,
						ErrorCode: relaycommon.UpstreamEmptyOutputErrorCode,
						Reason:    relaycommon.UpstreamEmptyOutputPublicMessage,
					}
					if won, settleErr := FinalizePolledTaskBilling(ctx, adaptor, &task, fromStatus, failInfo); settleErr != nil {
						err = settleErr
					} else if won {
						// Delete any pre-allocated managed object only after winning the
						// terminal CAS so a stale worker can never delete a concurrent winner's output.
						_ = FinalizeManagedVideoTask(ctx, &task, failInfo)
						common.SysLog(fmt.Sprintf("video_poll_empty_output_refunded task=%d channel=%d failures=%d", job.TaskID, job.ChannelID, job.Failures+1))
						err = nil
					}
				}
			}
			// Read persisted state; a losing CAS or failed settlement is never a success.
			var persisted model.Task
			if e := model.DB.WithContext(ctx).Select("status", "platform", "private_data").First(&persisted, job.TaskID).Error; e == nil {
				terminal = (persisted.Status == model.TaskStatusSuccess || persisted.Status == model.TaskStatusFailure) && !persisted.FalUpscaleInvoicePending()
				if terminal && err != nil && errors.Is(err, relaycommon.ErrTerminalSuccessMissingOutput) {
					err = nil
				}
			}
		}
	}
	if terminal && task.PrivateData.ImageRecovery != nil && task.Platform == constant.TaskPlatformSyncImage {
		err = PublishSyncImageBillingLog(ctx, &task)
		if err != nil {
			terminal = false
		}
	}
	if err != nil {
		code = "query_error"
		if errors.Is(err, relaycommon.ErrTerminalSuccessMissingOutput) {
			code = videoPollErrorCodeEmptyOutput
		}
		var h *videoPollHTTPError
		if errors.As(err, &h) {
			httpCode = h.Status
			retryAfter = h.RetryAfter
			if h.Status != http.StatusOK {
				code = "upstream_http"
			}
		}
		var queryError *relaycommon.WhatsTokenPollQueryError
		if errors.As(err, &queryError) {
			code, detail = queryError.Type, queryError.Reason
		}
		if detail == "" {
			if h == nil {
				detail = err.Error()
			} else if h.Cause != nil {
				detail = h.Cause.Error()
			}
		}
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			code = "timeout"
			detail = ""
		}
		if errors.Is(err, model.ErrVideoPollLeaseLost) {
			code = "lease_lost"
			detail = ""
		}
		if detail != "" {
			detail = sanitizeVideoPollErrorDetail(detail, channelKey, task.PrivateData.Key)
		}
	} else {
		httpCode = 200
	}
	failures := 0
	if code != "" {
		failures = job.Failures + 1
	}
	// Cleanup gets its own bounded context after the request deadline. Lease CAS
	// prevents an expired worker from changing a newer worker's retry schedule.
	finishCtx, finishCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer finishCancel()
	interval := cfg.Interval
	if failures == 0 && !terminal && ChannelHasRecentCallbackWithContext(finishCtx, job.ChannelID, time.Now()) {
		interval = max(interval, cfg.CallbackInterval)
	}
	delay := videoPollDelay(failures, interval, retryAfter)
	if task.FalUpscaleInvoicePending() && delay < time.Minute {
		delay = time.Minute
	}
	if e := model.FinishVideoPoll(finishCtx, job, time.Now().Add(delay).UnixMilli(), time.Since(began).Milliseconds(), httpCode, code, detail, terminal); e != nil {
		common.SysLog("video_poll_schedule_write_failed")
		return videoPollResult{job: job}
	}
	observeVideoPollMetric(job.ChannelID, time.Now(), time.Since(began).Milliseconds(), max(int64(0), began.UnixMilli()-job.NextPollAt), httpCode, code)
	common.SysLog(fmt.Sprintf("video_poll task=%d channel=%d elapsed_ms=%d due_delay_ms=%d http=%d outcome=%s terminal=%t", job.TaskID, job.ChannelID, time.Since(began).Milliseconds(), max(int64(0), began.UnixMilli()-job.NextPollAt), httpCode, code, terminal))
	if httpCode == 429 || httpCode == 503 || code == "rate_limit_error" {
		if e := model.CooldownVideoPollChannel(finishCtx, job.ChannelID, time.Now().Add(max(delay, retryAfter)).UnixMilli()); e != nil {
			common.SysLog("video_poll_cooldown_write_failed")
		}
		return videoPollResult{job: job, retryAfter: max(delay, retryAfter)}
	}
	return videoPollResult{job: job}
}

func StartVideoPollScheduler() func() {
	if !common.IsMasterNode {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cfg := videoPollingConfig()
	cfg.ImagesOnly = !VideoPollingEnabled() || !constant.UpdateTask
	common.SysLog(fmt.Sprintf("video_poll_scheduler workers=%d per_channel=%d interval=%s timeout=%s spacing=%s", cfg.Workers, cfg.PerChannel, cfg.Interval, cfg.Timeout, cfg.Spacing))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); runVideoPollScheduler(ctx, cfg) }()
	startMediaWebhookWorkers(ctx, &wg)
	return func() { cancel(); wg.Wait() }
}

func VideoPollSuggestedInterval() int { return int(videoPollingConfig().Interval / time.Second) }
