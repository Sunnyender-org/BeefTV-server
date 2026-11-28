package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestJourneyV1EndpointsRequireAdmin(t *testing.T) {
	setupAnalyticsIngestionTestDB(t, true)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, model.DB.Create(&model.User{Id: 101, Username: "customer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}).Error)
	gin.SetMode(gin.TestMode)
	handlers := map[string]gin.HandlerFunc{"/api/business/journey": GetBusinessJourney, "/api/business/journey/timeline": GetBusinessJourneyTimeline, "/api/business/journey/insights": GetBusinessJourneyInsights}
	for path, handler := range handlers {
		t.Run(path, func(t *testing.T) {
			r := gin.New()
			r.Use(sessions.Sessions("session", cookie.NewStore([]byte(analyticsIdentityTestSecret))))
			r.GET(path, middleware.AdminAuth(), handler)
			for _, cookie := range []*http.Cookie{nil, analyticsSessionCookie(t, map[string]any{"id": 101, "username": "customer", "role": common.RoleCommonUser, "status": common.UserStatusEnabled})} {
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("New-Api-User", "101")
				if cookie != nil {
					request.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, request)
				var response struct {
					Success bool `json:"success"`
					Data    any  `json:"data"`
				}
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
				require.False(t, response.Success, w.Body.String())
				require.Nil(t, response.Data, w.Body.String())
			}
		})
	}
}
