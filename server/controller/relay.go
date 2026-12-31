package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeWebSearch:
		err = relay.WebSearchHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
		relayInfo   *relaycommon.RelayInfo
	)

	// A synchronous image request retries across channels; publish its single
	// task-log row only after the last attempt has settled. The closure matters:
	// a plain deferred call would evaluate relayInfo here, while it is still nil.
	defer func() { service.RecordSyncImageAudit(c, relayInfo) }()

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			if !shouldLogRelayErrorAsError(newAPIError) {
				logger.LogInfo(c, fmt.Sprintf("relay stopped after downstream disconnect: %s", newAPIError.Error()))
				return
			}
			logger.LogError(c, fmt.Sprintf("relay error: %s", newAPIError.Error()))
			// Last stop before the client sees anything: keep BeefAPI's own
			// actionable messages, redact upstream/internal ones, add request id.
			service.PresentRelayErrorForUser(c, newAPIError)
			// A client that requested stream=true expects text/event-stream.
			// Returning a JSON error body makes its SSE parser see a broken
			// stream — codex then shows "Reconnecting / high demand" and
			// retries instead of surfacing the real error. Emit the error as
			// an SSE error event when the request is streaming and nothing
			// has been written yet. WebSocket (Realtime) keeps its own path.
			if relayFormat != types.RelayFormatOpenAIRealtime &&
				relayInfo != nil && relayInfo.ClientWantsStream &&
				shouldWriteRelayStreamError(c, newAPIError) &&
				helper.WriteStreamError(c, relayFormat, newAPIError) {
				return
			}
			// A committed response cannot be replaced or followed by a JSON error
			// body. Doing so creates an invalid mixed response and can violate the
			// already-declared Content-Length.
			if shouldSuppressCommittedErrorBody(c, relayFormat) {
				return
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}
	if newAPIError = relay.ValidateCodexResponsesLitePreflight(c, relayInfo); newAPIError != nil {
		// Structural client errors must be a real HTTP 400 even when the malformed
		// body requested stream=true. They are rejected before any pre-consumption,
		// upstream attempt, channel error handling, or affinity mutation.
		relayInfo.ClientWantsStream = false
		relayInfo.IsStream = false
		return
	}

	// Claude Code uses /v1/messages/count_tokens as a sizing probe. Mirror the
	// OAuth proxy behavior: authenticate, rate-limit, select a channel, and
	// forward it, but do not bill it as a generated completion.
	isClaudeCountTokensRelay := relayInfo.RelayMode == relayconstant.RelayModeClaudeCountTokens
	if !isClaudeCountTokensRelay {
		needSensitiveCheck := setting.ShouldCheckPromptSensitive()
		needCountToken := constant.CountToken
		needMediaGuard := common.GetRelayIngressLimitConfig().MediaLimitEnabled
		// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
		var meta *types.TokenCountMeta
		if needSensitiveCheck || needCountToken || needMediaGuard {
			meta = request.GetTokenCountMeta()
		} else {
			meta = fastTokenCountMetaForPricing(request)
		}

		releaseMediaBudget, mediaGuardError := enforceRelayMediaGuard(c, relayInfo, meta)
		if mediaGuardError != nil {
			newAPIError = mediaGuardError
			return
		}
		defer releaseMediaBudget()

		if needSensitiveCheck && meta != nil {
			sensitiveText := relaySensitiveText(request, meta.CombineText)
			contains, words := service.CheckSensitiveTextForRole(sensitiveText, c.GetInt("role"))
			if contains {
				logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
				newAPIError = types.NewErrorWithStatusCode(
					errors.New(service.SensitiveWordsUserMessage),
					types.ErrorCodeSensitiveWordsDetected,
					http.StatusBadRequest,
					types.ErrOptionWithSkipRetry(),
					types.ErrOptionWithNoRecordErrorLog(),
				)
				return
			}
		}

		tokens := 0
		if relayInfo.RelayMode != relayconstant.RelayModeWebSearch {
			tokens, err = service.EstimateRequestToken(c, meta, relayInfo)
			if err != nil {
				newAPIError = newEstimateRequestTokenError(err)
				return
			}
		}

		relayInfo.SetEstimatePromptTokens(tokens)

		var priceData types.PriceData
		if relayInfo.RelayMode == relayconstant.RelayModeWebSearch {
			priceData, err = helper.WebSearchPriceHelper(c, relayInfo)
		} else {
			priceData, err = helper.ModelPriceHelper(c, relayInfo, tokens, meta)
		}
		if err != nil {
			if paramErr := types.NewInvalidParameterAPIError(err); paramErr != nil {
				newAPIError = paramErr
			} else {
				newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
			}
			return
		}

		// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

		if service.IsDurableSyncImage(relayInfo) {
			// The durable task reserves funding atomically with its dispatch fence.
		} else if priceData.FreeModel {
			logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
		} else {
			newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
			if newAPIError != nil {
				return
			}
		}

		defer func() {
			// Only return quota if downstream failed and quota was actually pre-consumed
			if newAPIError != nil {
				newAPIError = service.NormalizeViolationFeeError(newAPIError)
				if relayInfo.Billing != nil && !service.FinalizeFailedRelayBilling(c, relayInfo) {
					relayInfo.Billing.Refund(c)
				}
				service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
			}
		}()
	}

	retryParam := &service.RetryParam{
		Ctx:                c,
		TokenGroup:         relayInfo.TokenGroup,
		ModelName:          relayInfo.OriginModelName,
		RequiredCapability: service.GetRequiredChannelCapability(c),
		Retry:              common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	// For non-image requests, cap the RETRY CHAIN at retryDeadlineBudget so a chain of
	// dead upstreams never blows past Cloudflare's 100-second proxy_read_timeout.
	// The user gets a graceful 5xx + "渠道拥挤" before CF generates an opaque 524.
	// Concrete failure mode this prevents: a `claude-vip` group with only xueding
	// (channel #9, #19) where 6 retries × 25s upstream-dial-timeout = 125s > 100s.
	//
	// IMPORTANT: this budget bounds the LOOP, not in-flight requests. We do NOT
	// wrap c.Request.Context() with a deadline — that would propagate to the
	// upstream HTTP body reader and kill any successful streaming response whose
	// total time exceeds the budget (the 2026-05-18 Wilson incident: Claude Code
	// long-context sessions getting 500 mid-stream at the 75s mark). Once an
	// attempt successfully reaches the streaming stage, it runs until completion
	// or until the stream_scanner's streamingTimeout (15min) ticker fires.
	//
	// Single-layer guard now (was two-layer pre-2026-05-18):
	//   Loop-top elapsed check: refuses to start an attempt that could overrun
	//   the budget. An attempt can block in client.Do for up to perAttemptHeadroom
	//   seconds (TCP dial timeout etc.), so we refuse to start one unless that
	//   fits within the remaining budget. Without the check, an attempt starting
	//   at t=89s with a 25s dial timeout finishes at t=114s — past CF's threshold.
	//
	// Per-attempt connect / TLS timeouts ARE enforced (service/http_client.go:
	// relayDialTimeout + relayTLSHandshakeTimeout), so a dial/TLS-dead upstream
	// fails within ~20s instead of stalling to OS TCP retransmit (~75s). The
	// remaining gap is a connected-but-silent upstream (response header never
	// arrives) — deliberately NOT bounded, since a blanket ResponseHeaderTimeout
	// would false-kill slow non-streaming completions whose header arrives only
	// after full generation.
	retryStart := time.Now()
	retryBudgetExhausted := false
	// Image polling can consume three minutes before a channel returns. Give
	// those requests their own start budget while retaining the three-attempt cap.
	retryBudget := relayRetryDeadlineBudget(relayInfo.RelayMode)
	lastFailedChannelID := 0
	sameChannelRetriesUsed := 0
	allowSameChannelNext := false

	for ; retryParam.GetRetry() <= common.RetryTimes || allowSameChannelNext; retryParam.IncreaseRetry() {
		sameChannelFallbackTurn := allowSameChannelNext
		allowSameChannelNext = false
		// Top-of-loop budget check. An attempt can block in client.Do for up to
		// perAttemptHeadroom seconds, so we refuse to start one unless that fits
		// within the remaining budget. Without this, an attempt starting at t=89s
		// with a 25s dial timeout finishes at t=114s — past CF's 100s threshold.
		if !relayRetryBudgetAllowsAttempt(relayInfo.RelayMode, time.Since(retryStart)) {
			retryBudgetExhausted = true
			break
		}
		relayInfo.RetryIndex = retryParam.GetRetry()
		savedAutoGroupIdx, hadAutoGroupIdx := common.GetContextKey(c, constant.ContextKeyAutoGroupIndex)
		savedAutoGroupRetryIdx, hadAutoGroupRetryIdx := common.GetContextKey(c, constant.ContextKeyAutoGroupRetryIndex)
		savedRetryCount := retryParam.GetRetry()

		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if sameChannelFallbackTurn && channelErr == nil {
			// Cross-channel RetryTimes was already exhausted; another channel exists,
			// so this is not a single-channel pool — honor RetryTimes without switching.
			newAPIError = relayInfo.LastError
			break
		}
		if channelErr != nil && canAttemptSingleChannelTransientRetry(c, relayInfo, channelErr, lastFailedChannelID, sameChannelRetriesUsed) {
			if existing, lookupErr := model.CacheGetChannel(lastFailedChannelID); lookupErr == nil && existing != nil && existing.Status == common.ChannelStatusEnabled {
				if !waitSameChannelRetryBackoff(c, sameChannelRetriesUsed) {
					newAPIError = normalizeClientDisconnectedRelayError(c, relayInfo.LastError)
					relayInfo.LastError = newAPIError
					break
				}
				restoreAutoGroupSelectionState(c, savedAutoGroupIdx, hadAutoGroupIdx, savedAutoGroupRetryIdx, hadAutoGroupRetryIdx)
				retryParam.SetRetry(savedRetryCount)
				service.UnexcludeChannelForRequest(c, lastFailedChannelID)
				candidate, candidateErr := getChannel(c, relayInfo, retryParam)
				if candidateErr == nil && candidate != nil && candidate.Id == lastFailedChannelID {
					sameChannelRetriesUsed++
					channel = candidate
					channelErr = nil
					logger.LogInfo(c, fmt.Sprintf("retrying single available channel #%d (%d/%d) after transient pre-output failure", channel.Id, sameChannelRetriesUsed, effectiveSameChannelRetryTimes()))
				} else {
					service.ExcludeChannelForRequest(c, lastFailedChannelID)
				}
			}
		}
		if channelErr != nil {
			// Error() may already contain site-specific display copy. Persist the
			// selection diagnostic before a prior relay error replaces this object.
			logger.LogError(c, channelErr.RawError())
			if primary := service.FormatRetryPrimaryCauseForLog(relayInfo.LastError, relayInfo.RetryIndex); primary != "" {
				logger.LogError(c, "retry channel selection failed after prior relay error: "+primary)
			}
			newAPIError = relayErrorAfterRetrySelectionFailure(relayInfo.LastError, channelErr)
			break
		}
		relayInfo.BeginChannelAttempt(c)
		if relayInfo.RelayMode == relayconstant.RelayModeWebSearch &&
			!relay.IsWebSearchChannelTypeSupported(channel.Type) {
			if _, pinned := specificChannelID(c); pinned {
				newAPIError = types.NewErrorWithStatusCode(
					fmt.Errorf("channel type %d does not support /v1/alpha/search", channel.Type),
					types.ErrorCodeInvalidRequest,
					http.StatusBadRequest,
					types.ErrOptionWithSkipRetry(),
				)
				break
			}
			logger.LogInfo(c, fmt.Sprintf("skipping channel #%d type %d because it does not support /v1/alpha/search", channel.Id, channel.Type))
			service.ExcludeChannelForRequest(c, channel.Id)
			retryParam.ResetRetryNextTry()
			continue
		}
		newAPIError = service.CheckRiskProviderRestriction(c, relayInfo)
		if newAPIError != nil {
			break
		}
		newAPIError = service.RunOpenAIInputModeration(c, relayInfo)
		if newAPIError != nil {
			break
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}

		if newAPIError == nil {
			recordRelayAnalyticsSuccess(c, relayInfo)
			service.RecordChannelAffinity(c, channel.Id)
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		if service.IsClientDisconnectRelayError(c, newAPIError) {
			terminalStatus := service.ClientDisconnectTerminalStatus(c)
			logger.LogInfo(c, "relay stopped because the downstream client disconnected: "+terminalStatus)
			newAPIError = normalizeClientDisconnectedRelayError(c, newAPIError)
			relayInfo.LastError = newAPIError
			break
		}
		service.RecordRiskSignalFromRelayError(c, relayInfo, newAPIError)
		newAPIError = service.NormalizeRiskSignalUserError(newAPIError)
		relayInfo.LastError = newAPIError

		if isResponsesRelayMode(relayInfo) && service.TryStartResponsesEncryptedContextFreshRetry(c, newAPIError, relayInfo.Request) {
			logger.LogInfo(c, "retrying responses encrypted context mismatch with visible history preserved")
			c.Set("specific_channel_id", strconv.Itoa(channel.Id))
			relayInfo.LastError = nil
			retryParam.ResetRetryNextTry()
			continue
		}

		processChannelErrorWithRelayInfo(c, relayInfo, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)

		// Per-request exclusion. processChannelError schedules cooldown
		// asynchronously via gopool, so the cache update can't be observed
		// by the very next getChannel call in the same retry loop. Without
		// a synchronous exclusion the same dead channel gets re-picked,
		// producing the 9->9->9->9->9 death-spiral pattern seen in logs.
		// Excludes ONLY apply to this request — no DB or cache state is
		// touched, so admin's AutoBan setting is fully respected.
		service.ExcludeChannelForRequest(c, channel.Id)
		lastFailedChannelID = channel.Id

		remainingCrossChannel := common.RetryTimes - retryParam.GetRetry()
		if remainingCrossChannel <= 0 &&
			canScheduleSameChannelFallbackNext(c, relayInfo, newAPIError, lastFailedChannelID, sameChannelRetriesUsed) {
			// When cross-channel RetryTimes is exhausted (including the default 0),
			// still allow bounded single-channel retry for a transient pre-output
			// 5xx/overload failure on the sole enabled channel.
			allowSameChannelNext = true
			continue
		}
		if !shouldRetry(c, newAPIError, remainingCrossChannel) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// Rewrite to the standard 渠道拥挤 copy ONLY when the failure shape is
	// "upstream's TCP/TLS layer never responded" — i.e. the last attempt
	// was transport-level, OR we exited because the budget was exhausted
	// AND the last attempt was also transport-level. Critically we do NOT
	// blindly clobber budget-exhausted runs whose final error was a real
	// upstream 4xx (insufficient_quota, content policy, etc.) — those
	// already carry actionable messages the user needs.
	if newAPIError != nil && service.IsTransportLayerError(newAPIError) {
		if retryBudgetExhausted {
			logger.LogError(c, fmt.Sprintf("retry budget %s exhausted after %d transport-level attempts, returning 渠道拥挤", retryBudget, retryParam.GetRetry()))
		}
		newAPIError.SetMessage(crowdedChannelUserMessage)
	} else if shouldReturnCrowdedForRetrySelectionFailure(relayInfo, newAPIError) {
		logger.LogError(c, "retry channel selection failed after upstream crowded error, returning 渠道拥挤")
		newAPIError.SetMessage(crowdedChannelUserMessage)
	}
}

func relaySensitiveText(request any, defaultText string) string {
	claudeRequest, ok := request.(*dto.ClaudeRequest)
	if !ok || !service.IsClaudeCodeAutoModeClassifierRequest(claudeRequest) {
		return defaultText
	}
	return service.ClaudeCodeAutoModeClassifierSensitiveText(claudeRequest)
}

// shouldWriteRelayStreamError keeps the established SSE error contract except
// for an actionable quota rejection before the stream starts. Returning the
// original non-2xx JSON response in that one case lets official SDKs surface
// the balance message instead of reporting a missing response.completed event.
func shouldWriteRelayStreamError(c *gin.Context, apiErr *types.NewAPIError) bool {
	if c == nil || c.Writer == nil || apiErr == nil {
		return false
	}
	return c.Writer.Written() || apiErr.GetErrorCode() != types.ErrorCodeInsufficientUserQuota
}

func shouldSuppressCommittedErrorBody(c *gin.Context, relayFormat types.RelayFormat) bool {
	return relayFormat != types.RelayFormatOpenAIRealtime &&
		c != nil && c.Writer != nil && c.Writer.Written()
}

// retryDeadlineBudget caps wall-clock time across the RETRY CHAIN ONLY
// (i.e. the loop in Relay()). It does NOT bound an in-flight request — the
// budget is enforced only at loop-top via elapsed check, deciding whether
// to start a new attempt. Once an attempt is in flight, it runs to its own
// natural completion (or stream_scanner streamingTimeout=15min for streaming).
//
// What 75s + 25s perAttemptHeadroom actually mean (post-2026-05-18):
//   - Loop-top check refuses to start an attempt when elapsed+headroom > 75s,
//     so the last new attempt can start no later than t=50s.
//   - 25s headroom is NOT a buffer stacked on top of 75s — it's the assumed
//     "an attempt-just-started could block for up to 25s before naturally
//     returning". Together they cap the time spent STARTING new attempts.
//   - An in-flight attempt that succeeds (streaming) runs to its own natural
//     completion / stream_scanner's 15min cap, unbounded by this constant.
//   - A stuck-mid-dial / mid-TLS attempt now fails within ~20s via
//     service/http_client.go's relayDialTimeout + relayTLSHandshakeTimeout.
//     A connected-but-silent upstream can still hold a goroutine until OS TCP
//     retransmit (~75s); that case is left unbounded on purpose — a blanket
//     ResponseHeaderTimeout would false-kill slow non-streaming completions.
//
// Net effect: dead-channel chains return "渠道拥挤" inside ~75-100s with high
// probability, keeping CF Free/Pro 100s proxy_read_timeout from 524'ing.
//
// History:
//   - c3f742ea (2026-05-15) introduced this constant + wrapped c.Request with
//     context.WithDeadline as the enforcement mechanism. That wrap caused the
//     2026-05-18 incident: deadline propagated to in-flight streaming body
//     reads, killing any successful stream past 75s.
//   - 79ab40d3 (2026-05-18) hotfix bumped to 600s to keep streams alive while
//     the wrap was still present — accepting a wider CF-524 window in exchange.
//   - 2026-05-18 proper fix removed the c.Request.WithContext(deadlineCtx)
//     wrap entirely and reverted budget to 75s. The loop-top check + per-request
//     channel exclusion (service/channel_select.go) + cooldown
//     (service/channel_cooldown.go) keep dead-channel chains under CF's 100s
//     without involving any deadline on the request context itself.
const retryDeadlineBudget = 75 * time.Second

// Image attempts can each spend several minutes waiting for a provider
// result. This only controls starting another attempt; it does not cancel an
// in-flight request or extend the idempotent owner's ten-minute context.
func relayRetryDeadlineBudget(mode int) time.Duration {
	if mode == relayconstant.RelayModeImagesGenerations || mode == relayconstant.RelayModeImagesEdits {
		return 10 * time.Minute
	}
	return retryDeadlineBudget
}

func relayRetryBudgetAllowsAttempt(mode int, elapsed time.Duration) bool {
	budget := relayRetryDeadlineBudget(mode)
	return elapsed < budget && elapsed+perAttemptHeadroom <= budget
}

// perAttemptHeadroom is the worst-case time a freshly-started upstream attempt
// is assumed to block in client.Do (TCP dial + TLS + first byte) before the
// underlying transport naturally returns an error. Matches the empirically-
// observed xueding-style dead-channel failure pattern (~25s).
//
// Used by the loop-top elapsed check to refuse starting a new attempt when
// elapsed+headroom > budget. With the 2026-05-18 deadline-wrap removal there
// is no hard ceiling enforced on an already-running attempt; the headroom is
// a probabilistic budget for "the next attempt will likely finish within this
// window". Intended guarantee of "no attempt runs past the ceiling" is
// pending the per-attempt Transport.ResponseHeaderTimeout follow-up.
const perAttemptHeadroom = 25 * time.Second

// crowdedChannelUserMessage matches service.CrowdedChannelUserMessage for
// consistency with the upstream-rate-limit sanitize path.
const crowdedChannelUserMessage = service.CrowdedChannelUserMessage

func isChannelSelectionErrorCode(code types.ErrorCode) bool {
	return code == types.ErrorCodeGetChannelFailed || code == types.ErrorCodeNoAvailableChannel
}

func shouldReturnCrowdedForRetrySelectionFailure(relayInfo *relaycommon.RelayInfo, err *types.NewAPIError) bool {
	if relayInfo == nil || err == nil || !isChannelSelectionErrorCode(err.GetErrorCode()) {
		return false
	}
	return service.IsUpstreamCrowdedRelayError(relayInfo.LastError)
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	case *dto.AudioRequest:
		// Audio speech reservation relies on TokenType and CombineText regardless of CountToken flags.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		info.InitChannelMeta(c)
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	if channelID, ok := specificChannelID(c); ok {
		channel, err := model.CacheGetChannel(channelID)
		if err != nil {
			return nil, types.NewError(fmt.Errorf("%s: %w", i18n.T(c, i18n.MsgRelaySpecificChannelNotFound, map[string]any{"ChannelId": channelID}), err), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		if channel == nil {
			return nil, types.NewError(errors.New(i18n.T(c, i18n.MsgRelaySpecificChannelNotFound, map[string]any{"ChannelId": channelID})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		if !service.ChannelAllowsCaller(c, channel) {
			c.Set(service.VideoSubmissionReleaseClaimKey, true)
			return nil, types.NewErrorWithStatusCode(
				errors.New(service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c))),
				types.ErrorCodeAccessDenied,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithUserFacingMessage(),
			)
		}
		if capability := service.GetRequiredChannelCapability(c); !service.ChannelSupportsCapability(channel, capability) {
			return nil, types.NewErrorWithStatusCode(
				service.RequiredChannelCapabilityError(capability),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
		newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
		if newAPIError != nil {
			return nil, newAPIError
		}
		info.InitChannelMeta(c)
		return channel, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	if err != nil {
		apiErr := types.NewError(errors.New(i18n.T(c, i18n.MsgRelayGetChannelFailedRetry, map[string]any{"Group": selectGroup, "Model": info.OriginModelName, "Error": err.Error()})), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		apiErr.SetMessage(i18n.TForSite(c, i18n.MsgRelayGetChannelFailedRetry, map[string]any{"Group": selectGroup, "Model": info.OriginModelName, "Error": err.Error()}))
		return nil, apiErr
	}
	if channel == nil {
		apiErr := types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayNoAvailableChannelRetry, map[string]any{"Group": selectGroup, "Model": info.OriginModelName})), types.ErrorCodeNoAvailableChannel, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		apiErr.SetMessage(i18n.TForSite(c, i18n.MsgRelayNoAvailableChannelRetry, map[string]any{"Group": selectGroup, "Model": info.OriginModelName}))
		return nil, apiErr
	}

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	info.InitChannelMeta(c)
	service.MarkChannelAffinityUsed(c, selectGroup, channel.Id)
	return channel, nil
}

func isResponsesRelayMode(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	return info.RelayMode == relayconstant.RelayModeResponses ||
		info.RelayMode == relayconstant.RelayModeResponsesCompact
}

func specificChannelID(c *gin.Context) (int, bool) {
	if c == nil {
		return 0, false
	}
	value, ok := c.Get("specific_channel_id")
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return v, v > 0
	case string:
		id, err := strconv.Atoi(strings.TrimSpace(v))
		return id, err == nil && id > 0
	default:
		return 0, false
	}
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if c != nil && (c.GetBool(service.ImageNoRetryKey) || c.GetInt("image_attempt_count") >= service.MaxImageAttempts) {
		return false
	}
	if openaiErr == nil {
		return false
	}
	if c != nil && c.Writer != nil && c.Writer.Written() {
		return false
	}
	if openaiErr.GetErrorCode() == types.ErrorCodeReadResponseBodyFailed || openaiErr.GetErrorCode() == service.RelayErrorCodeClientDisconnected {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if service.IsImageCapacityRejection(openaiErr) || c.GetBool(service.ImagePollingTimeoutKey) {
		return true
	}
	// Force retry on rate-limit errors so the *current* request transparently
	// switches to the next channel. Without this, a 4xx "reached your limit"
	// would fall through to the status-code table (4xx defaults to no-retry)
	// and the user sees the error even though we just cooled the channel.
	// Important: exclude permanent-disable signals — a quota/credential-fatal
	// upstream error can also be 429, and retrying it would just burn the next
	// channel for the same reason.
	channelType := c.GetInt("channel_type")
	if cooldown, _ := service.ShouldCooldownChannelForChannel(channelType, openaiErr); cooldown {
		if service.ShouldPreferCooldownOverDisable(channelType, openaiErr) {
			return true
		}
		if service.ShouldDisableChannel(channelType, openaiErr) {
			// Permanent-disable signal that also looks like rate-limit (e.g.
			// quota-fatal 429). Don't retry — the next channel would just hit
			// the same upstream policy. Also blocks the default 429-retry path
			// below from kicking in.
			return false
		}
		return true
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	// Some upstream routes reject otherwise valid inputs with this code while
	// another route for the same model can accept them. Keep the normal retry
	// guards and channel exclusion; do not make all HTTP 400 errors retryable.
	if isUpstreamInputTokenRangeRejection(openaiErr) {
		return true
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

const maxSameChannelRetryTimes = 3

var sameChannelRetryBaseBackoff = 400 * time.Millisecond

func effectiveSameChannelRetryTimes() int {
	n := common.SameChannelRetryTimes
	if n <= 0 {
		return 0
	}
	if n > maxSameChannelRetryTimes {
		return maxSameChannelRetryTimes
	}
	return n
}

func restoreAutoGroupSelectionState(c *gin.Context, idx any, hasIdx bool, retryIdx any, hasRetryIdx bool) {
	if c == nil {
		return
	}
	if hasIdx {
		common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, idx)
	} else {
		delete(c.Keys, string(constant.ContextKeyAutoGroupIndex))
	}
	if hasRetryIdx {
		common.SetContextKey(c, constant.ContextKeyAutoGroupRetryIndex, retryIdx)
	} else {
		delete(c.Keys, string(constant.ContextKeyAutoGroupRetryIndex))
	}
}

func canScheduleSameChannelFallbackNext(c *gin.Context, relayInfo *relaycommon.RelayInfo, lastErr *types.NewAPIError, lastFailedChannelID int, used int) bool {
	if c == nil || relayInfo == nil || lastErr == nil || used >= effectiveSameChannelRetryTimes() || lastFailedChannelID <= 0 {
		return false
	}
	excluded := service.GetExcludedChannelsForRequest(c)
	if len(excluded) != 1 || excluded[0] != lastFailedChannelID {
		return false
	}
	if !sameChannelContextGuardsPass(c, relayInfo) {
		return false
	}
	return isSameChannelTransientRetryable(c, lastErr)
}

func sameChannelContextGuardsPass(c *gin.Context, relayInfo *relaycommon.RelayInfo) bool {
	if c == nil || relayInfo == nil {
		return false
	}
	if c.Writer != nil && c.Writer.Written() {
		return false
	}
	if relayInfo.RelayFormat == types.RelayFormatOpenAIRealtime {
		return false
	}
	if c.GetBool(service.ImageNoRetryKey) ||
		c.GetBool(service.ImagePollingTimeoutKey) ||
		c.GetBool(service.ImageResultUnknownKey) ||
		c.GetInt("image_attempt_count") >= service.MaxImageAttempts {
		return false
	}
	if _, pinned := c.Get("specific_channel_id"); pinned {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	return true
}

func canAttemptSingleChannelTransientRetry(c *gin.Context, relayInfo *relaycommon.RelayInfo, channelErr *types.NewAPIError, lastFailedChannelID int, used int) bool {
	if c == nil || relayInfo == nil || channelErr == nil || relayInfo.LastError == nil {
		return false
	}
	if channelErr.GetErrorCode() != types.ErrorCodeNoAvailableChannel {
		return false
	}
	if used >= effectiveSameChannelRetryTimes() || lastFailedChannelID <= 0 {
		return false
	}
	// Restrict same-channel retry to truly single-channel pools; multi-channel
	// pools already failed over to backup channels before exhausting selection.
	excluded := service.GetExcludedChannelsForRequest(c)
	if len(excluded) != 1 || excluded[0] != lastFailedChannelID {
		return false
	}
	if !sameChannelContextGuardsPass(c, relayInfo) {
		return false
	}
	return isSameChannelTransientRetryable(c, relayInfo.LastError)
}

func isPermanentNonRetryableForSameChannel(apiErr *types.NewAPIError) bool {
	if apiErr == nil {
		return true
	}
	errCode := apiErr.GetErrorCode()
	switch errCode {
	case types.ErrorCodeInsufficientUserQuota,
		types.ErrorCodeInvalidRequest,
		types.ErrorCodeSensitiveWordsDetected,
		types.ErrorCodeReadResponseBodyFailed,
		service.RelayErrorCodeClientDisconnected:
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(errCode) {
		return true
	}
	raw := strings.ToLower(strings.TrimSpace(apiErr.RawError() + " " + apiErr.Error()))
	for _, marker := range []string{
		"insufficient_quota",
		"insufficient_user_quota",
		"insufficient balance",
		"invalid_api_key",
		"authentication_error",
		"permission_error",
		"account_deactivated",
		"billing_not_active",
		"quota exceeded",
		"out of budget",
		"content_policy",
	} {
		if strings.Contains(raw, marker) {
			return true
		}
	}
	return false
}

func isSameChannelTransientRetryable(c *gin.Context, apiErr *types.NewAPIError) bool {
	if apiErr == nil || types.IsSkipRetryError(apiErr) || isPermanentNonRetryableForSameChannel(apiErr) {
		return false
	}
	// Never retry 4xx (400/401/403/404/429 rate-limit or quota) or gateway timeouts (504/524)
	// against the exact same channel — doing so amplifies rate-limit storms or doubles timeouts.
	if apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
		return false
	}
	if operation_setting.IsAlwaysSkipRetryStatusCode(apiErr.StatusCode) {
		return false
	}
	channelType := 0
	if c != nil {
		channelType = c.GetInt("channel_type")
	}
	// If the error triggers channel cooldown (e.g. rate-limit or dead-host timeout)
	// and is NOT transient server overload, do not hammer the same channel immediately.
	if !service.IsServerOverloadedRelayError(apiErr) {
		if cooldown, _ := service.ShouldCooldownChannelForChannel(channelType, apiErr); cooldown {
			return false
		}
	}
	if service.IsServerOverloadedRelayError(apiErr) || apiErr.GetErrorCode() == types.ErrorCodeEmptyResponse {
		return true
	}
	switch apiErr.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable:
		return true
	default:
		return false
	}
}

func waitSameChannelRetryBackoff(c *gin.Context, attempt int) bool {
	delay := sameChannelRetryBaseBackoff * time.Duration(attempt+1)
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	if c == nil || c.Request == nil {
		<-timer.C
		return true
	}
	select {
	case <-timer.C:
		return true
	case <-c.Request.Context().Done():
		return false
	}
}

func isUpstreamInputTokenRangeRejection(apiErr *types.NewAPIError) bool {
	if apiErr.StatusCode != http.StatusBadRequest || apiErr.GetErrorType() != types.ErrorTypeOpenAIError {
		return false
	}
	switch apiErr.GetErrorCode() {
	case "input_tokens_out_of_range":
		return true
	case "", "unknown_error", types.ErrorCodeBadResponseStatusCode:
		// Chat-compatible relays can omit the code and leave only this message.
		return strings.TrimSpace(apiErr.RawError()) == "input_tokens_out_of_range"
	default:
		return false
	}
}

func relayErrorAfterRetrySelectionFailure(primaryErr, selectionErr *types.NewAPIError) *types.NewAPIError {
	if primaryErr != nil {
		return primaryErr
	}
	return selectionErr
}

func newClientDisconnectedRelayError(c *gin.Context) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		errors.New(service.ClientDisconnectTerminalStatus(c)),
		service.RelayErrorCodeClientDisconnected,
		499,
		types.ErrOptionWithSkipRetry(),
		types.ErrOptionWithNoRecordErrorLog(),
	)
}

func normalizeClientDisconnectedRelayError(c *gin.Context, err *types.NewAPIError) *types.NewAPIError {
	if err != nil && err.GetErrorCode() == service.RelayErrorCodeClientDisconnected {
		return err
	}
	return newClientDisconnectedRelayError(c)
}

func shouldLogRelayErrorAsError(err *types.NewAPIError) bool {
	return err != nil && err.GetErrorCode() != service.RelayErrorCodeClientDisconnected
}

func newEstimateRequestTokenError(err error) *types.NewAPIError {
	if errors.Is(err, common.ErrUnsupportedAudioFormat) {
		return types.NewErrorWithStatusCode(
			err,
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
			types.ErrOptionWithNoRecordErrorLog(),
		)
	}
	return types.NewError(err, types.ErrorCodeCountTokenFailed)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	processChannelErrorWithRelayInfo(c, nil, channelError, err)
}

func processChannelErrorWithRelayInfo(c *gin.Context, relayInfo *relaycommon.RelayInfo, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, err.Error()))
	if service.IsServerOverloadedRelayError(err) || service.IsImageCapacityRejection(err) {
		// Capacity overload is request-local. Keep the audit log, but do not
		// persistently cool or disable a channel that is still serving other
		// requests successfully.
		recordRelayErrorLog(c, relayInfo, &channelError, err)
		return
	}
	triggerUpstreamBalanceRefreshFromRelayError(channelError, err)
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	//
	// Permanent disable (invalid_api_key, account_deactivated, …) takes precedence
	// over cooldown — a credential/quota-fatal 429 must not be treated as a recoverable
	// rate-limit. Cooldown only fires when the error is rate-limit-like AND not a
	// permanent-disable signal. Codex rolling-window usage exhaustion is the
	// exception: it is recoverable at the upstream-provided Retry-After time, so
	// cooldown_until must win over broad 429 auto-disable rules.
	now := time.Now()
	shouldCooldown, duration, cooldownDiagnostics := service.ResolveChannelCooldownForError(channelError, err, now)
	triggerCodexUsageLimitAlertFromRelayError(channelError, err)
	if shouldCooldown && channelError.AutoBan && service.ShouldPreferCooldownOverDisable(channelError.ChannelType, err) {
		until := now.Add(duration)
		gopool.Go(func() {
			service.CooldownChannelWithDiagnostics(channelError, err.Error(), until, cooldownDiagnostics)
		})
	} else if service.ShouldDisableChannel(channelError.ChannelType, err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	} else if shouldCooldown && channelError.AutoBan {
		// Persistent DB cooldown still requires AutoBan — it changes channel
		// status (visible in admin UI) and routing across all subsequent
		// requests, so we respect the admin's AutoBan=false intent. Channels
		// with AutoBan=false are protected within this single request via the
		// per-request exclusion set (see ExcludeChannelForRequest call in
		// relayHelper), preventing the 9->9->9->9->9 death spiral without
		// any DB state change.
		until := now.Add(duration)
		gopool.Go(func() {
			service.CooldownChannelWithDiagnostics(channelError, err.Error(), until, cooldownDiagnostics)
		})
	}

	recordRelayErrorLog(c, relayInfo, &channelError, err)
}

func recordRelayErrorLog(c *gin.Context, relayInfo *relaycommon.RelayInfo, channelError *types.ChannelError, err *types.NewAPIError) {
	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId, other := buildRelayErrorLogFields(c, relayInfo, channelError, err)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveRawErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

func buildRelayErrorLogFields(c *gin.Context, relayInfo *relaycommon.RelayInfo, channelError *types.ChannelError, err *types.NewAPIError) (int, map[string]interface{}) {
	selectionFailure := channelError == nil && err != nil && isChannelSelectionErrorCode(err.GetErrorCode())
	channelId := c.GetInt("channel_id")
	if channelError != nil {
		channelId = channelError.ChannelId
	} else if selectionFailure {
		channelId = 0
	}
	other := make(map[string]interface{})
	if c.Request != nil && c.Request.URL != nil {
		other["request_path"] = c.Request.URL.Path
	}
	other["error_type"] = err.GetErrorType()
	other["error_code"] = err.GetErrorCode()
	other["status_code"] = err.StatusCode
	other["channel_id"] = channelId
	// What the caller was (or would be) shown. The user-facing log view swaps
	// this in for the raw content so the console never reveals more than the
	// API response did; admins keep the raw text in `content`.
	userMessage, userCode, userStatus := service.PreviewRelayErrorForUser(c, err)
	other[model.LogOtherUserMessage] = userMessage
	other[model.LogOtherUserErrorCode] = string(userCode)
	other[model.LogOtherUserStatusCode] = userStatus
	if c.GetBool(service.ImagePollingTimeoutKey) {
		other["image_polling_timeout"] = true
	}
	if until, ok := c.Get("image_channel_backoff_until"); ok {
		other["image_channel_backoff_until"] = until
	}
	if c.GetBool(service.ImageTimeoutFailoverKey) {
		other["image_timeout_failover"] = true
	}
	failure := service.ClassifyRelayFailure(c, err)
	other["failure_class"] = failure.Class
	other["failure_stage"] = failure.Stage
	if failure.TransportKind != "" {
		other["transport_kind"] = failure.TransportKind
	}
	if channelError != nil {
		other["channel_name"] = channelError.ChannelName
		other["channel_type"] = channelError.ChannelType
	} else if selectionFailure {
		other["channel_name"] = ""
		other["channel_type"] = 0
		other["channel_selection_failed"] = true
	} else {
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
	}
	adminInfo := make(map[string]interface{})
	useChannels := c.GetStringSlice("use_channel")
	adminInfo["use_channel"] = useChannels
	if len(useChannels) > 1 {
		other["request_error_attempt"] = map[string]interface{}{
			"count":              len(useChannels),
			"channel_ids":        useChannels,
			"current_channel_id": channelId,
			"last_status_code":   err.StatusCode,
			"last_error_type":    err.GetErrorType(),
			"last_error_code":    err.GetErrorCode(),
		}
	}
	isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
	if isMultiKey {
		adminInfo["is_multi_key"] = true
		adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	}
	service.AppendChannelAffinityAdminInfo(c, adminInfo)
	other["admin_info"] = adminInfo
	service.AttachAdminMetadataToOther(c, other)
	service.AppendResponsesStreamEvidence(c, other)
	service.AppendRetryDiagnostics(relayInfo, other)
	return channelId, other
}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *dto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		errType := "upstream_error"
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		} else if mjErr.Code == http.StatusForbidden {
			statusCode = http.StatusForbidden
			errType = string(types.ErrorCodeAccessDenied)
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        errType,
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if submission := service.VideoSubmissionFromContext(c); submission != nil {
		relayInfo.PublicTaskID = submission.PublicTaskID
		c.Set(service.VideoSubmitDeferKey, true)
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *dto.TaskError
	successChannelID := 0
	defer func() {
		finishFailedTaskRelay(c, relayInfo, taskErr)
	}()

	retryParam := &service.RetryParam{
		Ctx:        c,
		TokenGroup: relayInfo.TokenGroup,
		ModelName:  relayInfo.OriginModelName,
		Retry:      common.GetPointer(0),
	}

	const maxVideoChannelCapacityReselections = 3
	capacityReselections := 0
	for allowCapacityReselect := false; retryParam.GetRetry() <= common.RetryTimes || allowCapacityReselect; retryParam.IncreaseRetry() {
		allowCapacityReselect = false
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				var lockErr *dto.TaskError
				channel, lockErr = setupLockedChannelForRetry(c, relayInfo, lockedCh)
				if lockErr != nil {
					taskErr = lockErr
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.RawError())
				if taskErr == nil {
					taskErr = service.TaskErrorFromAPIError(channelErr)
				}
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr == nil {
			successChannelID = channel.Id
			break
		}

		c.Set("task_upstream_model", relayInfo.UpstreamModelName)
		chKey := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
		isTencentMagi := ratio_setting.IsTokenHubMagiRoute(channel.Type, chKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			ratio_setting.IsTokenHubPrevisRoute(channel.Type, chKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			ratio_setting.IsVODMagiRoute(channel.Type, chKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName) ||
			constant.Is3DTaskPlatform(constant.TaskPlatform(c.GetString("platform")))
		isVODKling := ratio_setting.IsVODKlingRoute(channel.Type, chKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName)
		isVODPixVerse := ratio_setting.IsVODPixVerseRoute(channel.Type, chKey, relayInfo.UsingGroup, relayInfo.OriginModelName, relayInfo.UpstreamModelName)
		if !taskErr.LocalError && !((channel.Type == constant.ChannelTypeSandAI || channel.Type == constant.ChannelTypeKlingV4 || isTencentMagi || isVODKling || isVODPixVerse) && taskErr.StatusCode == http.StatusTooManyRequests) {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if c.GetBool("video_channel_capacity_exceeded") {
			if relayInfo.LockedChannel == nil && shouldRetryTaskRelay(c, channel.Id, taskErr, maxVideoChannelCapacityReselections-capacityReselections) {
				capacityReselections++
				allowCapacityReselect = true
				service.ExcludeChannelForRequest(c, channel.Id)
				continue
			}
			break
		}
		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
		service.ExcludeChannelForRequest(c, channel.Id)
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	if taskErr == nil && result != nil && result.Batch != nil {
		// The batch is accepted and paid for; the provider calls happen after the
		// receipt, item by item. Nothing here waits for a generation.
		receipt, receiptErr := service.VideoBatchReceiptFor(c.Request.Context(), result.Batch, result.BatchItems)
		if receiptErr != nil {
			c.Set(service.VideoSubmissionUnknownKey, true)
			respondTaskError(c, service.TaskErrorWrapperLocal(errors.New("video batch receipt unavailable"), "video_submission_unknown", http.StatusServiceUnavailable))
			return
		}
		service.RecordChannelAffinity(c, successChannelID)
		service.SetCompatVideoDeliveryHeader(c, relayInfo.DirectVideoDelivery)
		service.VideoBatchResponse(c, http.StatusAccepted, receipt)
		dispatcher := service.VideoBatchDispatcher
		if dispatcher == nil {
			dispatcher = relay.DispatchVideoBatch
		}
		go dispatcher(context.Background(), result.Batch.ID)
		return
	}

	if taskErr == nil && result != nil && result.Deferred {
		task := service.ReservedVideoTask(c)
		if task == nil {
			c.Set(service.VideoSubmissionUnknownKey, true)
			respondTaskError(c, service.TaskErrorWrapperLocal(errors.New("video reservation missing"), string(types.ErrorCodeVideoReservationFailed), http.StatusServiceUnavailable))
			return
		}
		service.WriteVideoSubmitReceipt(c, task, result.ModelName, relayInfo.PriceData.OtherRatios)
		service.RecordChannelAffinity(c, successChannelID)
		relay.EnqueueReservedVideoSubmit(result.ReservedTaskID)
		return
	}

	if taskErr == nil && service.VideoSubmissionFromContext(c) != nil {
		if err := service.AcceptVideoTask(c, relayInfo, result.UpstreamTaskID, result.TaskData, result.Quota); err != nil {
			c.Set(service.VideoSubmissionUnknownKey, true)
			taskErr = service.TaskErrorWrapperLocal(errors.New("video acceptance requires reconciliation"), "video_submission_unknown", 503)
		} else {
			service.RecordChannelAffinity(c, successChannelID)
		}
		return
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		service.RecordChannelAffinity(c, successChannelID)
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.ResultObjectKey = result.ResultObjectKey
		task.PrivateData.ExternalVideoOutput = result.ExternalVideoOutput
		task.PrivateData.DirectVideoDelivery = result.DirectVideoDelivery
		task.PrivateData.DirectVideoDeliveryByChannel = result.DirectVideoDeliveryByChannel
		task.PrivateData.VideoDeliveryManaged = result.VideoDeliveryManaged
		if result.ExecPool != "" {
			task.PrivateData.ExecPool = result.ExecPool
		}
		task.PrivateData.ReferenceVideoObjectKeys = append([]string(nil), relayInfo.ReferenceVideoObjectKeys...)
		if len(relayInfo.ReferenceMediaKinds) > 0 {
			task.PrivateData.ReferenceMediaKinds = append([]string(nil), relayInfo.ReferenceMediaKinds...)
		}
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.SubscriptionPreConsumed = relayInfo.SubscriptionPreConsumed
		task.PrivateData.WalletPreConsumed = relayInfo.WalletPreConsumed
		task.PrivateData.TeamID = relayInfo.TeamID
		task.PrivateData.TeamPublicID = relayInfo.TeamPublicID
		task.PrivateData.TeamBillingMonth = relayInfo.TeamBillingMonth
		task.PrivateData.TokenId = relayInfo.TokenId
		pricebookID := c.GetString("pricebook_id")
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			PricebookID:         pricebookID,
			PricingVersion:      c.GetString("pricing_version"),
			BillingCurrency:     c.GetString("billing_currency"),
			ModelPrice:          relayInfo.PriceData.ModelPrice,
			DowngradeModelPrice: service.ResolveWan3PrimeDowngradeModelPrice(pricebookID, relayInfo),
			GroupRatio:          relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:          relayInfo.PriceData.ModelRatio,
			OtherRatios:         relayInfo.PriceData.OtherRatios,
			OriginModelName:     relayInfo.OriginModelName,
			PerCallBilling:      common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
			PreConsumed:         relayInfo.FinalPreConsumedQuota > 0,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应。走和文本 Relay 相同的呈现规则：
// 本地可操作错误保留文案，上游/内部错误替换为站点语言的中性提示并附 request id。
func finishFailedTaskRelay(c *gin.Context, info *relaycommon.RelayInfo, taskErr *dto.TaskError) {
	if taskErr == nil {
		return
	}
	if service.VideoSubmissionFromContext(c) != nil {
		service.FinishFailedVideoSubmit(c, taskErr.Message)
		// Before funding succeeds, snapshots belong to this request rather than
		// a persisted task. The task lifecycle cannot release them on rejection.
		if service.ReservedVideoTask(c) == nil {
			service.CleanupReferenceVideos(info.ReferenceVideoObjectKeys)
		}
		return
	}
	if info.Billing != nil {
		info.Billing.Refund(c)
	}
	service.CleanupReferenceVideos(info.ReferenceVideoObjectKeys)
}

func respondTaskError(c *gin.Context, taskErr *dto.TaskError) {
	var apiErr *types.NewAPIError
	if taskErr.LocalError {
		opts := []types.NewAPIErrorOptions{types.ErrOptionWithSkipRetry()}
		if taskErr.UserFacing {
			opts = append(opts, types.ErrOptionWithUserFacingMessage())
		}
		apiErr = types.NewErrorWithStatusCode(taskErrorCause(taskErr), types.ErrorCode(taskErr.Code), taskErr.StatusCode, opts...)
	} else {
		apiErr = types.NewOpenAIError(taskErrorCause(taskErr), types.ErrorCode(taskErr.Code), taskErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	service.PresentRelayErrorForUser(c, apiErr)
	taskErr.Code = string(apiErr.GetErrorCode())
	taskErr.Message = apiErr.Error()
	taskErr.StatusCode = apiErr.StatusCode
	// Pre-handler /v1/media/tasks rejections that release the claim bypass
	// writeManagedVideoProjection; emit the managed media {"error": ...} envelope
	// directly so clients see the same schema as every other /v1/media/tasks 429.
	if c.GetString(service.MediaTaskRefContextKey) != "" && c.GetBool(service.VideoSubmissionReleaseClaimKey) {
		c.Header("Cache-Control", "no-store")
		c.JSON(taskErr.StatusCode, gin.H{
			"error": gin.H{
				"code":       taskErr.Code,
				"category":   service.MediaErrorCategory(taskErr.StatusCode),
				"message":    taskErr.Message,
				"request_id": c.GetString(common.RequestIdKey),
			},
		})
		return
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func taskErrorCause(taskErr *dto.TaskError) error {
	if strings.TrimSpace(taskErr.Message) != "" {
		return errors.New(taskErr.Message)
	}
	if taskErr.Error != nil {
		return taskErr.Error
	}
	return errors.New(taskErr.Code)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *dto.TaskError, retryTimes int) bool {
	if c != nil && c.GetBool("video_channel_capacity_exceeded") {
		// Serialized channel-capacity admission failed before any funding or
		// upstream call: allow clean reselection to the next compatible channel
		// (closing any race window between pre-selection and admission).
		if c.GetBool(service.VideoSubmissionSentKey) || service.ReservedVideoTask(c) != nil {
			return false
		}
		if retryTimes <= 0 {
			return false
		}
		if _, ok := c.Get("specific_channel_id"); ok {
			return false
		}
		return true
	}
	if service.VideoSubmissionFromContext(c) != nil {
		return false
	}
	if taskErr == nil {
		return false
	}
	// Higgsfield Idempotency-Key is account-scoped and Sand AI / TokenHub MAGI-2 /
	// Kling 4.0 task creation is not idempotent; never rotate to another key/channel
	// after an ambiguous paid create failure (5xx/transport error without explicit rejection).
	channelType := c.GetInt("channel_type")
	chKey := common.GetContextKeyString(c, constant.ContextKeyChannelKey)
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	originModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	upstreamModel := c.GetString("task_upstream_model")
	isNonIdempotent := channelType == constant.ChannelTypeHiggsfield ||
		channelType == constant.ChannelTypeSandAI ||
		channelType == constant.ChannelTypeKlingV4 ||
		ratio_setting.IsTokenHubMagiRoute(channelType, chKey, usingGroup, originModel, upstreamModel) ||
		ratio_setting.IsTokenHubPrevisRoute(channelType, chKey, usingGroup, originModel, upstreamModel) ||
		ratio_setting.IsVODMagiRoute(channelType, chKey, usingGroup, originModel, upstreamModel) ||
		ratio_setting.IsVODKlingRoute(channelType, chKey, usingGroup, originModel, upstreamModel) ||
		ratio_setting.IsVODPixVerseRoute(channelType, chKey, usingGroup, originModel, upstreamModel) ||
		constant.Is3DTaskPlatform(constant.TaskPlatform(c.GetString("platform")))
	if isNonIdempotent && !c.GetBool("video_submission_rejected") {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}

func setupLockedChannelForRetry(c *gin.Context, relayInfo *relaycommon.RelayInfo, lockedCh *model.Channel) (*model.Channel, *dto.TaskError) {
	channel, err := model.GetChannelById(lockedCh.Id, true)
	if err != nil {
		return lockedCh, service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if channel.Status != common.ChannelStatusEnabled {
		return channel, service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	if !service.ChannelAllowsCaller(c, channel) {
		c.Set(service.VideoSubmissionReleaseClaimKey, true)
		return channel, service.TaskErrorWrapperLocal(
			errors.New(service.ExternalAPIBlockedMessage(c, service.ExternalAPIGloballyBlocked(c))),
			string(types.ErrorCodeAccessDenied),
			http.StatusForbidden,
		)
	}
	if channel.ChannelInfo.IsMultiKey {
		fp := strings.TrimSpace(relayInfo.PinnedChannelKeyFingerprint)
		pinnedKey, pinnedIdx, ok := channel.FindEnabledKeyByFingerprint(fp)
		if !ok {
			return channel, service.TaskErrorWrapperLocal(errors.New("the credential of the origin task is unavailable"), "channel_no_available_key", http.StatusBadRequest)
		}
		if setupErr := middleware.SetupContextForPinnedChannelCredential(c, channel, relayInfo.OriginModelName, pinnedKey, pinnedIdx); setupErr != nil {
			return channel, service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
		}
		return channel, nil
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
		return channel, service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
	}
	return channel, nil
}
