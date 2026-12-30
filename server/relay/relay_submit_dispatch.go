package relay

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func init() {
	service.RegisterVideoSubmitDispatcher(EnqueueReservedVideoSubmit)
	videoSubmitHasParked.Store(true) // ensure first terminal hook / startup sweep checks durable plans
	model.TaskTerminalHook = func(_ int) {
		if videoSubmitHasParked.Load() {
			scheduleVideoSubmitPump(0)
		}
	}
}

type cachedTokenExternalEntry struct {
	external  bool
	expiresAt time.Time
}

var (
	videoSubmitDispatchMu              sync.Mutex
	videoSubmitDispatchActive          int
	videoSubmitDispatchObserverForTest func() func()
	videoSubmitLastUserByBucket        = map[submitDispatchBucket]int{}
	videoSubmitBackoffUntil            = map[int64]time.Time{}
	videoSubmitClaimingTasks           = map[int64]int{}
	videoSubmitTokenExternalCache      = map[int]cachedTokenExternalEntry{}
	videoSubmitPumpTimer               *time.Timer
	videoSubmitPumpRunning             bool
	videoSubmitPumpDirty               bool
	videoSubmitHasParked               atomic.Bool
	videoSubmitEnqueueSeq              atomic.Uint64
	videoSubmitPlanTableReady          atomic.Bool
)

const (
	videoSubmitHeldBackWakeInterval = 2 * time.Second
	videoSubmitTokenCacheTTL        = 60 * time.Second
	videoSubmitTokenCacheMaxEntries = 2048
)

// SetVideoSubmitDispatchObserverForTest observes the full worker lifetime,
// including the queue pump. The start callback runs under the dispatch mutex.
func SetVideoSubmitDispatchObserverForTest(start func() func()) func() {
	videoSubmitDispatchMu.Lock()
	previous := videoSubmitDispatchObserverForTest
	videoSubmitDispatchObserverForTest = start
	videoSubmitDispatchMu.Unlock()
	return func() {
		videoSubmitDispatchMu.Lock()
		videoSubmitDispatchObserverForTest = previous
		videoSubmitDispatchMu.Unlock()
	}
}

// VideoSubmitDispatchConcurrency bounds how many provider creates one process
// makes at a time. Plans stay durable when every slot is busy.
func VideoSubmitDispatchConcurrency() int {
	configured := common.GetEnvOrDefault("VIDEO_SUBMIT_DISPATCH_CONCURRENCY", 32)
	if configured < 1 {
		configured = 1
	}
	if configured > 300 {
		configured = 300
	}
	if common.UsingSQLite && configured > 1 {
		return 1
	}
	return configured
}

// EnqueueReservedVideoSubmit runs the priority/watermark scheduler immediately
// so eligible work starts without waiting for a timer while excess low-priority
// self-hosted batch plans stay durably parked in VideoSubmitPlan (no 429).
// On transient DB failure it schedules a wake retry rather than bypassing the
// channel watermark.
func EnqueueReservedVideoSubmit(taskID int64) {
	if taskID <= 0 {
		return
	}
	videoSubmitEnqueueSeq.Add(1)
	videoSubmitHasParked.Store(true)
	if !pumpVideoSubmitDispatchSync() {
		scheduleVideoSubmitPump(videoSubmitHeldBackWakeInterval)
	}
}

func tryStartVideoSubmitDispatch(taskID int64, channelID int) bool {
	limit := VideoSubmitDispatchConcurrency()
	videoSubmitDispatchMu.Lock()
	if videoSubmitDispatchActive >= limit {
		videoSubmitDispatchMu.Unlock()
		return false
	}
	if _, already := videoSubmitClaimingTasks[taskID]; already {
		videoSubmitDispatchMu.Unlock()
		return true
	}
	videoSubmitDispatchActive++
	videoSubmitClaimingTasks[taskID] = channelID
	var done func()
	if videoSubmitDispatchObserverForTest != nil {
		done = videoSubmitDispatchObserverForTest()
	}
	videoSubmitDispatchMu.Unlock()
	go func() {
		if done != nil {
			defer done()
		}
		defer func() {
			videoSubmitDispatchMu.Lock()
			videoSubmitDispatchActive--
			delete(videoSubmitClaimingTasks, taskID)
			videoSubmitDispatchMu.Unlock()
			scheduleVideoSubmitPump(0)
		}()
		DispatchReservedVideoSubmit(context.Background(), taskID)
	}()
	return true
}

