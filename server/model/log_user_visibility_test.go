package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// The console must never show a user more than the API response did: raw
// upstream text in `content` is admin-only.
func TestFormatUserLogsHidesRawErrorContent(t *testing.T) {
	raw := "status_code=401, Incorrect API key provided: sk-upstream-LEAK. You can find your API key at https://***.com/***/***"

	withUserMessage := &Log{
		Type:      LogTypeError,
		Content:   raw,
		RequestId: "req-1",
		Market:    WalletMarketGlobal,
		Other: common.MapToJsonStr(map[string]interface{}{
			LogOtherUserMessage:    "The upstream channel is temporarily unavailable (request id: req-1)",
			LogOtherUserErrorCode:  "upstream_unavailable",
			LogOtherUserStatusCode: 502,
			"error_code":           "invalid_api_key",
			"error_type":           "openai_error",
			"status_code":          401,
			"channel_name":         "Plus-account-07",
			"channel_type":         1,
			"request_error_attempt": map[string]interface{}{
				"count": 2, "last_error_code": "invalid_api_key", "last_status_code": 401,
			},
			"retry_diagnostics": map[string]interface{}{"primary_error_code": "invalid_api_key", "primary_status_code": 401},
			"admin_info":        map[string]interface{}{"use_channel": []string{"7"}},
		}),
	}
	legacyGlobal := &Log{Type: LogTypeError, Content: raw, RequestId: "req-2", Market: WalletMarketGlobal}
	legacyDomestic := &Log{Type: LogTypeError, Content: raw, RequestId: "req-3", Market: WalletMarketDomestic}
	consume := &Log{Type: LogTypeConsume, Content: "模型倍率 1.00，分组倍率 1.00"}

	logs := []*Log{withUserMessage, legacyGlobal, legacyDomestic, consume}
	formatUserLogs(logs, 0)

	require.Equal(t, "The upstream channel is temporarily unavailable (request id: req-1)", withUserMessage.Content)
	require.NotContains(t, withUserMessage.Other, "admin_info")
	require.NotContains(t, withUserMessage.Other, "invalid_api_key", "upstream code must not reach the user")
	require.NotContains(t, withUserMessage.Other, "Plus-account-07", "channel identity must not reach the user")
	var other map[string]interface{}
	require.NoError(t, json.Unmarshal([]byte(withUserMessage.Other), &other))
	require.Equal(t, "upstream_unavailable", other["error_code"])
	require.EqualValues(t, 502, other["status_code"])
	attempt := other["request_error_attempt"].(map[string]interface{})
	require.Equal(t, "upstream_unavailable", attempt["last_error_code"])
	require.EqualValues(t, 502, attempt["last_status_code"])
	require.EqualValues(t, 2, attempt["count"])

	require.NotContains(t, legacyGlobal.Content, "sk-upstream-LEAK")
	require.Contains(t, legacyGlobal.Content, "The request failed")
	require.Contains(t, legacyGlobal.Content, "req-2")

	require.NotContains(t, legacyDomestic.Content, "sk-upstream-LEAK")
	require.Contains(t, legacyDomestic.Content, "请求失败")
	require.Contains(t, legacyDomestic.Content, "req-3")

	require.Equal(t, "模型倍率 1.00，分组倍率 1.00", consume.Content, "non-error rows are untouched")
}

func TestEnterpriseUserLogsKeepPublicModelAndBillingWithoutSupplierMapping(t *testing.T) {
	for _, logType := range []int{LogTypeConsume, LogTypeRefund, LogTypeError} {
		original := Log{
			Type: logType, Market: WalletMarketEnterprise,
			ModelName: "seedance-2.0", Quota: 12345, RequestId: "req-public",
			Other: common.MapToJsonStr(map[string]interface{}{
				"is_model_mapped":      true,
				"upstream_model_name":  "vod/wand-vega-video/1.0-pro",
				"admin_info":           map[string]interface{}{"use_channel": []string{"23"}},
				"video_second_billing": map[string]interface{}{"output_seconds": 5},
				"billing_currency":     "CNY",
				LogOtherUserMessage:    "视频生成失败，请重试",
			}),
		}
		public := original
		formatUserLogs([]*Log{&public}, 0)
		var other map[string]interface{}
		require.NoError(t, common.UnmarshalJsonStr(public.Other, &other))
		require.NotContains(t, other, "is_model_mapped")
		require.NotContains(t, other, "upstream_model_name")
		require.NotContains(t, other, "admin_info")
		require.Contains(t, other, "video_second_billing")
		require.Equal(t, "CNY", other["billing_currency"])
		require.Equal(t, original.ModelName, public.ModelName)
		require.Equal(t, original.Quota, public.Quota)
		require.Equal(t, original.RequestId, public.RequestId)
		// Projection leaves stored/operator evidence intact.
		require.Contains(t, original.Other, "vod/wand-vega-video/1.0-pro")
	}
}

func TestEnterpriseLogMappingPrivacyDoesNotChangeOtherMarkets(t *testing.T) {
	for _, market := range []string{WalletMarketDomestic, WalletMarketGlobal} {
		row := &Log{Market: market, Other: `{"is_model_mapped":true,"upstream_model_name":"existing-provider-model"}`}
		formatUserLogs([]*Log{row}, 0)
		require.Contains(t, row.Other, "existing-provider-model")
	}
}
