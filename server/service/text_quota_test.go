package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCalculateTextQuotaSummaryUnifiedForClaudeSemantic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 200,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:         100,
			CachedCreationTokens: 50,
		},
		ClaudeCacheCreation5mTokens: 10,
		ClaudeCacheCreation1hTokens: 20,
	}

	priceData := types.PriceData{
		ModelRatio:           1,
		CompletionRatio:      2,
		CacheRatio:           0.1,
		CacheCreationRatio:   1.25,
		CacheCreation5mRatio: 1.25,
		CacheCreation1hRatio: 2,
		GroupRatioInfo: types.GroupRatioInfo{
			GroupRatio: 1,
		},
	}

	chatRelayInfo := &relaycommon.RelayInfo{
		RelayFormat:             types.RelayFormatOpenAI,
		FinalRequestRelayFormat: types.RelayFormatClaude,
		OriginModelName:         "claude-3-7-sonnet",
		PriceData:               priceData,
		StartTime:               time.Now(),
	}
	messageRelayInfo := &relaycommon.RelayInfo{
		RelayFormat:             types.RelayFormatClaude,
		FinalRequestRelayFormat: types.RelayFormatClaude,
		OriginModelName:         "claude-3-7-sonnet",
		PriceData:               priceData,
		StartTime:               time.Now(),
	}

	chatSummary := calculateTextQuotaSummary(ctx, chatRelayInfo, usage)
	messageSummary := calculateTextQuotaSummary(ctx, messageRelayInfo, usage)

	require.Equal(t, messageSummary.Quota, chatSummary.Quota)
	require.Equal(t, messageSummary.CacheCreationTokens5m, chatSummary.CacheCreationTokens5m)
	require.Equal(t, messageSummary.CacheCreationTokens1h, chatSummary.CacheCreationTokens1h)
	require.True(t, chatSummary.IsClaudeUsageSemantic)
	require.Equal(t, 1488, chatSummary.Quota)
}