func scheduleVideoSubmitPump(delay time.Duration) {
	videoSubmitDispatchMu.Lock()
	if delay <= 0 {
		if videoSubmitPumpRunning {
			videoSubmitPumpDirty = true
			videoSubmitDispatchMu.Unlock()
			return
		}
		videoSubmitDispatchMu.Unlock()
		go pumpVideoSubmitDispatch()
		return
	}
	if videoSubmitPumpTimer != nil {
		videoSubmitDispatchMu.Unlock()
		return
	}
	videoSubmitPumpTimer = time.AfterFunc(delay, func() {
		videoSubmitDispatchMu.Lock()
		videoSubmitPumpTimer = nil
		videoSubmitDispatchMu.Unlock()
		pumpVideoSubmitDispatch()
	})
	videoSubmitDispatchMu.Unlock()
}

func pumpVideoSubmitDispatch() {
	_ = pumpVideoSubmitDispatchSync()
}

func pumpVideoSubmitDispatchSync() bool {
	videoSubmitDispatchMu.Lock()
	if videoSubmitPumpRunning {
		videoSubmitPumpDirty = true
		videoSubmitDispatchMu.Unlock()
		return true
	}
	videoSubmitPumpRunning = true
	videoSubmitPumpDirty = false
	videoSubmitDispatchMu.Unlock()

	ok := true
	for {
		ok = runVideoSubmitPumpPass()
		videoSubmitDispatchMu.Lock()
		if !videoSubmitPumpDirty {
			videoSubmitPumpRunning = false
			videoSubmitDispatchMu.Unlock()
			return ok
		}
		videoSubmitPumpDirty = false
		videoSubmitDispatchMu.Unlock()
	}
}

func isExternalAPIKeyTokenCached(tokenID int) bool {
	if tokenID <= 0 {
		return false
	}
	now := time.Now()
	videoSubmitDispatchMu.Lock()
	if entry, ok := videoSubmitTokenExternalCache[tokenID]; ok && now.Before(entry.expiresAt) {
		videoSubmitDispatchMu.Unlock()
		return entry.external
	}
	videoSubmitDispatchMu.Unlock()
	ext := service.IsExternalAPIKeyTokenID(tokenID)
	videoSubmitDispatchMu.Lock()
	if len(videoSubmitTokenExternalCache) >= videoSubmitTokenCacheMaxEntries {
		clear(videoSubmitTokenExternalCache)
	}
	videoSubmitTokenExternalCache[tokenID] = cachedTokenExternalEntry{
		external:  ext,
		expiresAt: now.Add(videoSubmitTokenCacheTTL),
	}
	videoSubmitDispatchMu.Unlock()
	return ext
}

