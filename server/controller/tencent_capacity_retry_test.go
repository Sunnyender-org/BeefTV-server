package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTencentCapacityPassesRealRelayRetryGate(t *testing.T) {
	oldDisable := operation_setting.AutomaticDisableStatusCodesToString()
	oldAuto := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString("401,503"))
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled = oldAuto
		require.NoError(t, operation_setting.AutomaticDisableStatusCodesFromString(oldDisable))
	})

	for _, path := range []string{"/v1/images/generations", "/v1/images/edits"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", path, nil)
		legacy := types.WithOpenAIError(types.OpenAIError{Message: "No available compatible accounts"}, 503)
		service.ApplyImageRetryPolicy(c, legacy, 503)
		require.True(t, service.IsImageCapacityRejection(legacy))
		require.True(t, shouldRetry(c, legacy, 3))
		require.Equal(t, "No available compatible accounts", legacy.Error())
		body := `{"task_id":"capacity-task","result":{"Response":{"RequestId":"query-id","AigcImageTask":{"Status":"FINISH","ErrCode":70000,"ErrCodeExt":"RequestLimitExceeded","Message":"rate limit exceeded"}}}}`
		_, err := (&tencent.VODImageAdaptor{}).NormalizeImageResponse(c, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil)
		require.NotNil(t, err)
		service.ApplyImageRetryPolicy(c, err, err.StatusCode)
		require.True(t, shouldRetry(c, err, 3))
		require.False(t, shouldRetry(c, err, 0))
		c.Set("image_attempt_count", service.MaxImageAttempts)
		require.False(t, shouldRetry(c, err, 3))
		c.Set("image_attempt_count", 1)
		c.Set("specific_channel_id", 455)
		require.False(t, shouldRetry(c, err, 3))
	}
}
