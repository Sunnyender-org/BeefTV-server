package tencent

import (
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestVODImageErrorCodeMatrix(t *testing.T) {
	// All 13 AigcImageTask ErrCodeExt values documented on 2026-10-16.
	for _, code := range []string{"RequestLimitExceeded", "InvalidParameter.VoilationContent", "InvalidParameterValue", "FailedOperation", "InternalError", "InvalidParameter", "InvalidParameter.MediaFormat", "ContentModerationFailed", "ResourceInsufficient", "ModelGenerateFailed", "ResourceNotFound", "OperationCanceled", "TaskTimeout", "FutureError", ""} {
		for _, stage := range []string{"FINISH", "PROCESSING", "query_error", "partial"} {
			t.Run(code+"/"+stage, func(t *testing.T) {
				var result vodImageEnvelope
				task := fmt.Sprintf(`{"Response":{"RequestId":"query-id","AigcImageTask":{"Status":%q,"ErrCode":70000,"ErrCodeExt":%q,"Message":"GenerateImage task reached the maximum concurrency."}}}`, stage, code)
				require.NoError(t, common.UnmarshalJsonStr(task, &result))
				if stage == "partial" {
					require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(`{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":%q,"Output":{"FileInfos":[{"FileUrl":"https://example.com/result.png"}]}}}}`, code), &result))
				}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
				_, err := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, "task-id", stage == "query_error"), nil)
				require.NotNil(t, err)
				want := stage == "FINISH" && (code == "RequestLimitExceeded" || code == "FailedOperation" || code == "ResourceInsufficient" || code == "")
				require.Equal(t, !want, types.IsSkipRetryError(err))
				var rejected *types.ImageSubmissionRejection
				require.Equal(t, want, errors.As(err, &rejected))
				require.Contains(t, err.RawError(), "task-id")
				service.ApplyImageRetryPolicy(c, err, err.StatusCode)
				require.Equal(t, !want, c.GetBool(service.ImageNoRetryKey))
				if want {
					require.Equal(t, 503, err.StatusCode)
					require.False(t, c.GetBool(service.ImageResultUnknownKey))
				}
			})
		}
	}
}
func TestVODImageSubmissionCodeMatrix(t *testing.T) {
	retry := []string{"RequestLimitExceeded", "RequestLimitExceeded.GlobalRegionUinLimitExceeded", "RequestLimitExceeded.IPLimitExceeded", "RequestLimitExceeded.UinLimitExceeded", "LimitExceeded", "LimitExceeded.Quota", "ResourceInsufficient", "ResourceUnavailable", "ServiceUnavailable", "AuthFailure", "AuthFailure.InvalidAuthorization", "AuthFailure.InvalidSecretId", "AuthFailure.MFAFailure", "AuthFailure.SecretIdNotFound", "AuthFailure.SignatureExpire", "AuthFailure.SignatureFailure", "AuthFailure.TokenFailure", "AuthFailure.UnauthorizedOperation", "UnauthorizedOperation", "FailedOperation.InvalidVodUser"}
	stop := []string{"FailedOperation", "InternalError", "InvalidParameter", "InvalidParameterValue.FileId", "InvalidParameterValue.SessionContextTooLong", "InvalidParameterValue.SessionId", "InvalidParameterValue.SessionIdTooLong", "InvalidParameterValue.SubAppId", "InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed", "InvalidAction", "InvalidParameterValue", "InvalidRequest", "IpInBlacklist", "IpNotInWhitelist", "MissingParameter", "NoSuchProduct", "NoSuchVersion", "RequestSizeLimitExceeded", "ResourceInUse", "ResourceNotFound", "ResponseSizeLimitExceeded", "UnknownParameter", "UnsupportedOperation", "UnsupportedProtocol", "UnsupportedRegion", "ActionOffline", "DryRunOperation", "FutureError", "RequestLimitExceeded.Future"}
	for _, codes := range [][]string{retry, stop} {
		for _, code := range codes {
			t.Run(code, func(t *testing.T) {
				var result vodImageEnvelope
				require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(`{"Response":{"RequestId":"request-id","Error":{"Code":%q,"Message":"fixture"}}}`, code), &result))
				want := vodImageSubmissionRejection(code) != ""
				for _, unknown := range []bool{false, true} {
					for _, taskID := range []string{"", "accepted-task"} {
						c, _ := gin.CreateTestContext(httptest.NewRecorder())
						_, err := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, taskID, unknown), nil)
						require.NotNil(t, err)
						require.Equal(t, !(want && !unknown && taskID == ""), types.IsSkipRetryError(err))
					}
				}
			})
		}
	}
	for _, code := range retry {
		require.NotEmpty(t, vodImageSubmissionRejection(code))
	}
	for _, code := range stop {
		require.Empty(t, vodImageSubmissionRejection(code))
	}
	require.False(t, vodImageCapacityFailure("ContentModerationFailed", "GenerateImage task reached the maximum concurrency."))
	require.False(t, vodImageCapacityFailure("", "prefix GenerateImage task reached the maximum concurrency."))
}
