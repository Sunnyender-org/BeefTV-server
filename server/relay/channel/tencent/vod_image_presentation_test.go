package tencent

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestVODImagePresentationContract(t *testing.T) {
	var contract struct {
		Copies map[string]struct {
			Reason, Action string
			Uncertain      bool
		}
		Cases map[string]map[string]string
	}
	data, err := os.ReadFile("testdata/vod-image-errors.json")
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(data, &contract))
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	for stage, codes := range contract.Cases {
		for code, key := range codes {
			t.Run(stage+"/"+code, func(t *testing.T) {
				require.Equal(t, key, vodImageErrorKey(stage, code))
				var result vodImageEnvelope
				raw := fmt.Sprintf(`{"Response":{"RequestId":"req-vod-123","Error":{"Code":%q,"Message":"opaque private prompt https://private.example?token=secret"}}}`, code)
				taskID := ""
				if stage == "task" {
					taskID = "task-vod-123"
					raw = fmt.Sprintf(`{"Response":{"RequestId":"req-vod-123","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":%q,"Message":"opaque private prompt https://private.example?token=secret"}}}`, code)
				}
				require.NoError(t, common.UnmarshalJsonStr(raw, &result))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "https://beefapi.com/v1/images/generations", nil)
				_, apiErr := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, taskID, false), nil)
				require.NotNil(t, apiErr)
				require.Contains(t, apiErr.RawError(), "opaque private prompt")
				apiErr = service.NormalizeRiskSignalUserError(apiErr)
				require.Contains(t, apiErr.RawError(), "opaque private prompt")
				service.ApplyImageRetryPolicy(c, apiErr, apiErr.StatusCode)
				service.PresentRelayErrorForUser(c, apiErr)
				require.NotContains(t, apiErr.Error(), "opaque")
				require.NotContains(t, apiErr.Error(), "private.example")
				if apiErr.GetErrorCode() != types.ErrorCodeUpstreamCrowded && apiErr.GetErrorCode() != types.ErrorCode("image_model_unavailable") {
					require.Contains(t, apiErr.Error(), contract.Copies[key].Reason)
					require.True(t, types.IsSkipRetryError(apiErr))
				}
			})
		}
	}
	for key, copy := range contract.Copies {
		t.Run("copy/"+key, func(t *testing.T) {
			apiErr := vodImagePresentationError(key, "original-code", "private diagnostic", "task-vod-123", "req-vod-123", 400)
			require.Contains(t, apiErr.Error(), copy.Reason+"。"+copy.Action+"。")
			require.Contains(t, apiErr.Error(), "task-vod-123")
			require.True(t, apiErr.IsUserFacingMessage())
		})
	}
	for _, code := range []string{"ResourceNotFound", "AuthFailure", "InternalError", "RequestLimitExceeded", "InvalidParameter", "InvalidParameterValue", "InvalidParameter.ViolationContent", "ContentModerationFailed", "FutureCode"} {
		for _, stage := range []string{"query", "unfinished", "partial"} {
			t.Run(stage+"/"+code, func(t *testing.T) {
				var result vodImageEnvelope
				raw := fmt.Sprintf(`{"Response":{"RequestId":"req-vod-123","Error":{"Code":%q,"Message":"private diagnostic"}}}`, code)
				if stage != "query" {
					raw = fmt.Sprintf(`{"Response":{"RequestId":"req-vod-123","AigcImageTask":{"Status":"PROCESSING","ErrCode":70000,"ErrCodeExt":%q}}}`, code)
				}
				if stage == "partial" {
					raw = fmt.Sprintf(`{"Response":{"RequestId":"req-vod-123","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":%q,"Output":{"FileInfos":[{"FileUrl":"https://private.example/image.png"}]}}}}`, code)
				}
				require.NoError(t, common.UnmarshalJsonStr(raw, &result))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "https://beefapi.com/v1/images/edits", nil)
				_, apiErr := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, "task-vod-123", stage == "query"), nil)
				require.True(t, types.IsSkipRetryError(apiErr))
				service.ApplyImageRetryPolicy(c, apiErr, apiErr.StatusCode)
				service.PresentRelayErrorForUser(c, apiErr)
				key := "unknown"
				if stage == "query" {
					key = vodImageErrorKey("query", code)
				}
				if stage == "partial" {
					key = "partial"
				}
				require.Contains(t, apiErr.Error(), contract.Copies[key].Reason)
				require.NotContains(t, apiErr.Error(), "private diagnostic")
				if stage == "query" {
					require.NotContains(t, apiErr.Error(), "调整提示词")
					require.Equal(t, types.ErrorCode("image_result_unknown"), apiErr.GetErrorCode())
				}
				require.LessOrEqual(t, strings.Count(apiErr.Error(), "upstream_task_id:"), 1)
			})
		}
	}
}