func TestClaimTextUsageReceiptIgnoresHTTPRetryRequestID(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set(common.RequestIdKey, "request-first")
	info := &relaycommon.RelayInfo{
		UserId: 42, TokenId: 7, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 253},
		UsingGroup: "claude_max", UsageReceiptProvider: "cursor-sdk",
		UsageReceiptId: "cursor-sdk:stable-run",
	}
	summary := textQuotaSummary{
		ModelName: "claude-fable-5", Quota: 1234,
		PromptTokens: 1000, CompletionTokens: 200, CacheTokens: 100,
	}

	claim, err := claimTextUsageReceipt(ctx, info, summary)
	require.NoError(t, err)
	require.True(t, claim.Applied)
	ctx.Set(common.RequestIdKey, "request-replay")
	info.ChannelMeta.ChannelId = 999
	info.UsingGroup = "another-compatible-group"
	claim, err = claimTextUsageReceipt(ctx, info, summary)
	require.NoError(t, err)
	require.False(t, claim.Applied)

	var count int64
	require.NoError(t, model.DB.Model(&model.UsageBillingReceipt{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestClaimCursorAgentV1ReceiptIgnoresSegmentUsageButKeepsIdentity(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set(common.RequestIdKey, "tool-segment")
	info := &relaycommon.RelayInfo{
		UserId: 42, TokenId: 7, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 301},
		UsageReceiptProvider: "cursor-agent-v1", UsageReceiptId: "cursor-agent-v1:stable-run",
	}
	first, err := claimTextUsageReceipt(ctx, info, textQuotaSummary{ModelName: "glm-5.2", Quota: 2401, CompletionTokens: 15})
	require.NoError(t, err)
	require.True(t, first.Applied)
	ctx.Set(common.RequestIdKey, "resume-segment")
	second, err := claimTextUsageReceipt(ctx, info, textQuotaSummary{ModelName: "glm-5.2", Quota: 2403, CompletionTokens: 45})
	require.NoError(t, err)
	require.False(t, second.Applied)

	var receipt model.UsageBillingReceipt
	require.NoError(t, model.DB.Where("provider = ? AND receipt_id = ?", info.UsageReceiptProvider, info.UsageReceiptId).First(&receipt).Error)
	require.EqualValues(t, 2401, receipt.Quota)
	require.Equal(t, model.UsageBillingReceiptStateFinal, receipt.State)
}

func TestPostTextConsumeQuotaSettlesCursorAgentV1ToolSegmentsOnce(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const (
		userID    = 4701
		tokenID   = 4702
		channelID = 4703
	)
	seedUser(t, userID, 100)
	seedToken(t, tokenID, userID, "agent-v1-receipt-token", 100)
	seedChannel(t, channelID)
	newRequest := func(requestID string, reservation int64) (*gin.Context, *relaycommon.RelayInfo) {
		require.NoError(t, model.DecreaseUserQuotaStrict(userID, int(reservation)))
		require.NoError(t, model.DecreaseTokenQuota(tokenID, "agent-v1-receipt-token", int(reservation)))
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		ctx.Set(common.RequestIdKey, requestID)
		ctx.Set("token_name", "agent-v1-receipt-token")
		now := time.Now()
		info := &relaycommon.RelayInfo{
			UserId: userID, TokenId: tokenID, TokenKey: "agent-v1-receipt-token",
			OriginModelName: "glm-5.2", StartTime: now, FirstResponseTime: now,
			BillingSource: BillingSourceWallet, WalletPreConsumed: reservation, FinalPreConsumedQuota: int(reservation),
			PreConsumeChannelType: constant.ChannelTypeCursorAgentV1,
			UsageReceiptProvider:  "cursor-agent-v1", UsageReceiptId: "cursor-agent-v1:one-logical-run",
			ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCursorAgentV1, ChannelId: channelID},
		}
		info.Billing = &BillingSession{relayInfo: info, funding: &WalletFunding{userId: userID, consumed: int(reservation)}, preConsumedQuota: int(reservation), tokenConsumed: int(reservation)}
		return ctx, info
	}

	firstCtx, firstInfo := newRequest("agent-v1-tool-segment", 5)
	firstCtx.Set("cursor_agent_v1_hosted_search_requests", 1)
	PostTextConsumeQuota(firstCtx, firstInfo, &dto.Usage{CompletionTokens: 1, TotalTokens: 1}, nil)
	require.Equal(t, 95, mcUserQuota(t, userID))
	secondCtx, secondInfo := newRequest("agent-v1-resume-segment", 7)
	PostTextConsumeQuota(secondCtx, secondInfo, &dto.Usage{CompletionTokens: 9, TotalTokens: 9}, nil)
	require.Equal(t, 95, mcUserQuota(t, userID), "resume pre-consume must be refunded as the same logical run")

	var receipt model.UsageBillingReceipt
	require.NoError(t, model.DB.Where("provider = ? AND receipt_id = ?", firstInfo.UsageReceiptProvider, firstInfo.UsageReceiptId).First(&receipt).Error)
	require.Equal(t, model.UsageBillingReceiptStateFinal, receipt.State)
	require.EqualValues(t, 5, receipt.Quota)
	var logCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ? AND user_id = ?", model.LogTypeConsume, userID).Count(&logCount).Error)
	require.EqualValues(t, 1, logCount)
	var consumeLog model.Log
	require.NoError(t, model.LOG_DB.Where("type = ? AND user_id = ?", model.LogTypeConsume, userID).First(&consumeLog).Error)
	require.Zero(t, consumeLog.PromptTokens)
	require.Equal(t, 1, consumeLog.CompletionTokens)
	require.Equal(t, 5, consumeLog.Quota)
	var logOther map[string]any
	require.NoError(t, common.UnmarshalJsonStr(consumeLog.Other, &logOther))
	require.Equal(t, model.UsageBillingReceiptStateFinal, logOther["usage_receipt_state"])
	require.Equal(t, true, logOther["usage_estimated"])
	require.Equal(t, "cursor_agent_v1_no_authoritative_input_receipt", logOther["usage_estimate_reason"])
	require.EqualValues(t, 1, logOther["cursor_agent_v1_hosted_search_call_count"])
	_, hasCache := logOther["cache_tokens"]
	require.False(t, hasCache)
	quality, ok := logOther["usage_quality"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, UsageQualityUnknown, quality["input"])
	require.Equal(t, UsageQualityUnknown, quality["cache_read"])
	require.Equal(t, UsageQualityUnknown, quality["cache_write"])
	require.Equal(t, UsageQualityUnknown, quality["output"])
	require.Equal(t, UsageQualityUnknown, quality["search"])
	require.Equal(t, UsageQualityUnknown, quality["citation"])
	require.Equal(t, UsageQualityUnknown, quality["progress"])
	require.Equal(t, UsageQualityObserved, quality["latency"])
	require.Equal(t, UsageQualityEstimated, quality["quota"])
	require.Equal(t, UsageEstimateBasisMaxRequestBoundaryOutputCharge, logOther["usage_estimate_basis"])
	require.Equal(t, UsageEstimateBasisMaxRequestBoundaryOutputCharge, logOther["usage_reconciliation_mode"])
	require.EqualValues(t, 5, logOther["usage_estimate_request_boundary"])
	observed, ok := logOther["usage_observed"].(map[string]any)
	require.True(t, ok)
	_, hasOutput := observed["output_tokens"]
	require.False(t, hasOutput)
	require.EqualValues(t, 1, observed["hosted_search_requests_approved"])
	_, hasCompleted := observed["completed_searches"]
	require.False(t, hasCompleted)
	_, hasProgress := observed["progress_event_count"]
	require.False(t, hasProgress)
	_, hasLatency := observed["latency_seconds"]
	require.True(t, hasLatency)
	_, hasLegacyTime := observed["use_time_seconds"]
	require.False(t, hasLegacyTime)
}

func TestPostTextConsumeQuotaSettlesCursorAgentV1MixedFollowUpOnce(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)
	const (
		userID    = 4801
		tokenID   = 4802
		channelID = 4803
	)
	seedUser(t, userID, 100)
	seedToken(t, tokenID, userID, "agent-v1-mixed-token", 100)
	seedChannel(t, channelID)
	newRequest := func(requestID string, reservation int64, replay bool) (*gin.Context, *relaycommon.RelayInfo) {
		require.NoError(t, model.DecreaseUserQuotaStrict(userID, int(reservation)))
		require.NoError(t, model.DecreaseTokenQuota(tokenID, "agent-v1-mixed-token", int(reservation)))
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		ctx.Set(common.RequestIdKey, requestID)
		ctx.Set("token_name", "agent-v1-mixed-token")
		now := time.Now()
		info := &relaycommon.RelayInfo{
			UserId: userID, TokenId: tokenID, TokenKey: "agent-v1-mixed-token",
			OriginModelName: "claude-sonnet-4-6", StartTime: now, FirstResponseTime: now,
			BillingSource: BillingSourceWallet, WalletPreConsumed: reservation, FinalPreConsumedQuota: int(reservation),
			PreConsumeChannelType: constant.ChannelTypeCursorAgentV1,
			UsageReceiptProvider:  "cursor-agent-v1", UsageReceiptId: "cursor-agent-v1:mixed-follow-up",
			UsageReceiptReplay: replay,
			ChannelMeta:        &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeCursorAgentV1, ChannelId: channelID},
		}
		info.Billing = &BillingSession{relayInfo: info, funding: &WalletFunding{userId: userID, consumed: int(reservation)}, preConsumedQuota: int(reservation), tokenConsumed: int(reservation)}
		return ctx, info
	}

	publicCtx, publicInfo := newRequest("mixed-public-request", 8, false)
	PostTextConsumeQuota(publicCtx, publicInfo, &dto.Usage{CompletionTokens: 11, TotalTokens: 11}, nil)
	require.Equal(t, 92, mcUserQuota(t, userID))

	replayCtx, replayInfo := newRequest("mixed-duplicate-retry", 8, true)
	PostTextConsumeQuota(replayCtx, replayInfo, &dto.Usage{CompletionTokens: 11, TotalTokens: 11}, nil)
	require.Equal(t, 92, mcUserQuota(t, userID), "duplicate mixed replay must refund pre-consume without a second charge")

	var receipt model.UsageBillingReceipt
	require.NoError(t, model.DB.Where("provider = ? AND receipt_id = ?", publicInfo.UsageReceiptProvider, publicInfo.UsageReceiptId).First(&receipt).Error)
	require.Equal(t, model.UsageBillingReceiptStateFinal, receipt.State)
	require.EqualValues(t, 8, receipt.Quota)
	var logCount int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ? AND user_id = ?", model.LogTypeConsume, userID).Count(&logCount).Error)
	require.EqualValues(t, 1, logCount)
}

