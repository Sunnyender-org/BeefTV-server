package service

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGenerateTextOtherInfoIncludesWorkBuddyRequestedModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	common.SetContextKey(c, constant.ContextKeyWorkBuddyRequestedModel, "wb-10003-gpt-5-6-sol")
	now := time.Now()
	info := &relaycommon.RelayInfo{StartTime: now, FirstResponseTime: now, ChannelMeta: &relaycommon.ChannelMeta{}}

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)

	require.Equal(t, "wb-10003-gpt-5-6-sol", other["requested_model"])
}

func TestGenerateTextOtherInfoIncludesResponsesStreamEvidenceAndRetryDiagnostics(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = httptestNewRequest("POST", "/v1/responses")
	evidence := &ResponsesStreamEvidence{
		DataFrames:          3,
		ContentDeltaFrames:  1,
		ContentChars:        2,
		HasContentPartAdded: true,
		HasContentPartDone:  true,
		HasCompleted:        false,
		UsageSeen:           false,
		TerminalStatus:      ResponsesStreamTerminalUpstreamError,
		UpstreamErrorEvent:  "response.failed",
		UpstreamStatusCode:  http.StatusOK,
		UpstreamErrorType:   string(types.ErrorTypeOpenAIError),
		UpstreamErrorCode:   "server_error",
	}
	AttachResponsesStreamEvidence(c, evidence)
	lastErr := types.WithOpenAIError(types.OpenAIError{
		Message: "raw upstream message with hidden customer prompt and Bearer sk-secret-value",
		Type:    "server_error",
		Code:    "server_error",
	}, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	now := time.Now()
	info := &relaycommon.RelayInfo{
		IsStream:          true,
		StartTime:         now,
		FirstResponseTime: now,
		RetryIndex:        2,
		LastError:         lastErr,
		ChannelMeta:       &relaycommon.ChannelMeta{},
	}

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)

	streamEvidence, ok := other["responses_stream_evidence"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, 3, streamEvidence["sse_data_frames"])
	require.Equal(t, 1, streamEvidence["content_delta_frames"])
	require.Equal(t, 2, streamEvidence["content_chars"])
	require.Equal(t, ResponsesStreamTerminalUpstreamError, streamEvidence["terminal_status"])
	require.Equal(t, "response.failed", streamEvidence["upstream_error_event"])
	require.Equal(t, "server_error", streamEvidence["upstream_error_code"])

	retryDiagnostics, ok := other["retry_diagnostics"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "last_relay_error", retryDiagnostics["primary_cause"])
	require.Equal(t, http.StatusInternalServerError, retryDiagnostics["primary_status_code"])
	require.Equal(t, "server_error", retryDiagnostics["primary_error_code"])
	require.Equal(t, string(types.ErrorTypeOpenAIError), retryDiagnostics["primary_error_type"])
	require.Equal(t, true, retryDiagnostics["primary_skip_retry"])
	require.Equal(t, 2, retryDiagnostics["retry_index"])

	encoded, err := common.Marshal(other)
	require.NoError(t, err)
	output := string(encoded)
	require.NotContains(t, output, "hidden customer prompt")
	require.NotContains(t, output, "sk-secret-value")
	require.NotContains(t, output, "Bearer")
}

func TestGenerateTextOtherInfoIncludesRedactedCodexResponsesWebSocketFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = httptestNewRequest("GET", "/v1/responses")
	AttachCodexResponsesWebSocketLogFields(c, map[string]interface{}{
		"downstream_websocket":          true,
		"upstream_transport":            "ws_preferred",
		"codex_transport":               "ws_downstream_ws_upstream",
		"ws_mode":                       "canary",
		"request_body_bytes":            512,
		"ws_frame_bytes_bucket":         "0-1mb",
		"has_previous_response_id":      true,
		"previous_response_id_present":  true,
		"execution_session_id_present":  true,
		"upstream_session_close_status": "closed",
		"ignored_nil":                   nil,
		"Authorization":                 "Bearer sk-secret-value",
		"prompt":                        "hidden customer prompt",
	})
	AttachCodexResponsesWebSocketLogFields(c, map[string]interface{}{
		"billing_usage_seen": true,
	})
	now := time.Now()
	info := &relaycommon.RelayInfo{
		IsStream:          true,
		StartTime:         now,
		FirstResponseTime: now,
		ChannelMeta:       &relaycommon.ChannelMeta{},
	}

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)

	wsFields, ok := other["codex_responses_websocket"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, true, wsFields["downstream_websocket"])
	require.Equal(t, "ws_preferred", wsFields["upstream_transport"])
	require.Equal(t, "ws_downstream_ws_upstream", wsFields["codex_transport"])
	require.Equal(t, "canary", wsFields["ws_mode"])
	require.Equal(t, 512, wsFields["request_body_bytes"])
	require.Equal(t, "0-1mb", wsFields["ws_frame_bytes_bucket"])
	require.Equal(t, true, wsFields["has_previous_response_id"])
	require.Equal(t, true, wsFields["previous_response_id_present"])
	require.Equal(t, true, wsFields["execution_session_id_present"])
	require.Equal(t, true, wsFields["billing_usage_seen"])
	require.Equal(t, "closed", wsFields["upstream_session_close_status"])
	require.NotContains(t, wsFields, "ignored_nil")

	encoded, err := common.Marshal(other)
	require.NoError(t, err)
	output := string(encoded)
	require.NotContains(t, output, "resp_")
	require.NotContains(t, output, "sk-")
	require.NotContains(t, output, "Authorization")
	require.NotContains(t, output, "hidden customer prompt")
}

