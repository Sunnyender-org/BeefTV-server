package relay_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestRelayKitGatewayClaudeChatSearchBilling(t *testing.T) {
	requests, responses, streams := relayKitFixtures(t, "requests.json"), relayKitFixtures(t, "responses.json"), relayKitFixtures(t, "streams.json")
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream_%t", stream), func(t *testing.T) {
			raw, path := responses["claude"], "usage.server_tool_use.web_search_requests"
			if stream {
				raw, path = streams["claude"], "0.message.usage.server_tool_use.web_search_requests"
			}
			raw, err := sjson.SetBytes(raw, path, 2)
			require.NoError(t, err)
			f := relayKitNewGateway(t, "claude", stream, http.StatusOK, raw)
			r := f.request(t, "openai", stream, requests["openai"])
			require.Equal(t, http.StatusOK, r.Code, r.Body.String())
			want := 49
			if !stream {
				// Existing Claude Chat JSON policy: $10 / 1000 searches, two
				// observed calls. Keep the pre-existing stream policy unchanged.
				want += int(0.02 * common.QuotaPerUnit)
			}
			f.assertBilling(t, want, stream)
			var log model.Log
			require.NoError(t, f.db.Where("user_id = ? AND type = ?", f.token.UserId, model.LogTypeConsume).First(&log).Error)
			if stream {
				require.False(t, gjson.Get(log.Other, "web_search_call_count").Exists(), log.Other)
			} else {
				require.EqualValues(t, 2, gjson.Get(log.Other, "web_search_call_count").Int(), log.Other)
			}
		})
	}
}

func TestRelayKitGatewayGeminiRejectionPreservesUsage(t *testing.T) {
	requests := relayKitFixtures(t, "requests.json")
	for _, tc := range []struct {
		name, raw, code string
		status          int
	}{
		{"blocked", `{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":15,"totalTokenCount":15}}`, "prompt_blocked", http.StatusBadRequest},
		{"empty", `{"candidates":[],"usageMetadata":{"promptTokenCount":15,"totalTokenCount":15}}`, "upstream_error", http.StatusInternalServerError},
	} {
		for _, client := range []string{"openai", "claude", "openai_responses"} {
			t.Run(tc.name+"/"+client, func(t *testing.T) {
				f := relayKitNewGateway(t, "gemini", false, http.StatusOK, []byte(tc.raw))
				r := f.request(t, client, false, requests[client])
				require.Equal(t, tc.status, r.Code, r.Body.String())
				require.True(t, gjson.GetBytes(r.Body.Bytes(), "error").IsObject(), r.Body.String())
				if client != "claude" {
					require.Equal(t, tc.code, gjson.GetBytes(r.Body.Bytes(), "error.code").String(), r.Body.String())
				}
				// The old Gemini handler presents an error but returns observed
				// usage for settlement. Do not turn this fix into a new refund.
				var user model.User
				var token model.Token
				require.Eventually(t, func() bool {
					return f.db.First(&user, f.token.UserId).Error == nil && f.db.First(&token, f.token.Id).Error == nil && user.Quota == relayKitInitialQuota-15 && token.RemainQuota == relayKitInitialQuota-15
				}, time.Second, 10*time.Millisecond)
				require.Equal(t, 15, user.UsedQuota)
				require.Equal(t, 15, token.UsedQuota)
				var channel model.Channel
				require.NoError(t, f.db.First(&channel, f.channel.Id).Error)
				require.EqualValues(t, 15, channel.UsedQuota)
				var logs []model.Log
				require.NoError(t, f.db.Where("user_id = ? AND type = ?", f.token.UserId, model.LogTypeConsume).Find(&logs).Error)
				require.Len(t, logs, 1)
				require.Equal(t, 15, logs[0].Quota)
				require.Equal(t, 15, logs[0].PromptTokens)
				require.Zero(t, logs[0].CompletionTokens)
				rejectReason := "gemini_empty_candidates"
				if tc.name == "blocked" {
					rejectReason = "gemini_block_reason=SAFETY"
				}
				require.Equal(t, rejectReason, gjson.Get(logs[0].Other, "reject_reason").String(), logs[0].Other)
				require.EqualValues(t, 1, f.calls.Load())
			})
		}
	}
}

func TestRelayKitGatewayGeminiJSONErrorsStillRefund(t *testing.T) {
	requests := relayKitFixtures(t, "requests.json")
	for _, raw := range []string{`{"error":{"type":"overloaded_error","message":"busy"}}`, `{"candidates":`} {
		t.Run(raw, func(t *testing.T) {
			f := relayKitNewGateway(t, "gemini", false, http.StatusOK, []byte(raw))
			r := f.request(t, "openai", false, requests["openai"])
			require.Equal(t, http.StatusBadGateway, r.Code, r.Body.String())
			require.True(t, gjson.GetBytes(r.Body.Bytes(), "error").IsObject(), r.Body.String())
			f.assertBilling(t, 0, false)
		})
	}
}