func TestBillingSessionRefundImmediatelyIsSynchronousAndIdempotent(t *testing.T) {
	truncate(t)
	seedUser(t, 4201, 90)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	session := &BillingSession{
		relayInfo:        &relaycommon.RelayInfo{UserId: 4201, IsPlayground: true},
		funding:          &WalletFunding{userId: 4201, consumed: 10},
		preConsumedQuota: 10,
		tokenConsumed:    10,
	}

	require.NoError(t, session.RefundImmediately(ctx))
	require.Equal(t, 100, mcUserQuota(t, 4201))
	require.NoError(t, session.RefundImmediately(ctx))
	require.Equal(t, 100, mcUserQuota(t, 4201))
}

func TestPostTextConsumeQuotaSettlesOneTerminalReplayExactlyOnce(t *testing.T) {
	truncate(t)
	const (
		userID    = 4301
		tokenID   = 4302
		channelID = 4303
	)
	seedUser(t, userID, 100)
	seedToken(t, tokenID, userID, "receipt-token", 100)
	seedChannel(t, channelID)
	newRequest := func(requestID string) (*gin.Context, *relaycommon.RelayInfo) {
		require.NoError(t, model.DecreaseUserQuotaStrict(userID, 5))
		require.NoError(t, model.DecreaseTokenQuota(tokenID, "receipt-token", 5))
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		ctx.Set(common.RequestIdKey, requestID)
		ctx.Set("token_name", "receipt-token")
		now := time.Now()
		info := &relaycommon.RelayInfo{
			UserId: userID, TokenId: tokenID, TokenKey: "receipt-token",
			OriginModelName: "claude-fable-5", UsingGroup: "claude_max",
			StartTime: now, FirstResponseTime: now,
			BillingSource: BillingSourceWallet, WalletPreConsumed: 5,
			FinalPreConsumedQuota: 5,
			UsageReceiptProvider:  "cursor-sdk", UsageReceiptId: "cursor-sdk:e2e-terminal",
			PriceData: types.PriceData{
				ModelRatio: 1, CompletionRatio: 1,
				GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
			},
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType: constant.ChannelTypeCursorAgent, ChannelId: channelID,
			},
		}
		info.Billing = &BillingSession{
			relayInfo:        info,
			funding:          &WalletFunding{userId: userID, consumed: 5},
			preConsumedQuota: 5,
			tokenConsumed:    5,
		}
		return ctx, info
	}
	usage := &dto.Usage{PromptTokens: 10, TotalTokens: 10, UsageSemantic: "anthropic"}

	firstCtx, firstInfo := newRequest("receipt-first")
	PostTextConsumeQuota(firstCtx, firstInfo, usage, nil)
	secondCtx, secondInfo := newRequest("receipt-replay")
	secondInfo.UsageReceiptReplay = true
	PostTextConsumeQuota(secondCtx, secondInfo, usage, nil)

	var user model.User
	require.NoError(t, model.DB.First(&user, userID).Error)
	require.Equal(t, 90, user.Quota)
	require.Equal(t, 10, user.UsedQuota)
	require.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)
	require.EqualValues(t, 10, channel.UsedQuota)
	var consumeLogs int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).
		Where("type = ? AND user_id = ?", model.LogTypeConsume, userID).
		Count(&consumeLogs).Error)
	require.EqualValues(t, 1, consumeLogs)
	var receipts int64
	require.NoError(t, model.DB.Model(&model.UsageBillingReceipt{}).
		Where("provider = ? AND receipt_id = ?", "cursor-sdk", "cursor-sdk:e2e-terminal").
		Count(&receipts).Error)
	require.EqualValues(t, 1, receipts)
}

