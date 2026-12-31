package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequiredChannelCapabilityDetectsXSearch(t *testing.T) {
	request := &ModelRequest{}
	request.Tools = append(request.Tools, ModelRequestTool{Type: "x_search"})
	require.Equal(t, service.ChannelCapabilityOptionalXSearch, requiredChannelCapability(request))

	request.ToolChoice = []byte(`{"type":"x_search"}`)
	require.Equal(t, service.ChannelCapabilityXSearch, requiredChannelCapability(request))
}

func TestRequiredChannelCapabilityIgnoresOtherTools(t *testing.T) {
	request := &ModelRequest{}
	request.Tools = append(request.Tools, ModelRequestTool{Type: "function"})

	require.Empty(t, requiredChannelCapability(request))
}

func TestGetModelRequestExtractsResponsesXSearchCapability(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
		"model":"test-model",
		"input":"search for the latest release",
		"tools":[{"type":"x_search"}]
	}`))
	c.Request.Header.Set("Content-Type", "application/json")

	request, shouldSelect, err := getModelRequest(c)
	require.NoError(t, err)
	require.True(t, shouldSelect)
	require.Equal(t, "test-model", request.Model)
	require.Equal(t, service.ChannelCapabilityOptionalXSearch, requiredChannelCapability(request))

	c, _ = gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{
		"model":"test-model",
		"input":"search for the latest release",
		"tools":[{"type":"x_search"}],
		"tool_choice":{"type":"x_search"}
	}`))
	c.Request.Header.Set("Content-Type", "application/json")
	request, shouldSelect, err = getModelRequest(c)
	require.NoError(t, err)
	require.True(t, shouldSelect)
	require.Equal(t, service.ChannelCapabilityXSearch, requiredChannelCapability(request))
}

func TestSetupContextForModelAcceptsPinnedChannelInGroup(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	priority := int64(100)
	weight := uint(1)
	require.NoError(t, db.Create(&model.Channel{
		Id: 6404, Type: constant.ChannelTypeAnthropic, Key: "test", Status: common.ChannelStatusEnabled,
		Name: "pinned-route", Models: "claude-opus-5", Group: "default", Priority: &priority, Weight: &weight,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "claude-opus-5", ChannelId: 6404, Enabled: true, Priority: &priority, Weight: weight}).Error)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/messages", nil)
	common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, "6404")

	channel, apiErr := SetupContextForModel(c, "claude-opus-5")
	require.Nil(t, apiErr)
	require.NotNil(t, channel)
	require.Equal(t, 6404, channel.Id)
}

func TestDistributeUnconfiguredEnterpriseMarketModelAvoidsEnterpriseWording(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader(`{"model":"scene-3d-beeftv-unconfigured-test"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set("token_site_scope", model.WalletMarketEnterprise)

	Distribute()(c)

	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusNotFound, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "当前服务暂未开放该模型")
	require.NotContains(t, body, "企业版")
}