func runVideoSubmitPumpPass() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := model.DB
	if db == nil {
		return false
	}
	if !videoSubmitPlanTableReady.Load() {
		if !db.WithContext(ctx).Migrator().HasTable(&model.VideoSubmitPlan{}) {
			return false
		}
		videoSubmitPlanTableReady.Store(true)
	}
	seqBefore := videoSubmitEnqueueSeq.Load()
	maxConcurrency := VideoSubmitDispatchConcurrency()
	scanMax := max(256, maxConcurrency*8)
	rawPlans, err := model.UndispatchedVideoSubmitPlans(ctx, 4, scanMax, ratio_setting.SelfHostedBatchToolModelIDs())
	if err != nil {
		return false
	}
	if len(rawPlans) == 0 {
		if videoSubmitEnqueueSeq.Load() == seqBefore {
			videoSubmitHasParked.Store(false)
		}
		return true
	}

	now := time.Now()
	videoSubmitDispatchMu.Lock()
	for tid, until := range videoSubmitBackoffUntil {
		if !now.Before(until) {
			delete(videoSubmitBackoffUntil, tid)
		}
	}
	claimingCopy := make(map[int64]int, len(videoSubmitClaimingTasks))
	claimingByChannel := make(map[int]int)
	for tid, cid := range videoSubmitClaimingTasks {
		claimingCopy[tid] = cid
		if cid > 0 {
			claimingByChannel[cid]++
		}
	}
	lastUserCopy := make(map[submitDispatchBucket]int, len(videoSubmitLastUserByBucket))
	for k, v := range videoSubmitLastUserByBucket {
		lastUserCopy[k] = v
	}
	backoffCopy := make(map[int64]time.Time, len(videoSubmitBackoffUntil))
	for k, v := range videoSubmitBackoffUntil {
		backoffCopy[k] = v
	}
	videoSubmitDispatchMu.Unlock()

	channelIDSet := make(map[int]struct{})
	candidates := make([]classifiedSubmitPlan, 0, len(rawPlans))
	heldBack := false
	for _, p := range rawPlans {
		if _, active := claimingCopy[p.TaskID]; active {
			continue
		}
		if until, waiting := backoffCopy[p.TaskID]; waiting && now.Before(until) {
			heldBack = true
			continue
		}
		prio := classifyVideoSubmitPriorityWithLookup(p.TokenID, p.ModelName, p.UpstreamModelName, p.SubmitPriority, isExternalAPIKeyTokenCached)
		candidates = append(candidates, classifiedSubmitPlan{
			VideoSubmitPlanSummary: p,
			priority:               prio,
			tier:                   submitPriorityTier(prio),
		})
		if p.ChannelID > 0 {
			channelIDSet[p.ChannelID] = struct{}{}
		}
	}
	if len(candidates) == 0 {
		if heldBack {
			videoSubmitHasParked.Store(true)
			scheduleVideoSubmitPump(videoSubmitHeldBackWakeInterval)
		}
		return true
	}

	channelIDs := make([]int, 0, len(channelIDSet))
	for cid := range channelIDSet {
		channelIDs = append(channelIDs, cid)
	}
	watermarks := make(map[int]int, len(channelIDs))
	if len(channelIDs) > 0 {
		var channels []model.Channel
		if err := db.WithContext(ctx).Find(&channels, channelIDs).Error; err != nil {
			common.SysLog(fmt.Sprintf("video dispatch channel load failed err=%v", err))
			videoSubmitHasParked.Store(true)
			scheduleVideoSubmitPump(videoSubmitHeldBackWakeInterval)
			return false
		}
		for i := range channels {
			limit, resolveErr := ResolveVideoDispatchMaxInflight(&channels[i])
			if resolveErr != nil {
				common.SysLog(fmt.Sprintf("video dispatch watermark config error channel=%d err=%v", channels[i].Id, resolveErr))
				if IsSelfHostedGatewayChannel(&channels[i]) {
					limit = DefaultSelfHostedDispatchMaxInflight
				} else {
					limit = 0
				}
			}
			watermarks[channels[i].Id] = limit
		}
	}

	inflightCounts, err := model.ChannelDispatchedVideoInflightCounts(ctx, channelIDs)
	if err != nil {
		return false
	}
	for cid, pending := range claimingByChannel {
		inflightCounts[cid] += pending
	}

	ordered := orderVideoSubmitPlans(candidates, lastUserCopy)
	for _, plan := range ordered {
		limit, exists := watermarks[plan.ChannelID]
		if !exists {
			// The channel query succeeded, so this channel row is genuinely gone.
			// Dispatch it into dispatchReservedVideoSubmit so it exits SUBMITTING
			// and releases its reservation via FinishFailedVideoSubmit instead of
			// hanging indefinitely in the reservoir.
			common.SysLog(fmt.Sprintf("video dispatch channel missing, failing task=%d channel=%d", plan.TaskID, plan.ChannelID))
			if !tryStartVideoSubmitDispatch(plan.TaskID, plan.ChannelID) {
				heldBack = true
				break
			}
			continue
		}
		current := inflightCounts[plan.ChannelID]
		if !canDispatchForWatermark(plan.priority, current, limit) {
			heldBack = true
			continue
		}
		if !tryStartVideoSubmitDispatch(plan.TaskID, plan.ChannelID) {
			heldBack = true
			break
		}
		inflightCounts[plan.ChannelID] = current + 1
		bucket := submitDispatchBucket{channelID: plan.ChannelID, tier: plan.tier}
		videoSubmitDispatchMu.Lock()
		videoSubmitLastUserByBucket[bucket] = plan.UserID
		videoSubmitDispatchMu.Unlock()
	}
	if heldBack {
		videoSubmitHasParked.Store(true)
		scheduleVideoSubmitPump(videoSubmitHeldBackWakeInterval)
	}
	return true
}

