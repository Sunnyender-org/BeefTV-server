package controller

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLaoliDownloadUsesOriginalCredentialAndRange(t *testing.T) {
	setupArtifactControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldCache })
	fetch := system_setting.GetFetchSetting()
	old := *fetch
	fetch.EnableSSRFProtection = false
	fetch.AllowPrivateIp = true
	fetch.AllowedPorts = []string{"1-65535"}
	t.Cleanup(func() { *fetch = old })
	service.InitHttpClient()
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, "/v1/videos/provider-task/download", r.URL.Path)
		require.Equal(t, "Bearer original-key", r.Header.Get("Authorization"))
		require.Equal(t, "bytes=0-3", r.Header.Get("Range"))
		w.Header().Set("Content-Range", "bytes 0-3/12")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Set-Cookie", "supplier=secret")
		w.WriteHeader(206)
		fmt.Fprint(w, "mp4!")
	}))
	defer upstream.Close()
	changedURL := "https://must-not-call.invalid"
	require.NoError(t, model.DB.Create(&model.Channel{Id: 55, Type: constant.ChannelTypeSora, Key: "rotated-key", BaseURL: &changedURL}).Error)
	task := &model.Task{TaskID: "task_laoli_proxy", UserId: 1, ChannelId: 55, Platform: constant.TaskPlatform("55"), Status: model.TaskStatusSuccess, Properties: model.Properties{OriginModelName: "seedance-2.0", VideoProvider: "laoli"}, PrivateData: model.TaskPrivateData{Key: "original-key", VideoProviderBaseURL: upstream.URL, UpstreamTaskID: "provider-task", TokenId: 7}}
	require.NoError(t, model.DB.Create(task).Error)
	c, w := newAuthenticatedContext(t, "GET", "/v1/videos/task_laoli_proxy/content", nil, 1)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	c.Set("token_id", 7)
	c.Request.Header.Set("Range", "bytes=0-3")
	VideoProxy(c)
	require.Equal(t, 206, w.Code)
	require.Equal(t, "mp4!", w.Body.String())
	require.Equal(t, "bytes 0-3/12", w.Header().Get("Content-Range"))
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	require.Empty(t, w.Header().Get("Set-Cookie"))
	require.Equal(t, 1, calls)
	c, w = newAuthenticatedContext(t, "GET", "/v1/videos/task_laoli_proxy/content", nil, 1)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	c.Set("token_id", 8)
	VideoProxy(c)
	require.Equal(t, 404, w.Code)
	require.Equal(t, 1, calls)
}