func TestAppendRetryDiagnosticsAddsRedactedPrimaryCause(t *testing.T) {
	lastErr := types.WithOpenAIError(types.OpenAIError{
		Message: "raw upstream message with hidden customer prompt and Bearer sk-secret-value",
		Type:    "server_error",
		Code:    "server_error",
	}, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	info := &relaycommon.RelayInfo{
		RetryIndex: 3,
		LastError:  lastErr,
	}
	other := map[string]interface{}{}

	AppendRetryDiagnostics(info, other)

	retryDiagnostics, ok := other["retry_diagnostics"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "last_relay_error", retryDiagnostics["primary_cause"])
	require.Equal(t, http.StatusInternalServerError, retryDiagnostics["primary_status_code"])
	require.Equal(t, "server_error", retryDiagnostics["primary_error_code"])
	require.Equal(t, string(types.ErrorTypeOpenAIError), retryDiagnostics["primary_error_type"])
	require.Equal(t, true, retryDiagnostics["primary_skip_retry"])
	require.Equal(t, 3, retryDiagnostics["retry_index"])

	encoded, err := common.Marshal(other)
	require.NoError(t, err)
	output := string(encoded)
	require.NotContains(t, output, "hidden customer prompt")
	require.NotContains(t, output, "sk-secret-value")
	require.NotContains(t, output, "Bearer")
}

func TestGenerateTextOtherInfoIncludesBillingAttribution(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name                 string
		info                 *relaycommon.RelayInfo
		wantSource           string
		wantSubscriptionUsed int64
		wantWalletDeducted   int64
	}{
		{
			name: "wallet",
			info: &relaycommon.RelayInfo{
				StartTime:             now,
				FirstResponseTime:     now,
				BillingSource:         BillingSourceWallet,
				FinalPreConsumedQuota: 100,
				WalletPreConsumed:     100,
				WalletPostDelta:       20,
				ChannelMeta:           &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceWallet,
			wantSubscriptionUsed: 0,
			wantWalletDeducted:   120,
		},
		{
			name: "synchronous wallet preconsume",
			info: &relaycommon.RelayInfo{
				StartTime:             now,
				FirstResponseTime:     now,
				BillingSource:         BillingSourceWallet,
				FinalPreConsumedQuota: 100,
				WalletPreConsumed:     100,
				ChannelMeta:           &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceWallet,
			wantSubscriptionUsed: 0,
			wantWalletDeducted:   100,
		},
		{
			name: "cursor calibrated wallet",
			info: &relaycommon.RelayInfo{
				StartTime:                               now,
				FirstResponseTime:                       now,
				BillingSource:                           BillingSourceWallet,
				FinalPreConsumedQuota:                   5400,
				CursorPreConsumeEstimateVersion:         "cursor-expected-v6-high-cost-floor-20260823",
				CursorPreConsumeBaseQuota:               1000,
				CursorPreConsumeEstimatedQuota:          5400,
				CursorPreConsumeMultiplier:              5.4,
				CursorPreConsumeMinimumEquivalentTokens: 12000,
				ChannelMeta:                             &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceWallet,
			wantSubscriptionUsed: 0,
			wantWalletDeducted:   5400,
		},
		{
			name: "subscription",
			info: &relaycommon.RelayInfo{
				StartTime:                             now,
				FirstResponseTime:                     now,
				BillingSource:                         BillingSourceSubscription,
				SubscriptionId:                        11,
				SubscriptionPreConsumed:               100,
				SubscriptionPostDelta:                 20,
				SubscriptionAmountTotal:               500,
				SubscriptionAmountUsedAfterPreConsume: 200,
				ChannelMeta:                           &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceSubscription,
			wantSubscriptionUsed: 120,
			wantWalletDeducted:   0,
		},
		{
			name: "composite",
			info: &relaycommon.RelayInfo{
				StartTime:                             now,
				FirstResponseTime:                     now,
				BillingSource:                         BillingSourceComposite,
				SubscriptionId:                        12,
				SubscriptionPreConsumed:               80,
				SubscriptionPostDelta:                 10,
				WalletPreConsumed:                     40,
				WalletPostDelta:                       5,
				SubscriptionAmountTotal:               500,
				SubscriptionAmountUsedAfterPreConsume: 160,
				ChannelMeta:                           &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceComposite,
			wantSubscriptionUsed: 90,
			wantWalletDeducted:   45,
		},
		{
			name: "default wallet with refund delta",
			info: &relaycommon.RelayInfo{
				StartTime:             now,
				FirstResponseTime:     now,
				FinalPreConsumedQuota: 100,
				WalletPostDelta:       -40,
				ChannelMeta:           &relaycommon.ChannelMeta{},
			},
			wantSource:           BillingSourceWallet,
			wantSubscriptionUsed: 0,
			wantWalletDeducted:   60,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			c, _ := gin.CreateTestContext(nil)
			c.Request = httptestNewRequest("POST", "/v1/chat/completions")

			other := GenerateTextOtherInfo(c, tt.info, 1, 1, 1, 0, 0, 0, 1)

			require.Equal(t, tt.wantSource, other["billing_source"])
			require.Equal(t, true, other["billing_observed"])
			require.Equal(t, tt.wantSubscriptionUsed, numericLogValue(other["subscription_consumed"]))
			require.Equal(t, tt.wantWalletDeducted, numericLogValue(other["wallet_quota_deducted"]))
			if tt.name == "cursor calibrated wallet" {
				require.Equal(t, "cursor-expected-v6-high-cost-floor-20260823", other["cursor_preconsume_estimate_version"])
				require.Equal(t, 1000, other["cursor_preconsume_base_quota"])
				require.Equal(t, 5400, other["cursor_preconsume_estimated_quota"])
				require.Equal(t, 5.4, other["cursor_preconsume_multiplier"])
				require.Equal(t, 12000, other["cursor_preconsume_minimum_equivalent_tokens"])
			}
		})
	}
}

func TestGenerateTextOtherInfoIncludesPooledSubscriptionBreakdown(t *testing.T) {
	now := time.Now()
	info := &relaycommon.RelayInfo{
		StartTime:               now,
		FirstResponseTime:       now,
		BillingSource:           BillingSourceSubscription,
		SubscriptionPreConsumed: 158,
		SubscriptionAllocations: []relaycommon.BillingSubscriptionAllocation{
			{SubscriptionId: 101, PeriodEpoch: 3, PreConsumed: 140, SettledAmount: 140},
			{SubscriptionId: 102, PeriodEpoch: 1, PreConsumed: 18, SettledAmount: 18},
		},
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = httptestNewRequest("POST", "/v1/chat/completions")

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)

	require.EqualValues(t, 158, numericLogValue(other["subscription_consumed"]))
	require.NotContains(t, other, "subscription_id")
	breakdown, ok := other["subscription_allocations"].([]map[string]interface{})
	require.True(t, ok)
	require.Len(t, breakdown, 2)
	require.Equal(t, 101, breakdown[0]["subscription_id"])
	require.EqualValues(t, 140, numericLogValue(breakdown[0]["settled_amount"]))
	require.Equal(t, 102, breakdown[1]["subscription_id"])
	require.EqualValues(t, 18, numericLogValue(breakdown[1]["settled_amount"]))
}

func TestGenerateTextOtherInfoIncludesKnownBillingShortfall(t *testing.T) {
	now := time.Now()
	info := &relaycommon.RelayInfo{
		StartTime: now, FirstResponseTime: now,
		BillingSource:           BillingSourceComposite,
		SubscriptionPreConsumed: 40, WalletPreConsumed: 20,
		SubscriptionPostDelta: 0, WalletPostDelta: 10,
		BillingShortfallQuota: 70,
		ChannelMeta:           &relaycommon.ChannelMeta{},
	}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	c.Request = httptestNewRequest("POST", "/v1/messages")

	other := GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)

	require.EqualValues(t, 70, numericLogValue(other["billing_shortfall_quota"]))
	require.EqualValues(t, 30, numericLogValue(other["wallet_quota_deducted"]))
}

func numericLogValue(value interface{}) int64 {
	switch typed := value.(type) {
	case int:
		return int64(typed)
	case int64:
		return typed
	case float64:
		return int64(typed)
	default:
		return 0
	}
}

func TestResponsesStreamEvidenceFinalizesClientDisconnected(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonClientGone, http.ErrAbortHandler)
	evidence := &ResponsesStreamEvidence{DataFrames: 1}

	evidence.Finalize(status)

	require.Equal(t, ResponsesStreamTerminalClientDisconnected, evidence.TerminalStatus)
}

func TestAppendStreamStatusLabelsCleanClientDisconnect(t *testing.T) {
	clientGone := relaycommon.NewStreamStatus()
	clientGone.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)
	other := map[string]interface{}{}

	appendStreamStatus(&relaycommon.RelayInfo{IsStream: true, StreamStatus: clientGone}, other)

	streamInfo, ok := other["stream_status"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "client_gone", streamInfo["status"])
	require.Equal(t, "client_gone", streamInfo["end_reason"])

	clientGone.RecordError("malformed upstream frame")
	other = map[string]interface{}{}
	appendStreamStatus(&relaycommon.RelayInfo{IsStream: true, StreamStatus: clientGone}, other)
	streamInfo = other["stream_status"].(map[string]interface{})
	require.Equal(t, "error", streamInfo["status"])
}

func httptestNewRequest(method string, target string) *http.Request {
	req, err := http.NewRequest(method, target, strings.NewReader(""))
	if err != nil {
		panic(err)
	}
	return req
}
