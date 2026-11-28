package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGlobalStatusDiscordInviteTracksConfiguration(t *testing.T) {
	common.OptionMapRWMutex.Lock()
	original := common.OptionMap
	common.OptionMap = map[string]string{"GlobalTesterEnabled": "false"}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = original
		common.OptionMapRWMutex.Unlock()
	})
	for _, invite := range []string{"https://discord.gg/first", "https://discord.gg/replaced", "", "javascript:alert(1)"} {
		common.OptionMapRWMutex.Lock()
		common.OptionMap["GlobalTesterInviteURL"] = invite
		common.OptionMapRWMutex.Unlock()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("GET", "https://global.beefapi.com/api/status", nil)
		c.Set(middleware.SiteContextKey, service.SiteContext{SiteVariant: "global"})
		GetStatus(c)
		require.Equal(t, 200, w.Code)
		var response struct {
			Data map[string]any `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		expected := invite
		if invite == "javascript:alert(1)" {
			expected = ""
		}
		require.Equal(t, expected, response.Data["discord_invite_url"])
	}
}
