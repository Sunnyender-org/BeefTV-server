package service

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestBeefTVPresentationPreservesOtherBrandsAndControlFields(t *testing.T) {
	for _, brand := range []string{"beeftv", "", "beefapi"} {
		for _, tc := range []struct {
			code                          types.ErrorCode
			message, wantTV, wantOriginal string
		}{
			{types.ErrorCodeUpstreamCrowded, CrowdedChannelUserMessage, "模型服务暂时繁忙", "模型服务暂时繁忙"},
			{types.ErrorCodeAccessDenied, UpstreamPolicyUserMessage, "本次请求已被拒绝", "本次请求已被上游拒绝"},
			{types.ErrorCodeAccessDenied, CyberPolicyUserMessage, "联系支持", "联系管理员"},
		} {
			c := presentationCtx(t, "beefapi.com")
			c.Set("site_brand", brand)
			apiErr := types.NewErrorWithStatusCode(errors.New(tc.message), tc.code, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
			raw := apiErr.RawError()
			PresentRelayErrorForUser(c, apiErr)
			require.Equal(t, raw, apiErr.RawError())
			require.Equal(t, tc.code, apiErr.GetErrorCode())
			require.Equal(t, http.StatusServiceUnavailable, apiErr.StatusCode)
			require.True(t, types.IsSkipRetryError(apiErr))
			want := tc.wantOriginal
			if brand == "beeftv" {
				want = tc.wantTV
				require.Contains(t, apiErr.Error(), "(请求编号: req-test-1)")
			} else {
				require.Contains(t, apiErr.Error(), "(request id: req-test-1)")
			}
			require.Contains(t, apiErr.Error(), want)
		}
	}
}

func TestBeefTVImageReferencesKeepValuesAndDiagnostics(t *testing.T) {
	for _, brand := range []string{"beeftv", ""} {
		for _, unknown := range []bool{false, true} {
			for _, idempotent := range []bool{false, true} {
				c := presentationCtx(t, "beefapi.com")
				c.Set("site_brand", brand)
				c.Set("image_attempt_count", 1)
				if idempotent {
					c.Request.Header.Set("Idempotency-Key", "test-idem")
				}
				c.Set(ImageResultUnknownKey, unknown)
				if unknown {
					require.NoError(t, SetSyncImageUpstreamIdentity(c, "task_test-1", "request_test-2"))
				}
				apiErr := types.WithOpenAIError(types.OpenAIError{Code: "vod_image_query_auth", Type: "invalid_request_error", Message: "图片服务暂时无权查询原任务。请联系支持检查渠道权限并恢复查询，不要重复提交。 (upstream_task_id: task_test-1) (upstream_request_id: request_test-2)"}, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
				apiErr.OriginalErr = errors.New("VOD image failure [AuthFailure]: diagnostic (VOD task_id: task_test-1, request_id: request_test-2)")
				raw := apiErr.RawError()
				preview, code, status := PreviewRelayErrorForUser(c, apiErr)
				require.Equal(t, raw, apiErr.RawError())
				PresentRelayErrorForUser(c, apiErr)
				require.Equal(t, preview, apiErr.Error())
				require.Equal(t, code, apiErr.GetErrorCode())
				require.Equal(t, status, apiErr.StatusCode)
				require.Equal(t, raw, apiErr.RawError())
				require.True(t, types.IsSkipRetryError(apiErr))
				require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
				if unknown {
					require.Equal(t, types.ErrorCode("image_result_unknown"), code)
					expected := http.StatusUnprocessableEntity
					if idempotent {
						expected = http.StatusConflict
					}
					require.Equal(t, expected, status)
				} else {
					require.Equal(t, types.ErrorCode("vod_image_query_auth"), code)
					require.Equal(t, http.StatusForbidden, status)
				}
				for _, id := range []string{"task_test-1", "request_test-2", "req-test-1"} {
					require.Equal(t, 1, strings.Count(apiErr.Error(), id))
				}
				if brand == "beeftv" {
					require.Contains(t, apiErr.Error(), "(任务核对编号: task_test-1)")
					require.Contains(t, apiErr.Error(), "(服务核对编号: request_test-2)")
					require.NotContains(t, apiErr.Error(), "upstream_")
					require.NotContains(t, apiErr.Error(), "渠道")
				} else {
					require.Contains(t, apiErr.Error(), "(upstream_task_id: task_test-1)")
					require.Contains(t, apiErr.Error(), "检查渠道权限")
				}
			}
		}
	}
}

func TestBeefTVTranslationsAndTaskCopyAreScoped(t *testing.T) {
	for _, lang := range []string{"zh-CN", "zh-TW", "en"} {
		c := presentationCtx(t, "localhost")
		i18n.PinLang(c, lang)
		for _, key := range []string{i18n.MsgRelayUpstreamUnavailable, i18n.MsgRelayVideoCreateRejected, i18n.MsgRelayProviderRestricted, i18n.MsgDistributorCapabilityUnavailable, i18n.MsgDistributorNoAvailableChannel, i18n.MsgRelayNoAvailableChannelRetry, "relay.vod_image_channel_auth"} {
			args := map[string]any{"Model": "test-model", "Group": "private-group", "Capability": "web search", "Code": "InvalidParameter", "Restore": ""}
			c.Set("site_brand", "")
			require.Equal(t, i18n.T(c, key, args), i18n.TForSite(c, key, args))
			c.Set("site_brand", "beeftv")
			translated := i18n.TForSite(c, key, args)
			require.NotEqual(t, key, translated)
			require.NotContains(t, translated, "private-group")
		}
	}
	c := presentationCtx(t, "beefapi.com")
	raw := "获取渠道信息失败，请联系管理员，渠道ID：445"
	require.Equal(t, raw, TaskFailReasonForSite(c, raw, 445))
	c.Set("site_brand", "beeftv")
	require.Equal(t, "暂时无法确认任务的执行状态，请联系支持核对。", TaskFailReasonForSite(c, raw, 445))
	require.Equal(t, raw, TaskFailReasonForSite(c, raw, 446), "only the exact gateway-authored failure is changed")
	require.Equal(t, "user text 渠道", TaskFailReasonForSite(c, "user text 渠道", 445))
	require.Equal(t, "图片服务暂时无法使用，请稍后重试。", TaskFailReasonForSite(c, "当前没有可用的生图渠道，请稍后重试。", 445))
	require.Equal(t, "服务失败 (请求编号: check-1)", MessageWithRequestIDForSite(c, "服务失败", "check-1"))
	require.Equal(t, "服务失败 (request id: check-1)", common.MessageWithRequestId("服务失败", "check-1"))
}

func TestBeefTVUnknownImageWithoutVODCopyRetainsReferences(t *testing.T) {
	c := presentationCtx(t, "beefapi.com")
	c.Set("site_brand", "beeftv")
	c.Set(ImageResultUnknownKey, true)
	require.NoError(t, SetSyncImageUpstreamIdentity(c, "task_unknown-1", "request_unknown-2"))
	apiErr := types.NewErrorWithStatusCode(errors.New("transport interrupted"), types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
	PresentRelayErrorForUser(c, apiErr)
	require.Contains(t, apiErr.Error(), "(任务核对编号: task_unknown-1)")
	require.Contains(t, apiErr.Error(), "(服务核对编号: request_unknown-2)")
	require.Contains(t, apiErr.Error(), "请勿重复生成")
	require.Equal(t, "transport interrupted", apiErr.RawError())
	require.Equal(t, types.ErrorCode("image_result_unknown"), apiErr.GetErrorCode())
	require.Equal(t, http.StatusUnprocessableEntity, apiErr.StatusCode)
	require.Equal(t, "false", c.Writer.Header().Get("x-should-retry"))
}