func TestVODGatewayAuthoredCopyLocalizesAndValidatesIdentity(t *testing.T) {
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	for key, copy := range vodImageCopies {
		t.Run(key, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "https://global.beefapi.com/v1/images/edits", nil)
			err := vodImagePresentationError(key, "original-code", "private-diagnostic", "https://private.example?token=secret", "req-vod-123", 400)
			err = service.NormalizeRiskSignalUserError(err)
			service.PresentRelayErrorForUser(c, err)
			translated := i18n.T(c, "relay.vod_image_"+key)
			require.NotEqual(t, "relay.vod_image_"+key, translated)
			require.NotContains(t, translated, copy.reason)
			require.Equal(t, translated+" (upstream_request_id: req-vod-123)", err.Error())
			require.NotContains(t, err.Error(), "private.example")
			require.NotContains(t, err.Error(), "private-diagnostic")
		})
	}
}

func TestVODFinishedErrorRequiresAnImageAddressForPartialCopy(t *testing.T) {
	for _, test := range []struct{ files, key string }{
		{`[{"FileUrl":""},{"FileUrl":"  "}]`, "results_missing"},
		{`[{"FileUrl":""},{"FileUrl":"https://example.com/image.png"}]`, "partial"},
	} {
		t.Run(test.key, func(t *testing.T) {
			var result vodImageEnvelope
			require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(`{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":"ModelGenerateFailed","Output":{"FileInfos":%s}}}}`, test.files), &result))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			response, apiErr := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, "task-vod-123", false), nil)
			require.Nil(t, response)
			require.NotNil(t, apiErr)
			require.Contains(t, apiErr.Error(), vodImageCopies[test.key].reason)
			require.True(t, types.IsSkipRetryError(apiErr))
		})
	}
}

func TestVODTaskUnsupportedMimeMapsToInvalidMediaAndPreservesNOImageDiagnostic(t *testing.T) {
	t.Run("unsupported_file_mimetype inside ModelGenerateFailed maps to invalid_media", func(t *testing.T) {
		var result vodImageEnvelope
		raw := `{"Response":{"RequestId":"req-gif","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":"ModelGenerateFailed","Message":"task failed with status: FAIL, message: recv from gpt image edit api failed. http_code:400, message:Invalid file 'image[0]': unsupported mimetype ('image/gif'). Supported file formats are 'image/jpeg', 'image/png', and 'image/webp'., code:unsupported_file_mimetype, type:invalid_request_error","Output":{"FileInfos":[]}}}}`
		require.NoError(t, common.UnmarshalJsonStr(raw, &result))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		_, apiErr := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, "task-vod-gif", false), nil)
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCode("vod_image_invalid_media"), apiErr.GetErrorCode())
		require.Contains(t, apiErr.Error(), vodImageCopies["invalid_media"].reason)
		require.Contains(t, apiErr.RawError(), "unsupported_file_mimetype")
	})

	t.Run("NO_IMAGE inside ModelGenerateFailed stays vod_image_task_failed with OriginalErr", func(t *testing.T) {
		var result vodImageEnvelope
		raw := `{"Response":{"RequestId":"req-noimg","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":"ModelGenerateFailed","Message":"task failed with status: FAIL, message: NO_IMAGE","Output":{"FileInfos":[]}}}}`
		require.NoError(t, common.UnmarshalJsonStr(raw, &result))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		_, apiErr := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, "task-vod-noimg", false), nil)
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCode("vod_image_task_failed"), apiErr.GetErrorCode())
		require.Contains(t, apiErr.Error(), vodImageCopies["task_failed"].reason)
		require.Contains(t, apiErr.RawError(), "NO_IMAGE")
	})
}