func TestCalculateTextQuotaSummaryUsesSplitClaudeCacheCreationRatios(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:             types.RelayFormatOpenAI,
		FinalRequestRelayFormat: types.RelayFormatClaude,
		OriginModelName:         "claude-3-7-sonnet",
		PriceData: types.PriceData{
			ModelRatio:           1,
			CompletionRatio:      1,
			CacheRatio:           0,
			CacheCreationRatio:   1,
			CacheCreation5mRatio: 2,
			CacheCreation1hRatio: 3,
			GroupRatioInfo: types.GroupRatioInfo{
				GroupRatio: 1,
			},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     100,
		CompletionTokens: 0,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedCreationTokens: 10,
		},
		ClaudeCacheCreation5mTokens: 2,
		ClaudeCacheCreation1hTokens: 3,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	// 100 + remaining(5)*1 + 2*2 + 3*3 = 118
	require.Equal(t, 118, summary.Quota)
}

func TestCalculateTextQuotaSummarySaturatesOversizedQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "expensive-model",
		PriceData: types.PriceData{
			ModelRatio:      1e20,
			CompletionRatio: 1,
			GroupRatioInfo: types.GroupRatioInfo{
				GroupRatio: 1,
			},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{PromptTokens: 100, TotalTokens: 100}
	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.Equal(t, common.MaxQuota, summary.Quota)
}

func TestCalculateTextQuotaSummaryUsesAnthropicUsageSemanticFromUpstreamUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "claude-3-7-sonnet",
		PriceData: types.PriceData{
			ModelRatio:           1,
			CompletionRatio:      2,
			CacheRatio:           0.1,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 2,
			GroupRatioInfo: types.GroupRatioInfo{
				GroupRatio: 1,
			},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 200,
		UsageSemantic:    "anthropic",
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:         100,
			CachedCreationTokens: 50,
		},
		ClaudeCacheCreation5mTokens: 10,
		ClaudeCacheCreation1hTokens: 20,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.True(t, summary.IsClaudeUsageSemantic)
	require.Equal(t, "anthropic", summary.UsageSemantic)
	require.Equal(t, 1488, summary.Quota)
}

func TestCalculateTextQuotaSummaryKeepsKiroCacheBillingUnderBeefAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "claude-opus-4.8",
		PriceData: types.PriceData{
			ModelRatio:         1,
			CompletionRatio:    2,
			CacheRatio:         0.1,
			CacheCreationRatio: 1.25,
			GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}
	usage := &dto.Usage{
		PromptTokens:     12,
		CompletionTokens: 7,
		UsageSemantic:    "anthropic",
		UsageSource:      "kiro",
		Cost:             999.0,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:         30,
			CachedCreationTokens: 5,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.True(t, summary.IsClaudeUsageSemantic)
	require.Equal(t, "anthropic", summary.UsageSemantic)
	require.Equal(t, 12, summary.PromptTokens)
	require.Equal(t, 30, summary.CacheTokens)
	require.Equal(t, 5, summary.CacheCreationTokens)
	// BeefAPI-owned formula: 12 + 30*0.1 + 5*1.25 + 7*2 = 35.25 => 35.
	require.Equal(t, 35, summary.Quota)
}

func TestCalculateTextQuotaSummaryChargesCacheOnlyUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "claude-sonnet-4-6",
		PriceData: types.PriceData{
			ModelRatio:           1,
			CompletionRatio:      1,
			CacheRatio:           0.1,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			GroupRatioInfo:       types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}
	usage := &dto.Usage{
		PromptTokens:     0,
		CompletionTokens: 0,
		UsageSemantic:    "anthropic",
		UsageSource:      "kiro",
		PromptTokensDetails: dto.InputTokenDetails{
			CachedCreationTokens: 100,
		},
		ClaudeCacheCreation5mTokens: 100,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.Equal(t, 100, summary.CacheCreationTokens)
	require.Equal(t, 125, summary.Quota)
}

func TestAttachAdminMetadataToOtherRedactsSensitiveFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)
	common.SetContextKey(ctx, constant.ContextKeyAdminMetadata, map[string]any{
		"kiro": map[string]any{
			"cache_point_count": 2,
			"account_fp":        "abc123",
			"access_token":      "secret-access",
			"refresh_token":     "secret-refresh",
			"profile_arn":       "arn:aws:private",
			"cookie":            "session=secret",
			"nested": map[string]any{
				"context_usage_percentage": 42.5,
				"authorization":            "Bearer secret",
			},
		},
	})
	other := map[string]interface{}{
		"model_ratio": 1.0,
		"admin_info":  map[string]interface{}{"use_channel": []string{"5"}},
	}

	AttachAdminMetadataToOther(ctx, other)

	admin, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok, "admin metadata missing: %+v", other)
	require.Equal(t, []string{"5"}, admin["use_channel"])
	kiro, ok := admin["kiro"].(map[string]any)
	require.True(t, ok, "kiro metadata missing: %+v", admin)
	require.Equal(t, 2, kiro["cache_point_count"])
	require.Equal(t, "abc123", kiro["account_fp"])
	require.NotContains(t, kiro, "access_token")
	require.NotContains(t, kiro, "refresh_token")
	require.NotContains(t, kiro, "profile_arn")
	require.NotContains(t, kiro, "cookie")
	nested := kiro["nested"].(map[string]any)
	require.Equal(t, 42.5, nested["context_usage_percentage"])
	require.NotContains(t, nested, "authorization")
}

