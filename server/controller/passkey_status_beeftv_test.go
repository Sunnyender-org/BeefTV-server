package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBeefTVStatusPasskeyLoginFollowsDedicatedServerMode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	common.OptionMapRWMutex.Lock()
	originalOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = originalOptions
		common.OptionMapRWMutex.Unlock()
	})

	passkeySettings := system_setting.GetPasskeySettings()
	originalEnabled := passkeySettings.Enabled
	t.Cleanup(func() {
		passkeySettings.Enabled = originalEnabled
	})

	queryStatus := func(host string) map[string]any {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://"+host+"/api/status", nil)
		c.Set(middleware.SiteContextKey, service.SiteContext{
			Brand:     "beeftv",
			Market:    service.SiteMarketEnterprise,
			EntryHost: host,
			AppOrigin: "https://" + host + "/",
		})
		GetStatus(c)
		require.Equal(t, 200, w.Code)
		var resp struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
		return resp.Data
	}

	passkeySettings.Enabled = true
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	require.Equal(t, false, queryStatus("beeftv.app")["passkey_login"], "shared BeefTV host must keep passkey_login disabled")

	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	require.Equal(t, true, queryStatus("beeftv.cn")["passkey_login"], "dedicated BeefTV server should expose passkey_login when enabled")

	passkeySettings.Enabled = false
	require.Equal(t, false, queryStatus("beeftv.cn")["passkey_login"], "dedicated BeefTV server must respect admin passkey disable toggle")
}
