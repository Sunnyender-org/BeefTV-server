package controller

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAnalyticsCaptureTimeOrderAndIdentityDrift(t *testing.T) {
	now, sequence, oldUser := time.Now().UnixMilli(), int64(12), 7
	ctx := model.AnalyticsRequestContext{UserID: 9, Market: "global"}
	event, ok := analyticsEventFromRequest(analyticsEventRequest{
		EventType: "click", OccurredAtMS: &now, Sequence: &sequence, ObservedUserID: &oldUser,
		Metadata: map[string]any{"terminal": true, "result": "success", "server_verified": true},
	}, ctx)
	require.True(t, ok)
	require.Zero(t, event.UserID, "stale queued events must never inherit another user")
	require.Equal(t, now, event.OccurredAtMS)
	require.Equal(t, sequence, event.Sequence)
	require.NotContains(t, event.MetadataText, "terminal")
	require.NotContains(t, event.MetadataText, "server_verified")
	oldUser = 9
	event, ok = analyticsEventFromRequest(analyticsEventRequest{EventType: "click", ObservedUserID: &oldUser}, ctx)
	require.True(t, ok)
	require.Equal(t, 9, event.UserID)
}

func TestAnalyticsRejectsInvalidCaptureAndReservedFactIDs(t *testing.T) {
	future, negative := time.Now().Add(time.Hour).UnixMilli(), int64(-1)
	for _, req := range []analyticsEventRequest{
		{EventType: "click", OccurredAtMS: &future},
		{EventType: "click", Sequence: &negative},
		{EventType: "click", EventID: "model_success:forged"},
		{EventType: "model_success"},
		{EventType: "api_key_created"},
		{EventType: "checkout_created"},
	} {
		_, ok := analyticsEventFromRequest(req, model.AnalyticsRequestContext{})
		require.False(t, ok)
	}
}

func TestRelayAnalyticsRequiresActualTerminalSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, data                       string
		pending, incomplete, streamError bool
		want                             int64
	}{
		{"completed", `{"choices":[{"finish_reason":"stop","message":{"content":"answer"}}]}`, false, false, false, 1},
		{"tool-boundary", `{"choices":[{"finish_reason":"tool_calls"}]}`, false, false, false, 0},
		{"empty-completion", `{"choices":[{"finish_reason":"stop"}],"usage":{"completion_tokens":0}}`, false, false, false, 0},
		{"bare-eof", `{"choices":[{"delta":{"content":"partial"}}]}`, false, false, false, 0},
		{"incomplete", `{"type":"response.incomplete"}`, false, false, false, 0},
		{"failed", `{"type":"response.failed"}`, false, false, false, 0},
		{"provisional", `{"choices":[{"finish_reason":"stop","message":{"content":"answer"}}]}`, true, false, false, 0},
		{"floor", `{"choices":[{"finish_reason":"stop","message":{"content":"answer"}}]}`, false, true, false, 0},
		{"stream-error", `{"choices":[{"finish_reason":"stop","message":{"content":"answer"}}]}`, false, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAnalyticsIngestionTestDB(t, true)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Set(common.RequestIdKey, "test-request")
			c.Set("market", "global")
			c.Set("cursor_agent_v1_usage_pending", tc.pending)
			c.Set("analytics_usage_incomplete", tc.incomplete)
			helper.ObserveAnalyticsTerminal(c, tc.data)
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
			if tc.streamError {
				status.RecordError("upstream interrupted")
			}
			info := &relaycommon.RelayInfo{UserId: 7, RelayMode: relayconstant.RelayModeChatCompletions, IsStream: true, StreamStatus: status}
			recordRelayAnalyticsSuccess(c, info)
			recordRelayAnalyticsSuccess(c, info)
			var count int64
			require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Count(&count).Error)
			require.Equal(t, tc.want, count)
		})
	}
}

func TestRelayAnalyticsReceiptMustExistAndBeFinal(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	require.NoError(t, model.DB.AutoMigrate(&model.UsageBillingReceipt{}))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("market", "global")
	info := &relaycommon.RelayInfo{UserId: 7, RelayMode: relayconstant.RelayModeEmbeddings, UsageReceiptProvider: "provider", UsageReceiptId: "run-one"}
	recordRelayAnalyticsSuccess(c, info)
	receipt := model.UsageBillingReceipt{Provider: "provider", ReceiptId: "run-one", UserId: 7, State: model.UsageBillingReceiptStateProvisional}
	require.NoError(t, model.DB.Create(&receipt).Error)
	recordRelayAnalyticsSuccess(c, info)
	var count int64
	require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, model.DB.Model(&receipt).Update("state", model.UsageBillingReceiptStateFinal).Error)
	recordRelayAnalyticsSuccess(c, info)
	recordRelayAnalyticsSuccess(c, info)
	require.NoError(t, model.DB.Model(&model.AnalyticsEvent{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAPIKeyAnalyticsRecordsSuccessWithoutBlockingCreation(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 42, Username: "analytics-key-user", Group: "global", Status: common.UserStatusEnabled}).Error)
	create := func() {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("POST", "https://global.beefapi.com/api/token/", strings.NewReader(`{"name":"journey-test","unlimited_quota":true}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 42)
		AddToken(c)
		require.Equal(t, 200, recorder.Code)
		require.Contains(t, recorder.Body.String(), `"success":true`)
	}
	create()
	var event model.AnalyticsEvent
	require.NoError(t, model.DB.Where("event_type = ?", model.AnalyticsEventAPIKeyCreated).First(&event).Error)
	require.Equal(t, 42, event.UserID)
	require.Equal(t, "global", event.Market)
	require.Empty(t, event.OrderID)
	require.NotContains(t, event.MetadataText, "sk-")
	require.NoError(t, model.DB.Migrator().DropTable(&model.AnalyticsEvent{}))
	create()
	var count int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", 42).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestClientActionFailureRemainsUnverifiedObservation(t *testing.T) {
	event, ok := analyticsEventFromRequest(analyticsEventRequest{
		EventType: model.AnalyticsEventActionFailure, EventKey: "login_start",
		Metadata: map[string]any{"observation": "client", "terminal": true, "server_verified": true, "result": "success"},
	}, model.AnalyticsRequestContext{Market: "global"})
	require.True(t, ok)
	require.Equal(t, model.AnalyticsEventActionFailure, event.EventType)
	require.Contains(t, event.MetadataText, `"observation":"client"`)
	require.NotContains(t, event.MetadataText, "server_verified")
	require.NotContains(t, event.MetadataText, "terminal")
	require.NotContains(t, event.MetadataText, "success")
}