// DispatchReservedVideoSubmit sends one reserved video whose caller already has
// a local task id. The plan claim is the only send fence: a restart that finds
// a claimed plan never creates a second generation.
func DispatchReservedVideoSubmit(ctx context.Context, taskID int64) {
	defer func() {
		if r := recover(); r != nil {
			common.SysError(fmt.Sprintf("video submit dispatch panic: %v\n%s", r, debug.Stack()))
		}
	}()
	if taskID <= 0 {
		return
	}
	claimCtx, claimCancel := context.WithTimeout(context.WithoutCancel(ctx), service.VideoSubmitTimeout())
	won, plan, task, err := model.ClaimVideoSubmitPlan(claimCtx, taskID)
	claimCancel()
	// Release claiming slot immediately after DB claim commits so this task is
	// counted strictly by DB dispatched_at/status rather than double-counted.
	videoSubmitDispatchMu.Lock()
	delete(videoSubmitClaimingTasks, taskID)
	videoSubmitDispatchMu.Unlock()
	if err != nil || !won || plan == nil || task == nil {
		return
	}
	if task.Status != model.TaskStatusSubmitting || task.PrivateData.VideoDispatchStarted {
		return
	}
	runCtx, runCancel := context.WithTimeout(context.WithoutCancel(ctx), service.VideoSubmitTimeoutForPlatform(constant.TaskPlatform(plan.Platform)))
	defer runCancel()
	dispatchReservedVideoSubmit(runCtx, plan, task)
}

