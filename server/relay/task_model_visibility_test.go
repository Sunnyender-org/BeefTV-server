package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type wandRejectionAdaptor struct{ channel.TaskAdaptor }

func (*wandRejectionAdaptor) DoRequest(*gin.Context, *rc.RelayInfo, io.Reader) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"wand-vega-video 1.0-pro is not enabled"}`))}, nil
}

func TestEnterpriseWandHTTPErrorKeepsSupplierDetailsPrivate(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	info := &rc.RelayInfo{OriginModelName: "seedance-2.0", WalletMarket: model.WalletMarketEnterprise, ChannelMeta: &rc.ChannelMeta{UpstreamModelName: rc.WandVideoMapping("seedance-2.0")}}
	_, taskErr := SendReservedVideoTaskBody(c, info, &wandRejectionAdaptor{}, constant.TaskPlatform("23"), strings.NewReader(`{}`))
	require.NotNil(t, taskErr)
	require.Equal(t, "video_provider_error", taskErr.Code)
	require.NotContains(t, taskErr.Message, "wand-vega")
	require.Contains(t, c.GetString(service.VideoProviderDiagnosticKey), "wand-vega-video")
	require.True(t, c.GetBool("video_submission_rejected"))
}

func TestEnterpriseTaskReceiptKeepsRequestedModelAndOperatorMappingSeparate(t *testing.T) {
	task := &model.Task{TaskID: "task_public", Platform: constant.TaskPlatform("23"), Status: model.TaskStatusSuccess, Quota: 123,
		Properties:  model.Properties{OriginModelName: "seedance-2.0", UpstreamModelName: "vod/wand-vega-video/1.0-pro", VideoProvider: "tencent-vod", Input: "cube"},
		PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise, ResultURL: "https://example.com/result.mp4", BillingState: model.TaskBillingSettled},
		Data:        []byte(`{"Response":{"AigcVideoTask":{"Input":{"ModelName":"wand-vega-video","ModelVersion":"1.0-pro"}}}}`)}
	public := TaskModel2Dto(task)
	encoded, err := common.Marshal(public)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "wand-vega")
	require.NotContains(t, string(encoded), "upstream_model_name")
	require.NotContains(t, string(encoded), "tencent-vod")
	require.Equal(t, "seedance-2.0", public.ModelName)
	require.Equal(t, 123, public.Quota)
	require.Equal(t, "https://example.com/result.mp4", public.ResultURL)
	admin, err := common.Marshal(TaskModel2AdminDto(task))
	require.NoError(t, err)
	require.Contains(t, string(admin), "wand-vega-video")
	require.Contains(t, string(admin), "ModelVersion")
	require.Contains(t, string(task.Data), "wand-vega-video")
	require.Equal(t, "vod/wand-vega-video/1.0-pro", task.Properties.UpstreamModelName)
	for _, market := range []string{model.WalletMarketDomestic, model.WalletMarketGlobal} {
		task.PrivateData.WalletMarket = market
		raw, err := common.Marshal(TaskModel2Dto(task))
		require.NoError(t, err)
		require.Contains(t, string(raw), "upstream_model_name")
	}
}
