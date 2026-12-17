package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTokenModelLimitAllowsCompactSuffixViaBaseModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	limits := map[string]bool{
		"kimi-k3":        true,
		"kimi-k2.7-code": true,
		"glm-5.2":        true,
	}

	require.True(t, tokenModelLimitAllows(c, limits, "kimi-k3"))
	require.True(t, tokenModelLimitAllows(c, limits, ratio_setting.WithCompactModelSuffix("kimi-k3")))
	require.True(t, tokenModelLimitAllows(c, limits, ratio_setting.WithCompactModelSuffix("kimi-k2.7-code")))
	require.True(t, tokenModelLimitAllows(c, limits, ratio_setting.WithCompactModelSuffix("glm-5.2")))
	require.False(t, tokenModelLimitAllows(c, limits, ratio_setting.WithCompactModelSuffix("gpt-5.6-sol")))
	require.False(t, tokenModelLimitAllows(c, limits, "kimi-k3-unknown"))
}

func TestTokenModelLimitAllowsExactCompactAlias(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	compact := ratio_setting.WithCompactModelSuffix("kimi-k3")
	limits := map[string]bool{compact: true}

	require.True(t, tokenModelLimitAllows(c, limits, compact))
	require.False(t, tokenModelLimitAllows(c, limits, "kimi-k3"))
}

func TestDistributeCompactUsesBaseModelTokenLimit(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	require.NoError(t, db.Create(&model.Channel{
		Id:     269,
		Type:   constant.ChannelTypeOpenAI,
		Key:    "test-cursor-kimi-key",
		Status: common.ChannelStatusEnabled,
		Name:   "cursor-kimi",
		Models: "kimi-k3,kimi-k2.7-code",
		Group:  "gpt-plus",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "gpt-plus",
		Model:     "kimi-k3",
		ChannelId: 269,
		Enabled:   true,
		Weight:    1,
	}).Error)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleCommonUser)
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "gpt-plus")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "gpt-plus")
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"kimi-k3": true})
		c.Next()
	})
	router.Use(Distribute())
	router.POST("/v1/responses/compact", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"original_model": c.GetString("original_model")})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{"model":"kimi-k3","input":"compact"}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), `"original_model":"kimi-k3-openai-compact"`)
}

func TestDistributeCompactRejectsUnlistedBaseModel(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	require.NoError(t, db.Create(&model.Channel{
		Id:     270,
		Type:   constant.ChannelTypeOpenAI,
		Key:    "test-cursor-glm-key",
		Status: common.ChannelStatusEnabled,
		Name:   "cursor-glm",
		Models: "glm-5.2",
		Group:  "gpt-plus",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "gpt-plus",
		Model:     "glm-5.2",
		ChannelId: 270,
		Enabled:   true,
		Weight:    1,
	}).Error)

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("role", common.RoleCommonUser)
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "gpt-plus")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "gpt-plus")
		common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"kimi-k3": true})
		c.Next()
	})
	router.Use(Distribute())
	router.POST("/v1/responses/compact", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"original_model": c.GetString("original_model")})
	})

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/responses/compact", strings.NewReader(`{"model":"glm-5.2","input":"compact"}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusForbidden, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "glm-5.2-openai-compact")
}

func TestTeamModelExclusion(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	require.True(t, validateTokenModelAccess(c, "kimi-k3"))
	common.SetContextKey(c, constant.ContextKeyTeamExcludedModels, []string{"kimi-k3"})
	require.True(t, validateTokenModelAccess(c, "other-model"))
	err := validateTokenModelAccessForProtocol(c, ratio_setting.WithCompactModelSuffix("kimi-k3"))
	require.NotNil(t, err)
	require.Equal(t, http.StatusForbidden, err.StatusCode)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, true)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimit, map[string]bool{"kimi-k3": true})
	require.False(t, validateTokenModelAccess(c, "kimi-k3"))
	require.Equal(t, http.StatusForbidden, w.Code)
}