func TestCacheWriteTokensTotal(t *testing.T) {
	t.Run("split cache creation", func(t *testing.T) {
		summary := textQuotaSummary{
			CacheCreationTokens:   50,
			CacheCreationTokens5m: 10,
			CacheCreationTokens1h: 20,
		}
		require.Equal(t, 50, cacheWriteTokensTotal(summary))
	})

	t.Run("legacy cache creation", func(t *testing.T) {
		summary := textQuotaSummary{CacheCreationTokens: 50}
		require.Equal(t, 50, cacheWriteTokensTotal(summary))
	})

	t.Run("split cache creation without aggregate remainder", func(t *testing.T) {
		summary := textQuotaSummary{
			CacheCreationTokens5m: 10,
			CacheCreationTokens1h: 20,
		}
		require.Equal(t, 30, cacheWriteTokensTotal(summary))
	})
}

func TestDisplayInputTokensTotalForClaudeUsage(t *testing.T) {
	summary := textQuotaSummary{
		PromptTokens:          5000,
		CacheTokens:           30000,
		CacheCreationTokens5m: 1000,
		IsClaudeUsageSemantic: true,
	}

	require.Equal(t, 36000, displayInputTokensTotal(summary, nil))
}

func TestDisplayInputTokensTotalDoesNotTrustAnthropicInputAlias(t *testing.T) {
	summary := textQuotaSummary{
		PromptTokens:          5000,
		CacheTokens:           30000,
		CacheCreationTokens5m: 1000,
		IsClaudeUsageSemantic: true,
	}
	usage := &dto.Usage{
		InputTokens:      5000,
		UsageSemantic:    "anthropic",
		UsageSource:      "kiro",
		PromptTokens:     5000,
		CompletionTokens: 200,
	}

	require.Equal(t, 36000, displayInputTokensTotal(summary, usage))
}

func TestDisplayInputTokensTotalKeepsLegacyOpenAIUsageAtPromptTokens(t *testing.T) {
	summary := textQuotaSummary{
		PromptTokens: 5000,
	}
	usage := &dto.Usage{
		InputTokens: 9000,
	}

	require.Equal(t, 5000, displayInputTokensTotal(summary, usage))
}

func TestCalculateTextQuotaSummaryHandlesLegacyClaudeDerivedOpenAIUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "claude-3-7-sonnet",
		PriceData: types.PriceData{
			ModelRatio:           1,
			CompletionRatio:      5,
			CacheRatio:           0.1,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 2,
			GroupRatioInfo:       types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     62,
		CompletionTokens: 95,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 3544,
		},
		ClaudeCacheCreation5mTokens: 586,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	// 62 + 3544*0.1 + 586*1.25 + 95*5 = 1624.9 => 1624
	require.Equal(t, 1624, summary.Quota)
	// Billed with prompt tokens exclusive of cache even though the format
	// semantic is "openai"; the persisted semantic must say so.
	require.False(t, summary.IsClaudeUsageSemantic)
	require.True(t, summary.PromptExcludesCache)
}

// Claude usage relayed through the OpenAI Responses format arrives with
// UsageSemantic "openai", prompt tokens that already include cache, and the
// 5m/1h split still attached. Settlement subtracts the cache and bills the
// whole write at the flat ratio; the summary must not report it as exclusive.
func TestCalculateTextQuotaSummaryConvertedClaudeUsageKeepsOpenAISemantic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAIResponses,
		OriginModelName: "claude-sonnet-4.6",
		PriceData: types.PriceData{
			ModelRatio:           1.5,
			CompletionRatio:      5,
			CacheRatio:           0.1,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 2,
			GroupRatioInfo:       types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}
	usage := &dto.Usage{
		PromptTokens:     180,
		CompletionTokens: 40,
		UsageSemantic:    "openai",
		UsageSource:      "anthropic",
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:         30,
			CachedCreationTokens: 50,
		},
		ClaudeCacheCreation5mTokens: 10,
		ClaudeCacheCreation1hTokens: 20,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	require.False(t, summary.IsClaudeUsageSemantic)
	require.False(t, summary.PromptExcludesCache)
	// ((180-30-50) + 30*0.1 + 50*1.25 + 40*5) * 1.5 = (100 + 3 + 62.5 + 200) * 1.5 = 548.25 => 548
	require.Equal(t, 548, summary.Quota)
}

func TestCalculateTextQuotaSummarySeparatesOpenRouterCacheReadFromPromptBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		OriginModelName: "openai/gpt-4.1",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenRouter,
		},
		PriceData: types.PriceData{
			ModelRatio:         1,
			CompletionRatio:    1,
			CacheRatio:         0.1,
			CacheCreationRatio: 1.25,
			GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     2604,
		CompletionTokens: 383,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 2432,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	// OpenRouter OpenAI-format display keeps prompt_tokens as total input,
	// but billing still separates normal input from cache read tokens.
	// quota = (2604 - 2432) + 2432*0.1 + 383 = 798.2 => 798
	require.Equal(t, 2604, summary.PromptTokens)
	require.Equal(t, 798, summary.Quota)
}

