package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestModelsAdvertisesImageReplayForAuthenticatedDiscovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user := withRouterUserDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.Ability{}, &model.Channel{}))
	token := model.Token{UserId: user.Id, Key: "imagereplaydiscoveryfixture", Status: common.TokenStatusEnabled, UnlimitedQuota: true, ExpiredTime: -1, ModelLimitsEnabled: true, ModelLimits: "gpt-image-2"}
	require.NoError(t, model.DB.Create(&token).Error)
	engine := gin.New()
	SetRelayRouter(engine)
	for _, key := range []string{"", "Bearer sk-" + token.Key, "Bearer "} {
		req := httptest.NewRequest(http.MethodGet, "https://beefapi.com/v1/models", nil)
		if key != "" {
			req.Header.Set("Authorization", key)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, "idempotency-key-v1", w.Header().Get("X-Image-Submission-Protocol"))
		if key == "Bearer " {
			require.Equal(t, http.StatusUnauthorized, w.Code)
		} else {
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		}
	}
}
