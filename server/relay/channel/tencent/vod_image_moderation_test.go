package tencent

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestVODModerationPresentation(t *testing.T) {
	for _, code := range []string{"InvalidParameter.VoilationContent", "InvalidParameter.ViolationContent", "ContentModerationFailed", "ModelGenerateFailed", ""} {
		for _, stage := range []string{"FINISH", "PROCESSING", "query", "partial", "create"} {
			t.Run(code+"/"+stage, func(t *testing.T) {
				message := "Your request was rejected by the safety system."
				var result vodImageEnvelope
				raw := fmt.Sprintf(`{"Response":{"RequestId":"req-safety","AigcImageTask":{"Status":%q,"ErrCode":70000,"ErrCodeExt":%q,"Message":%q}}}`, stage, code, message)
				taskID := "task-safety"
				if stage == "create" {
					raw = fmt.Sprintf(`{"Response":{"RequestId":"req-safety","Error":{"Code":%q,"Message":%q}}}`, code, message)
					taskID = ""
				}
				if stage == "partial" {
					raw = fmt.Sprintf(`{"Response":{"AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":%q,"Message":%q,"Output":{"FileInfos":[{"FileUrl":"https://example.com/image.png"}]}}}}`, code, message)
				}
				require.NoError(t, common.UnmarshalJsonStr(raw, &result))
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				_, err := (&VODImageAdaptor{}).NormalizeImageResponse(c, vodImageResult(result, taskID, stage == "query"), nil)
				require.NotNil(t, err)
				require.True(t, types.IsSkipRetryError(err))
				if stage == "FINISH" || stage == "create" {
					require.Equal(t, "content_policy_violation", err.ToOpenAIError().Code)
					require.Contains(t, err.ToOpenAIError().Message, "未通过内容安全审核")
					require.NotContains(t, err.ToOpenAIError().Message, "safety system")
					require.Contains(t, err.RawError(), "req-safety")
				} else {
					require.NotEqual(t, "content_policy_violation", err.ToOpenAIError().Code)
				}
			})
		}
	}
	for _, code := range []string{"InvalidParameter", "AuthFailure", "InternalError", "TaskTimeout", "FutureError"} {
		require.False(t, vodImageModerationFailure(code, "Your request was rejected by the safety system."))
	}
	for _, message := range []string{"safety system unavailable", "request rejected by the billing system", "unknown failure"} {
		require.False(t, vodImageModerationFailure("ModelGenerateFailed", message))
	}
}
