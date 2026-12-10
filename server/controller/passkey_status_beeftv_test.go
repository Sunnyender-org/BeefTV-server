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
	originalDisplayName := passkeySettings.RPDisplayName
	originalRPID := passkeySettings.RPID
	originalOrigins := passkeySettings.Origins
	t.Cleanup(func() {
		passkeySettings.Enabled = originalEnabled
		passkeySettings.RPDisplayName = originalDisplayName
		passkeySettings.RPID = originalRPID
		passkeySettings.Origins = originalOrigins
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
	passkeySettings.RPDisplayName = "BeefAPI"
	passkeySettings.RPID = "beefapi.com"
	passkeySettings.Origins = "https://beefapi.com"
	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	sharedStatus := queryStatus("beeftv.app")
	require.Equal(t, false, sharedStatus["passkey_login"], "shared BeefTV host must keep passkey_login disabled")
	require.Equal(t, "", sharedStatus["passkey_display_name"])
	require.Equal(t, "", sharedStatus["passkey_rp_id"])
	require.Equal(t, "", sharedStatus["passkey_origins"])

	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	dedicatedStatus := queryStatus("beeftv.cn")
	require.Equal(t, true, dedicatedStatus["passkey_login"], "dedicated BeefTV server should expose passkey_login when enabled")
	require.Equal(t, "BeefTV", dedicatedStatus["passkey_display_name"])

	passkeySettings.Enabled = false
	require.Equal(t, false, queryStatus("beeftv.cn")["passkey_login"], "dedicated BeefTV server must respect admin passkey disable toggle")
}

func TestGetStatusExposesDedicatedBeefTVMode(t *testing.T) {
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

	queryStatus := func(site service.SiteContext) map[string]any {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://"+site.EntryHost+"/api/status", nil)
		c.Set(middleware.SiteContextKey, site)
		GetStatus(c)
		require.Equal(t, 200, w.Code)
		var resp struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &resp))
		return resp.Data
	}

	beeftvSite := service.SiteContext{
		Brand:     "beeftv",
		Market:    service.SiteMarketEnterprise,
		EntryHost: "beeftv.cn",
		AppOrigin: "https://beeftv.cn/",
	}
	sharedSite := service.SiteContext{
		Brand:     "beefapi",
		Market:    service.SiteMarketDomestic,
		EntryHost: "beefapi.com",
		AppOrigin: "https://beefapi.com/",
	}

	t.Setenv("BEEFTV_DEDICATED_SERVER", "false")
	require.Equal(t, false, queryStatus(beeftvSite)["dedicated_beeftv"])
	require.Equal(t, false, queryStatus(sharedSite)["dedicated_beeftv"])

	t.Setenv("BEEFTV_DEDICATED_SERVER", "")
	require.Equal(t, false, queryStatus(beeftvSite)["dedicated_beeftv"])

	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	require.Equal(t, true, queryStatus(beeftvSite)["dedicated_beeftv"])
	require.Equal(t, true, queryStatus(sharedSite)["dedicated_beeftv"])
}