func dispatchReservedVideoSubmit(ctx context.Context, plan *model.VideoSubmitPlan, task *model.Task) {
	platform := constant.TaskPlatform(plan.Platform)
	channel := &model.Channel{}
	err := model.DB.WithContext(ctx).First(channel, plan.ChannelID).Error
	var submission model.VideoSubmission
	if err == nil {
		err = model.DB.WithContext(ctx).First(&submission, "id = ?", plan.SubmissionID).Error
	}
	key, keyIndex, keyOK := resolveVideoSubmitCredential(channel, task, plan)
	relayCtx, cancel := newVideoSubmitRelayContext(ctx, plan, &submission, channel, task, key, keyIndex, keyOK)
	defer cancel()
	if err != nil || channel == nil || !keyOK {
		service.FinishFailedVideoSubmit(relayCtx, "video dispatch unavailable")
		return
	}
	adaptor := GetTaskAdaptor(platform)
	if adaptor == nil || common.GetContextKeyString(relayCtx, constant.ContextKeyChannelKey) == "" {
		service.FinishFailedVideoSubmit(relayCtx, "video dispatch unavailable")
		return
	}
	info, err := relaycommon.GenRelayInfo(relayCtx, types.RelayFormatTask, nil, nil)
	if err != nil {
		service.FinishFailedVideoSubmit(relayCtx, "video dispatch unavailable")
		return
	}
	info.InitChannelMeta(relayCtx)
	applyVideoSubmitPlanToRelayInfo(info, plan, task)
	adaptor.Init(info)
	result, taskErr := SendReservedVideoTaskBody(relayCtx, info, adaptor, platform, bytes.NewReader(plan.Payload))
	isVODRateLimitFailover := ratio_setting.IsVODKlingRoute(channel.Type, key, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName) ||
		ratio_setting.IsVODMagiRoute(channel.Type, key, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName) ||
		ratio_setting.IsVODPixVerseRoute(channel.Type, key, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName)
	if taskErr != nil && strings.TrimSpace(plan.OriginTaskID) == "" && (channel.Type == constant.ChannelTypeSandAI || channel.Type == constant.ChannelTypeKlingV4 || isVODRateLimitFailover) && relayCtx.GetBool("video_submission_rejected") && taskErr.StatusCode == http.StatusTooManyRequests {
		result, taskErr = tryVideoSubmitRateLimitFailover(ctx, plan, channel, key, relayCtx, info, adaptor, platform, taskErr)
	}
	if taskErr != nil && strings.TrimSpace(plan.OriginTaskID) == "" && IsSelfHostedGatewayChannel(channel) && relayCtx.GetBool("video_submission_rejected") && taskErr.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfterSeconds(relayCtx.GetString("video_provider_retry_after"))
		provisionalBackoff := max(selfHosted429RequeueBackoff(task.PrivateData.VideoSubmitAttempt+1), retryAfter)
		videoSubmitDispatchMu.Lock()
		videoSubmitBackoffUntil[task.ID] = time.Now().Add(provisionalBackoff)
		videoSubmitDispatchMu.Unlock()
		requeueCtx, requeueCancel := context.WithTimeout(context.Background(), 5*time.Second)
		requeued, nextAttempt, reqErr := model.RequeueRejectedVideoSubmitPlan(requeueCtx, task.ID, maxSelfHosted429Requeues)
		requeueCancel()
		if reqErr == nil && requeued {
			backoff := max(selfHosted429RequeueBackoff(nextAttempt), retryAfter)
			videoSubmitDispatchMu.Lock()
			videoSubmitBackoffUntil[task.ID] = time.Now().Add(backoff)
			videoSubmitDispatchMu.Unlock()
			videoSubmitHasParked.Store(true)
			scheduleVideoSubmitPump(backoff)
			common.SysLog(fmt.Sprintf("video submit requeued after gateway 429 task=%s request_id=%s attempt=%d backoff=%s", task.TaskID, plan.RequestID, nextAttempt, backoff))
			return
		}
		videoSubmitDispatchMu.Lock()
		delete(videoSubmitBackoffUntil, task.ID)
		videoSubmitDispatchMu.Unlock()
		service.FinishFailedVideoSubmit(relayCtx, "当前服务排队已满，本次未扣费，请稍后重试")
		return
	}
	if taskErr != nil {
		common.SysLog(fmt.Sprintf("video submit dispatch failed task=%s request_id=%s code=%s", task.TaskID, plan.RequestID, taskErr.Code))
		if handled, err := service.TryVideoFaceFallback(ctx, service.ReservedVideoTask(relayCtx), taskErr.Code); err != nil || handled {
			if err != nil {
				common.SysLog("seedance face fallback recovery pending task=" + task.TaskID)
			}
			return
		}
		service.FinishFailedVideoSubmit(relayCtx, taskErr.Message)
		return
	}
	if err := service.AcceptVideoTask(relayCtx, info, result.UpstreamTaskID, result.TaskData, result.Quota); err != nil {
		common.SysLog(fmt.Sprintf("video submit acceptance failed task=%s request_id=%s", task.TaskID, plan.RequestID))
		service.FinishFailedVideoSubmit(relayCtx, "video_acceptance_unknown")
	}
}

const maxVideoSubmitRateLimitFailovers = 4

type videoSubmitFailoverTarget struct {
	channel  *model.Channel
	key      string
	keyIndex int
}