func TestCalculateTextQuotaSummarySeparatesOpenRouterCacheCreationFromPromptBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		OriginModelName: "openai/gpt-4.1",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenRouter,
		},
		PriceData: types.PriceData{
			ModelRatio:         1,
			CompletionRatio:    1,
			CacheCreationRatio: 1.25,
			GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     2604,
		CompletionTokens: 383,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedCreationTokens: 100,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	// prompt_tokens is still logged as total input, but cache creation is billed separately.
	// quota = (2604 - 100) + 100*1.25 + 383 = 3012
	require.Equal(t, 2604, summary.PromptTokens)
	require.Equal(t, 3012, summary.Quota)
}

func TestCalculateTextQuotaSummaryKeepsPrePRClaudeOpenRouterBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(w)

	relayInfo := &relaycommon.RelayInfo{
		FinalRequestRelayFormat: types.RelayFormatClaude,
		OriginModelName:         "anthropic/claude-3.7-sonnet",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType: constant.ChannelTypeOpenRouter,
		},
		PriceData: types.PriceData{
			ModelRatio:         1,
			CompletionRatio:    1,
			CacheRatio:         0.1,
			CacheCreationRatio: 1.25,
			GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1},
		},
		StartTime: time.Now(),
	}

	usage := &dto.Usage{
		PromptTokens:     2604,
		CompletionTokens: 383,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 2432,
		},
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	// Pre-PR PostClaudeConsumeQuota behavior for OpenRouter:
	// prompt = 2604 - 2432 = 172
	// quota = 172 + 2432*0.1 + 383 = 798.2 => 798
	require.True(t, summary.IsClaudeUsageSemantic)
	require.Equal(t, 172, summary.PromptTokens)
	require.Equal(t, 798, summary.Quota)
}

func TestCalculateTextQuotaSummarySupportsModernAndPreviewWebSearchTools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	usage := &dto.Usage{}

	summaryForTool := func(toolType string) textQuotaSummary {
		relayInfo := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "gpt-5.5",
			PriceData: types.PriceData{
				ModelRatio:      1,
				CompletionRatio: 1,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
			},
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					toolType: {
						ToolName:          toolType,
						CallCount:         2,
						SearchContextSize: "high",
					},
				},
			},
			StartTime: time.Now(),
		}
		return calculateTextQuotaSummary(context, relayInfo, usage)
	}

	modern := summaryForTool(dto.BuildInToolWebSearch)
	preview := summaryForTool(dto.BuildInToolWebSearchPreview)

	require.Equal(t, 2, modern.WebSearchCallCount)
	require.Equal(t, preview.WebSearchCallCount, modern.WebSearchCallCount)
	require.Equal(t, preview.WebSearchPrice, modern.WebSearchPrice)
	require.Equal(t, preview.Quota, modern.Quota)
	require.Positive(t, modern.Quota)
}


func TestMidjourneyFourImagesSettleExactlyOneBatch(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: "midjourney-v8.2", StartTime: time.Now(),
		PriceData: types.PriceData{
			UsePrice: true, ModelPrice: 0.405, QuotaToPreConsume: 810_000,
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
		},
	}
	info.PriceData.AddOtherRatio("n", 4)
	info.PriceData.AddOtherRatio("n", 4)
	summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{PromptTokens: 1, TotalTokens: 1})
	require.Equal(t, 810_000, summary.Quota, "four images cost CNY 1.62, independent of the reserved quota")
}

