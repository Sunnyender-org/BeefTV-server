package router

import (
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// TestSkillHubLocalIntegrationServer is an opt-in httptest fixture for a second
// local client process. It is absent from production binaries and never connects
// to real identities, wallets or object storage. Ordinary local application
// previews still use ./scripts/dev as specified in DEVELOPMENT.md.
func TestSkillHubLocalIntegrationServer(t *testing.T) {
	receipt := os.Getenv("SKILLHUB_TEST_SERVER_RECEIPT")
	if receipt == "" {
		t.Skip("opt-in local integration fixture")
	}
	f := newHubHTTPFixture(t)
	f.h.Now = time.Now
	if web := os.Getenv("SKILLHUB_TEST_WEB_URL"); web != "" {
		f.h.WebURL = web
	}
	f.r.GET("/api/user/self", middleware.SkillHubAuth(true, false), func(c *gin.Context) {
		c.JSON(200, gin.H{"success": true, "data": gin.H{"id": c.GetInt("id"), "username": c.GetString("username"), "display_name": c.GetString("display_name"), "role": c.GetInt("role"), "status": common.UserStatusEnabled}})
	})
	duration := 30 * time.Minute
	if raw := os.Getenv("SKILLHUB_TEST_DURATION"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		require.NoError(t, err)
		require.GreaterOrEqual(t, parsed, time.Minute)
		require.LessOrEqual(t, parsed, 2*time.Hour)
		duration = parsed
	}
	server := httptest.NewUnstartedServer(f.r)
	if address := os.Getenv("SKILLHUB_TEST_LISTEN_ADDRESS"); address != "" {
		host, _, err := net.SplitHostPort(address)
		require.NoError(t, err)
		ip := net.ParseIP(host)
		require.NotNil(t, ip)
		require.True(t, ip.IsLoopback(), "test server must bind loopback")
		listener, err := net.Listen("tcp", address)
		require.NoError(t, err)
		require.NoError(t, server.Listener.Close())
		server.Listener = listener
	}
	server.Start()
	defer server.Close()
	start, e := f.h.StartAuthorization("Local integration fixture")
	require.NoError(t, e)
	require.NoError(t, f.h.ApproveAuthorization(start["userCode"].(string), 1))
	grant, e := f.h.PollAuthorization(start["deviceCode"].(string))
	require.NoError(t, e)
	data, e := common.Marshal(map[string]any{"baseUrl": server.URL, "authorLoginUrl": server.URL + "/test-login/1", "adminLoginUrl": server.URL + "/test-login/3", "consumerLoginUrl": server.URL + "/test-login/2", "authorUserId": 1, "adminUserId": 3, "consumerUserId": 2, "authorCookie": f.cookies[1].String(), "adminCookie": f.cookies[3].String(), "consumerCookie": f.cookies[2].String(), "publishingToken": grant["accessToken"], "expiresAt": time.Now().Add(duration).UTC().Format(time.RFC3339), "fixtureOnly": true, "reviewEvidenceRequired": false})
	require.NoError(t, e)
	require.NoError(t, os.WriteFile(receipt, data, 0o600))
	t.Log("loopback integration fixture ready; receipt contains synthetic test credentials only")
	stop := time.NewTimer(duration)
	defer stop.Stop()
	for {
		select {
		case <-stop.C:
			return
		case <-time.After(time.Second):
			if _, e = os.Stat(receipt + ".stop"); e == nil {
				return
			}
		}
	}
}
