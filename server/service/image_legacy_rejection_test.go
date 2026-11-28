package service

import (
	"errors"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestLegacyImageTerminalRejections(t *testing.T) {
	for _, message := range []string{
		`provider request failed: 上游任务已明确失败: custom upstream temporary error: 503 {"error":{"message":"No available compatible accounts","type":"api_error"}}`,
		`provider request failed: 上游任务已明确失败: custom upstream rejected request parameters: 400 {"error":{"code":"request_failed","message":"Model not found","type":"service_error"}}`,
	} {
		for _, suffix := range []string{"", " still running"} {
			for _, prefix := range []string{"", "polling failed: "} {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				err := types.NewErrorWithStatusCode(errors.New(prefix+message+suffix), types.ErrorCodeBadResponse, 502)
				ApplyImageRetryPolicy(c, err, 502)
				require.Equal(t, prefix != "" || suffix != "", c.GetBool(ImageNoRetryKey))
			}
		}
	}
	for _, typ := range []string{"model_not_found", "invalid_request_error"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		err := types.WithOpenAIError(types.OpenAIError{Message: `Model "gpt-image-2.5" is not supported by any configured account in this group`, Type: typ}, 404)
		ApplyImageRetryPolicy(c, err, 404)
		require.Equal(t, typ != "model_not_found", c.GetBool(ImageNoRetryKey))
		if typ == "model_not_found" {
			require.Equal(t, 503, err.StatusCode)
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	err := types.NewErrorWithStatusCode(errors.New("provider request failed: ChatGPT 图片查询超时（最长 3 分钟）：未获取到生成图片结果"), types.ErrorCodeBadResponse, 502)
	ApplyImageRetryPolicy(c, err, 502)
	require.True(t, c.GetBool(ImageTimeoutFailoverKey))
	require.True(t, c.GetBool(ImageResultUnknownKey))
	require.False(t, c.GetBool(ImageNoRetryKey))
}