// tryVideoSubmitRateLimitFailover handles bounded failover for channels with
// explicit pre-creation HTTP 429 capacity rejections (Sand AI MAGI-2 and Kling
// 4.0 code 1303, never on 5xx/timeout/EOF), rotating across sibling enabled
// keys on a multi-key channel and sibling enabled channels of the same type in
// the same routing group.
func tryVideoSubmitRateLimitFailover(
	ctx context.Context,
	plan *model.VideoSubmitPlan,
	initialChannel *model.Channel,
	initialKey string,
	relayCtx *gin.Context,
	info *relaycommon.RelayInfo,
	adaptor relaychannel.TaskAdaptor,
	platform constant.TaskPlatform,
	lastErr *dto.TaskError,
) (*TaskSubmitResult, *dto.TaskError) {
	reservedTask := service.ReservedVideoTask(relayCtx)
	if reservedTask == nil || plan == nil || initialChannel == nil {
		return nil, lastErr
	}
	candidates := collectVideoSubmitFailoverTargets(ctx, plan, initialChannel, initialKey)
	if len(candidates) == 0 {
		return nil, lastErr
	}
	for i, target := range candidates {
		if i >= maxVideoSubmitRateLimitFailovers {
			break
		}
		if err := middleware.SetupContextForPinnedChannelCredential(relayCtx, target.channel, plan.ModelName, target.key, target.keyIndex); err != nil {
			common.SysLog(fmt.Sprintf("video failover channel setup failed task=%s channel=%d", reservedTask.TaskID, target.channel.Id))
			continue
		}
		if err := model.ReassignRejectedVideoTaskTarget(ctx, reservedTask, target.channel.Id, target.key, target.keyIndex); err != nil {
			common.SysLog(fmt.Sprintf("video failover reassign skipped task=%s err=%v", reservedTask.TaskID, err))
			return nil, lastErr
		}
		info.InitChannelMeta(relayCtx)
		applyVideoSubmitPlanToRelayInfo(info, plan, reservedTask)
		adaptor.Init(info)
		res, attemptErr := sendDispatchedVideoTaskBody(relayCtx, info, adaptor, platform, bytes.NewReader(plan.Payload))
		if attemptErr == nil {
			return res, nil
		}
		lastErr = attemptErr
		// Strictly stop on any non-429 or ambiguous failure so a non-idempotent
		// video create is never resent after a timeout or 5xx.
		if !relayCtx.GetBool("video_submission_rejected") || attemptErr.StatusCode != http.StatusTooManyRequests {
			return nil, attemptErr
		}
	}
	return nil, lastErr
}

func collectVideoSubmitFailoverTargets(ctx context.Context, plan *model.VideoSubmitPlan, initialChannel *model.Channel, initialKey string) []videoSubmitFailoverTarget {
	channelType := initialChannel.Type
	requiresDomesticWatermark := channelType == constant.ChannelTypeSandAI && bytes.Contains(plan.Payload, []byte(`"watermark":true`))
	isVODRoute := ratio_setting.IsVODKlingRoute(channelType, initialKey, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName) ||
		ratio_setting.IsVODMagiRoute(channelType, initialKey, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName) ||
		ratio_setting.IsVODPixVerseRoute(channelType, initialKey, plan.RoutingGroup, plan.ModelName, plan.UpstreamModelName)
	seenFingerprints := map[string]bool{}
	if fp := model.ChannelCredentialFingerprint(initialKey); fp != "" {
		seenFingerprints[fp] = true
	}
	var targets []videoSubmitFailoverTarget
	appendChannelKeys := func(ch *model.Channel) {
		if ch == nil || ch.Type != channelType || ch.Status != common.ChannelStatusEnabled {
			return
		}
		if !service.ChannelAllowsTokenID(plan.TokenID, ch) {
			return
		}
		if requiresDomesticWatermark && !service.IsDomesticSandAIEndpoint(ch.GetBaseURL()) {
			return
		}
		if isVODRoute && ch.Id != initialChannel.Id {
			mapped, ok := relaycommon.ResolveModelMappingChain(plan.ModelName, ch.GetModelMapping())
			if !ok || !strings.EqualFold(strings.TrimSpace(mapped), strings.TrimSpace(plan.UpstreamModelName)) {
				return
			}
		}
		statusList := ch.ChannelInfo.MultiKeyStatusList
		for idx, rawKey := range ch.GetKeys() {
			k := strings.TrimSpace(rawKey)
			if k == "" {
				continue
			}
			if isVODRoute && !strings.HasPrefix(k, "vod|") {
				continue
			}
			if ch.ChannelInfo.IsMultiKey && statusList != nil {
				if st, exists := statusList[idx]; exists && st != common.ChannelStatusEnabled {
					continue
				}
			}
			fp := model.ChannelCredentialFingerprint(k)
			if fp == "" || seenFingerprints[fp] {
				continue
			}
			seenFingerprints[fp] = true
			targets = append(targets, videoSubmitFailoverTarget{channel: ch, key: k, keyIndex: idx})
		}
	}
	// 1. Sibling enabled keys on the same multi-key channel.
	appendChannelKeys(initialChannel)
	// 2. Sibling enabled channels of the same type in the same routing group.
	if plan.RoutingGroup != "" && plan.ModelName != "" {
		abilities, err := model.GetEnabledAbilitiesWithChannels(plan.RoutingGroup, plan.ModelName)
		if err == nil {
			seenChannels := map[int]bool{initialChannel.Id: true}
			for _, ab := range abilities {
				if ab.ChannelType != channelType || seenChannels[ab.ChannelId] {
					continue
				}
				seenChannels[ab.ChannelId] = true
				cand := &model.Channel{}
				if err := model.DB.WithContext(ctx).First(cand, ab.ChannelId).Error; err == nil {
					appendChannelKeys(cand)
				}
			}
		}
	}
	return targets
}