func TestVODMusicFixedPriceIgnoresSongLength(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	for _, tc := range []struct {
		model string
		price float64
		quota int
	}{
		{"minimax-music-v2.6", 1.9, 950000},
		{"mureka-music-v8", 0.66, 330000},
		{"mureka-music-v9", 0.66, 330000},
	} {
		for _, tokens := range []int{1, 100000} {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{OriginModelName: tc.model, StartTime: time.Now(), PriceData: types.PriceData{UsePrice: true, ModelPrice: tc.price, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
			summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{PromptTokens: tokens, TotalTokens: tokens})
			require.Equal(t, tc.quota, summary.Quota, tc.model)
		}
	}
}

func TestCalculateTextQuotaSummaryEnterpriseCNYBuiltInToolPricing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousQuotaPerUnit := common.QuotaPerUnit
	previousFX := operation_setting.USDExchangeRate
	common.QuotaPerUnit = 500000
	operation_setting.USDExchangeRate = 7.3
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
		operation_setting.USDExchangeRate = previousFX
	})

	t.Run("responses web_search bills 10x BytePlus USD converted to CNY on enterprise wallet", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "deepseek-v4.1-flash",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      0,
				CompletionRatio: 0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1},
			},
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					dto.BuildInToolWebSearch: {
						ToolName:          dto.BuildInToolWebSearch,
						CallCount:         2,
						SearchContextSize: "medium",
					},
				},
			},
			StartTime: time.Now(),
		}
		summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{})
		require.Equal(t, 2, summary.WebSearchCallCount)
		require.InDelta(t, 438.0, summary.WebSearchPrice, 1e-9)
		// 2 * ($60 / 1000) * 7.3 * 500000 = 438,000 quota (¥0.876 CNY), matching WebSearchPriceHelper 1:1.
		require.Equal(t, 438000, summary.Quota)

		// Non-enterprise wallet keeps legacy USD pricing ($25/1000 for non-gpt-5/o3/o4).
		nonEntInfo := *info
		nonEntInfo.WalletMarket = ""
		nonEntSummary := calculateTextQuotaSummary(ctx, &nonEntInfo, &dto.Usage{})
		require.InDelta(t, operation_setting.WebSearchPriceHigh, nonEntSummary.WebSearchPrice, 1e-9)
		require.Equal(t, 25000, nonEntSummary.Quota)
	})

	t.Run("search-preview model bills enterprise CNY web_search rate", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: "gpt-4o-search-preview",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData:       types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			StartTime:       time.Now(),
		}
		summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{})
		require.Equal(t, 1, summary.WebSearchCallCount)
		require.InDelta(t, 438.0, summary.WebSearchPrice, 1e-9)
		require.Equal(t, 219000, summary.Quota)
	})

	t.Run("claude web_search, file_search, and image_generation_call convert USD to CNY on enterprise wallet", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("claude_web_search_requests", 1)
		ctx.Set("image_generation_call", true)
		ctx.Set("image_generation_call_quality", "high")
		ctx.Set("image_generation_call_size", "1024x1024")
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "claude-sonnet-4-6",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData:       types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					dto.BuildInToolFileSearch: {
						ToolName:  dto.BuildInToolFileSearch,
						CallCount: 2,
					},
				},
			},
			StartTime: time.Now(),
		}
		summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{})
		require.InDelta(t, operation_setting.ClaudeWebSearchPrice*7.3, summary.ClaudeWebSearchPrice, 1e-9)
		require.InDelta(t, operation_setting.FileSearchPrice*7.3, summary.FileSearchPrice, 1e-9)
		require.InDelta(t, operation_setting.GPTImage1High1024x1024*7.3, summary.ImageGenerationCallPrice, 1e-9)
		// Claude web_search: 10*7.3/1000*500000 = 36,500
		// File search (2 calls): 2.5*7.3*2/1000*500000 = 18,250
		// Image generation call: 0.167*7.3*500000 = 609,550
		// Total = 664,300
		require.Equal(t, 664300, summary.Quota)
	})

	t.Run("enterprise built-in tools ignore fallback GroupRatio=2.5 and match WebSearchPriceHelper 1:1", func(t *testing.T) {
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
		require.False(t, ratio_setting.EnterpriseCNYPricebookEnabled())

		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "deepseek-v4.1-flash",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      0,
				CompletionRatio: 0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 2.5},
			},
			ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{
				BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
					dto.BuildInToolWebSearch: {
						ToolName:          dto.BuildInToolWebSearch,
						CallCount:         1,
						SearchContextSize: "medium",
					},
				},
			},
			StartTime: time.Now(),
		}
		summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{})
		require.Equal(t, 2.5, summary.GroupRatio)
		require.Equal(t, 1.0, summary.BuiltInToolGroupRatio)
		require.InDelta(t, 438.0, summary.WebSearchPrice, 1e-9)
		// 1 call * ($60/1000) * 7.3 * 500000 = 219,000 quota (NOT multiplied by GroupRatio 2.5).
		require.Equal(t, 219000, summary.Quota)
	})

	t.Run("gemini input audio bills enterprise CNY rate with BuiltInToolGroupRatio=1", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "gemini-2.5-flash",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      0,
				CompletionRatio: 0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 2.5},
			},
			StartTime: time.Now(),
		}
		usage := &dto.Usage{
			PromptTokens: 100000,
			PromptTokensDetails: dto.InputTokenDetails{
				AudioTokens: 100000,
			},
		}
		summary := calculateTextQuotaSummary(ctx, info, usage)
		require.Equal(t, 1.0, summary.BuiltInToolGroupRatio)
		require.InDelta(t, operation_setting.Gemini25FlashProductionInputAudioPrice*7.3, summary.AudioInputPrice, 1e-9)
		// 100,000 / 1,000,000 * ($1.00 * 7.3) * 1 * 500,000 = 365,000 quota (¥0.73).
		require.Equal(t, 365000, summary.Quota)
	})

	t.Run("responses audio_tokens bill at AudioRatio when configured in CNY pricebook", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		// coze-2-2-turbo-261215: input ¥3/M (ratio=1.5), audio input ¥45/M (AudioRatio=15),
		// cache read ¥0.15/M (CacheRatio=0.05), output ¥15/M (CompletionRatio=5).
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "coze-2-2-turbo-261215",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      1.5,
				CompletionRatio: 5.0,
				CacheRatio:      0.05,
				ImageRatio:      1.0,
				AudioRatio:      15.0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1.0},
			},
			StartTime: time.Now(),
		}
		usage := &dto.Usage{
			PromptTokens:     3700,
			CompletionTokens: 231,
			TotalTokens:      3931,
			PromptTokensDetails: dto.InputTokenDetails{
				AudioTokens: 48,
			},
		}
		summary := calculateTextQuotaSummary(ctx, info, usage)
		// ((3700 - 48) + 48*15 + 231*5) * 1.5 = (3652 + 720 + 1155) * 1.5 = 8290.5 -> 8291 quota (¥0.016582).
		require.Equal(t, 8291, summary.Quota)
		require.Equal(t, 48, summary.BillableAudioTokens)
		require.InDelta(t, 45.0, summary.AudioInputPrice, 1e-9)
		require.True(t, summary.AudioInputSeparateByRatio)
		// Receipt line reconciliation (matches console usage-receipt-lines.js):
		// baseInput = 3652 * 3/1e6 + audio = 48 * 45/1e6 + output = 231 * 15/1e6 = ¥0.016581 -> 8290.5 quota.
		receiptQuota := (float64(usage.PromptTokens-summary.BillableAudioTokens)*(info.PriceData.ModelRatio*2)/1e6 +
			float64(summary.BillableAudioTokens)*summary.AudioInputPrice/1e6 +
			float64(usage.CompletionTokens)*(info.PriceData.ModelRatio*2*info.PriceData.CompletionRatio)/1e6) * 500000
		require.InDelta(t, float64(summary.Quota), receiptQuota, 1.0)
	})

	t.Run("audio_tokens clamp to remaining non-cached baseTokens without negative prompt quota", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "coze-2-2-turbo-261215",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      1.5,
				CompletionRatio: 5.0,
				CacheRatio:      0.05,
				ImageRatio:      1.0,
				AudioRatio:      15.0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1.0},
			},
			StartTime: time.Now(),
		}
		usage := &dto.Usage{
			PromptTokens:     100,
			CompletionTokens: 10,
			TotalTokens:      110,
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens: 80,
				AudioTokens:  50,
			},
		}
		summary := calculateTextQuotaSummary(ctx, info, usage)
		// Non-cached baseTokens = 20, clamped billableAudio = 20 -> (0 + 80*0.05 + 20*15 + 10*5) * 1.5 = 354 * 1.5 = 531.
		require.Equal(t, 531, summary.Quota)
		require.Equal(t, 20, summary.BillableAudioTokens)
	})

	t.Run("negative audio_tokens are ignored and gemini cached+audio clamps safely", func(t *testing.T) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAIResponses,
			OriginModelName: "coze-2-2-turbo-261215",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      1.5,
				CompletionRatio: 5.0,
				AudioRatio:      15.0,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1.0},
			},
			StartTime: time.Now(),
		}
		negSummary := calculateTextQuotaSummary(ctx, info, &dto.Usage{
			PromptTokens: 100,
			PromptTokensDetails: dto.InputTokenDetails{
				AudioTokens: -50,
			},
		})
		require.Equal(t, 150, negSummary.Quota)
		require.Equal(t, 0, negSummary.BillableAudioTokens)

		gemInfo := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatGemini,
			OriginModelName: "gemini-2.5-flash",
			WalletMarket:    model.WalletMarketEnterprise,
			PriceData: types.PriceData{
				ModelRatio:      0.5,
				CompletionRatio: 1.0,
				CacheRatio:      0.25,
				GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1.0},
			},
			StartTime: time.Now(),
		}
		gemSummary := calculateTextQuotaSummary(ctx, gemInfo, &dto.Usage{
			PromptTokens: 100,
			PromptTokensDetails: dto.InputTokenDetails{
				CachedTokens: 80,
				AudioTokens:  50,
			},
		})
		require.Equal(t, 20, gemSummary.BillableAudioTokens)
		require.Greater(t, gemSummary.Quota, 0)
	})
}

