package common

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	core "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateBasicTaskRequestRejectsAutoDurationOutsideSeedance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"wanx-v1","prompt":"cube","duration":-1}`))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &RelayInfo{OriginModelName: "wanx-v1", UsingGroup: "default", ChannelMeta: &ChannelMeta{ChannelType: constant.ChannelTypeAli}, TaskRelayInfo: &TaskRelayInfo{}}
	err := ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate)
	require.NotNil(t, err)
	require.Equal(t, http.StatusBadRequest, err.StatusCode)
}

func TestValidateBasicTaskRequestAllowsSeedanceAutoDuration(t *testing.T) {
	gin.SetMode(gin.TestMode)
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.5-self-developed", "Seedance 2.5"
	s.Resolutions = []string{"720p"}
	s.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: -1, Auto: true}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 65.304882, Input: 39.060864}}}
	raw, err := core.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.5-self-developed","prompt":"cube","duration":-1}`))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &RelayInfo{OriginModelName: s.ID, UsingGroup: "seedance", ChannelMeta: &ChannelMeta{ChannelType: constant.ChannelTypeDoubaoVideo}, TaskRelayInfo: &TaskRelayInfo{}}
	taskErr := ValidateBasicTaskRequest(c, info, constant.TaskActionGenerate)
	require.Nil(t, taskErr)
}