func resolveVideoSubmitCredential(channel *model.Channel, task *model.Task, plan *model.VideoSubmitPlan) (string, int, bool) {
	if plan == nil {
		return "", 0, false
	}
	if task != nil {
		if key := strings.TrimSpace(task.PrivateData.Key); key != "" {
			return key, plan.ChannelKeyIndex, true
		}
	}
	if channel == nil || plan == nil {
		return "", 0, false
	}
	key, ok := channel.KeyAt(plan.ChannelKeyIndex)
	if plan.CredentialFingerprint != "" && (!ok || videoSubmitCredentialFingerprint(key) != plan.CredentialFingerprint) {
		// Administrators can reorder multi-key lists while a plan waits. An
		// index identifies a slot, not an account: find the original credential.
		for index, candidate := range channel.GetKeys() {
			if videoSubmitCredentialFingerprint(candidate) == plan.CredentialFingerprint {
				return candidate, index, true
			}
		}
		return "", 0, false
	}
	return key, plan.ChannelKeyIndex, ok
}

func videoSubmitCredentialFingerprint(key string) string {
	return model.ChannelCredentialFingerprint(key)
}

func applyVideoSubmitPlanToRelayInfo(info *relaycommon.RelayInfo, plan *model.VideoSubmitPlan, task *model.Task) {
	if info == nil || plan == nil {
		return
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.OriginModelName = plan.ModelName
	info.UpstreamModelName = plan.UpstreamModelName
	if strings.TrimSpace(info.UpstreamModelName) == "" {
		info.UpstreamModelName = plan.ModelName
	}
	if info.ChannelMeta != nil {
		info.ChannelMeta.UpstreamModelName = info.UpstreamModelName
		info.ChannelMeta.IsModelMapped = plan.IsModelMapped
	}
	info.IsModelMapped = plan.IsModelMapped
	info.OriginTaskID = plan.OriginTaskID
	info.PublicTaskID = ""
	if task != nil {
		info.PublicTaskID = task.TaskID
		if task.Properties.VideoProvider == "laoli" {
			info.ChannelSetting.LaoliVideo = &dto.LaoliVideoSettings{}
			if task.PrivateData.VideoProviderBaseURL != "" {
				info.ChannelBaseUrl = task.PrivateData.VideoProviderBaseURL
			}
		}
		info.Action = task.Action
		info.ReferenceVideoObjectKeys = append([]string(nil), task.PrivateData.ReferenceVideoObjectKeys...)
		if len(task.PrivateData.ReferenceMediaKinds) > 0 {
			info.ReferenceMediaKinds = append([]string(nil), task.PrivateData.ReferenceMediaKinds...)
		}
		info.ManagedVideoObjectKey = task.PrivateData.ResultObjectKey
		info.ExternalVideoOutput = task.PrivateData.ExternalVideoOutput
		info.DirectVideoDelivery = task.PrivateData.DirectVideoDelivery
		if data := priceDataFromTask(task); data != nil {
			info.PriceData = *data
		}
	}
	info.TokenId = plan.TokenID
	info.UsingGroup = plan.RoutingGroup
	info.ForcePreConsume = false
}

func videoSubmitRequestPath(plan *model.VideoSubmitPlan) (method, path string) {
	method = http.MethodPost
	path = "/v1/videos"
	if plan == nil {
		return method, path
	}
	if strings.TrimSpace(plan.RequestMethod) != "" {
		method = plan.RequestMethod
	}
	if strings.TrimSpace(plan.RequestPath) != "" {
		path = plan.RequestPath
	}
	return method, path
}

// applyVideoSiteLanguage restores the site locale that decided the caller's
// copy. A rebuilt dispatch context carries only a path, so the request Host that
// normally picks the locale is gone; the market recorded with the reservation is
// what remains, and our Chinese sites serve the domestic and enterprise markets
// while global.beefapi.com serves the global one.
//
// It pins the locale instead of only setting the middleware key: the key ranks
// below the user's own language, so an enterprise customer whose profile says
// English would still get English failure copy. The pin ranks where the Host
// would, because the site — not the profile — already decided the language of the
// request that produced this task.
func applyVideoSiteLanguage(c *gin.Context, market string) {
	lang := i18n.LangZhCN
	if market == model.WalletMarketGlobal {
		lang = i18n.LangEn
	}
	i18n.PinLang(c, lang)
	common.SetContextKey(c, constant.ContextKeyLanguage, lang)
}

// newVideoSubmitRelayContext gives the deferred sender its own request: frozen
// payload, the channel is the one acceptance fixed, and a timeout that is
// independent of the original caller connection. It does not keep the original gin.Context.
func newVideoSubmitRelayContext(ctx context.Context, plan *model.VideoSubmitPlan, submission *model.VideoSubmission, channel *model.Channel, task *model.Task, key string, keyIndex int, keyOK bool) (*gin.Context, context.CancelFunc) {
	platform := constant.TaskPlatform("")
	if plan != nil {
		platform = constant.TaskPlatform(plan.Platform)
	}
	dispatchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), service.VideoSubmitTimeoutForPlatform(platform))
	method, path := videoSubmitRequestPath(plan)
	recorder := httptest.NewRecorder()
	req, err := http.NewRequestWithContext(dispatchCtx, method, path, bytes.NewReader(plan.Payload))
	if err != nil {
		req, _ = http.NewRequest(method, path, bytes.NewReader(plan.Payload))
		req = req.WithContext(dispatchCtx)
	}
	contentType := plan.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	relayCtx, _ := gin.CreateTestContext(recorder)
	relayCtx.Request = req
	if channel != nil && keyOK {
		if err := middleware.SetupContextForPinnedChannelCredential(relayCtx, channel, plan.ModelName, key, keyIndex); err != nil {
			common.SysLog(fmt.Sprintf("video submit channel setup failed task=%s request_id=%s", task.TaskID, plan.RequestID))
		}
	}
	common.SetContextKey(relayCtx, constant.ContextKeyOriginalModel, plan.ModelName)
	common.SetContextKey(relayCtx, constant.ContextKeyUsingGroup, plan.RoutingGroup)
	common.SetContextKey(relayCtx, constant.ContextKeyUserId, plan.UserID)
	common.SetContextKey(relayCtx, common.RequestIdKey, plan.RequestID)
	relayCtx.Set("id", plan.UserID)
	service.ApplyTokenCallerContext(relayCtx, plan.TokenID)
	relayCtx.Set(common.RequestIdKey, plan.RequestID)
	relayCtx.Set("token_site_scope", plan.Market)
	relayCtx.Set("market", plan.Market)
	relayCtx.Set(videoSubmitDeferredDispatchKey, true)
	priority := ClassifyVideoSubmitPriority(plan.TokenID, plan.ModelName, plan.UpstreamModelName, task.PrivateData.SubmitPriority)
	common.SetContextKey(relayCtx, constant.ContextKeySubmitPriority, priority)
	applyVideoSiteLanguage(relayCtx, plan.Market)
	if billing := task.PrivateData.BillingContext; billing != nil {
		if billing.WandVideoBilling != nil {
			relayCtx.Set("wand_video_billing", billing.WandVideoBilling)
		}
		relayCtx.Set("pricebook_id", billing.PricebookID)
		relayCtx.Set("pricing_version", billing.PricingVersion)
		relayCtx.Set("billing_currency", billing.BillingCurrency)
		if billing.VideoSecondBilling != nil {
			relayCtx.Set("video_second_billing", billing.VideoSecondBilling)
		}
	}
	relayCtx.Set(service.VideoSubmissionContextKey, submission)
	owned := *task
	service.SetReservedVideoTask(relayCtx, &owned)
	return relayCtx, cancel
}