func TestCalculateTextQuotaSummaryHonorsCacheWriteTokensAlias(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatOpenAI,
		OriginModelName: "kimi-k3.2-flash",
		WalletMarket:    model.WalletMarketEnterprise,
		PriceData: types.PriceData{
			ModelRatio:         1.0,
			CompletionRatio:    4.0,
			CacheRatio:         0.02,
			CacheCreationRatio: 1.0,
			GroupRatioInfo:     types.GroupRatioInfo{GroupRatio: 1.0},
		},
		StartTime: time.Now(),
	}
	// Volcengine Ark Chat Completions reports cache writes under
	// prompt_tokens_details.cache_write_tokens while prompt_tokens is inclusive.
	summary := calculateTextQuotaSummary(ctx, info, &dto.Usage{
		PromptTokens:     8110,
		CompletionTokens: 20,
		PromptTokensDetails: dto.InputTokenDetails{
			CacheWriteTokens: 7936,
		},
	})
	require.Equal(t, 7936, summary.CacheCreationTokens)
	// base = 8110 - 7936 = 174; cache_write = 7936 * 1.0; completion = 20 * 4.0 = 80 -> total = 8190
	require.Equal(t, 8190, summary.Quota)

	// When a model does not configure a separate cache-write rate (CacheCreationRatio == 0),
	// inclusive cache_write_tokens must remain billed at the standard 1.0x input rate rather
	// than being subtracted from baseTokens and charged 0.
	zeroRateInfo := *info
	zeroRateInfo.PriceData.CacheCreationRatio = 0
	zeroRateSummary := calculateTextQuotaSummary(ctx, &zeroRateInfo, &dto.Usage{
		PromptTokens:     8110,
		CompletionTokens: 20,
		PromptTokensDetails: dto.InputTokenDetails{
			CacheWriteTokens: 7936,
		},
	})
	require.Equal(t, 7936, zeroRateSummary.CacheCreationTokens)
	require.Equal(t, 1.0, zeroRateSummary.CacheCreationRatio)
	require.Equal(t, 8190, zeroRateSummary.Quota)
}
