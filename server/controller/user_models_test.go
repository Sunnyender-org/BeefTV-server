package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func invokeGetUserModels(t *testing.T, userID int, role int, group string) []string {
	return invokeGetUserModelsQuery(t, userID, role, "?group="+group)
}

type userModelsResponse struct {
	Success bool                        `json:"success"`
	Data    []string                    `json:"data"`
	Groups  map[string]map[string]any   `json:"groups"`
	Routes  []service.ConsumerChatRoute `json:"routes"`
}

func invokeGetUserModelsQuery(t *testing.T, userID int, role int, rawQuery string) []string {
	return invokeGetUserModelsRequest(t, userID, role, rawQuery, "").Data
}

func invokeGetUserModelsRequest(t *testing.T, userID int, role int, rawQuery, host string) userModelsResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodGet,
		"/api/user/models"+rawQuery,
		nil,
	)
	if host != "" {
		ctx.Request.Host = host
	}
	ctx.Set("id", userID)
	ctx.Set("role", role)

	GetUserModels(ctx)

	var response userModelsResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	return response
}

func seedUserModelPermissionTest(t *testing.T, role int) (*model.User, string) {
	t.Helper()
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}))

	user := &model.User{
		Username: "group-model-user",
		Password: "x",
		Group:    "default",
		Role:     role,
	}
	require.NoError(t, db.Create(user).Error)
	internalGroup := "studio"
	require.NoError(t, db.Create(&model.Ability{
		Group:     internalGroup,
		Model:     "internal-image-model",
		ChannelId: 1,
		Enabled:   true,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "claude-vip",
		Model:     "claude-opus-4-6",
		ChannelId: 2,
		Enabled:   true,
	}).Error)
	return user, internalGroup
}

func TestGetUserModelsAdminCanUseEveryConfiguredGroup(t *testing.T) {
	user, internalGroup := seedUserModelPermissionTest(t, common.RoleAdminUser)

	require.Equal(
		t,
		[]string{"internal-image-model"},
		invokeGetUserModels(t, user.Id, common.RoleAdminUser, internalGroup),
	)
}

func TestGetUserModelsCommonUserCannotUseInternalGroup(t *testing.T) {
	user, internalGroup := seedUserModelPermissionTest(t, common.RoleCommonUser)

	require.Empty(
		t,
		invokeGetUserModels(t, user.Id, common.RoleCommonUser, internalGroup),
	)
}

func TestGetUserModelsConsumerUsesPublicCatalogOnly(t *testing.T) {
	user, internalGroup := seedUserModelPermissionTest(t, common.RoleAdminUser)
	user.Group = internalGroup
	require.NoError(t, model.DB.Save(user).Error)

	require.Equal(
		t,
		[]string{"internal-image-model"},
		invokeGetUserModels(t, user.Id, common.RoleAdminUser, internalGroup),
	)
	require.Empty(
		t,
		invokeGetUserModelsQuery(t, user.Id, common.RoleAdminUser, "?consumer=1&group="+internalGroup),
	)
	require.Equal(
		t,
		[]string{"claude-opus-4-6"},
		invokeGetUserModelsQuery(t, user.Id, common.RoleAdminUser, "?consumer=1"),
	)
	require.Equal(
		t,
		[]string{"claude-opus-4-6"},
		invokeGetUserModelsQuery(t, user.Id, common.RoleAdminUser, "?consumer=1&group=claude-vip"),
	)
	envelope := invokeGetUserModelsRequest(t, user.Id, common.RoleAdminUser, "?consumer=1", "")
	require.Equal(t, []string{"claude-opus-4-6"}, envelope.Data)
	require.Contains(t, envelope.Groups, "claude-vip")
	require.NotContains(t, envelope.Groups, internalGroup)
	require.Equal(t, []service.ConsumerChatRoute{
		{Model: "claude-opus-4-6", Group: "claude-vip"},
	}, envelope.Routes)
}

func TestGetUserModelsConsumerHonorsSpecialRestrictions(t *testing.T) {
	user, _ := seedUserModelPermissionTest(t, common.RoleCommonUser)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     "gpt-vip",
		Model:     "gpt-5.5",
		ChannelId: 3,
		Enabled:   true,
	}).Error)
	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previous := special.ReadAll()
	t.Cleanup(func() { special.Clear(); special.AddAll(previous) })
	special.Set(user.Group, map[string]string{"-:claude-vip": ""})

	envelope := invokeGetUserModelsRequest(t, user.Id, common.RoleCommonUser, "?consumer=1", "")
	require.Equal(t, []string{"gpt-5.5"}, envelope.Data)
	require.NotContains(t, envelope.Groups, "claude-vip")
	require.Empty(t, invokeGetUserModelsQuery(t, user.Id, common.RoleCommonUser, "?consumer=1&group=claude-vip"))
}

func TestGetUserModelsConsumerPinsGlobalHost(t *testing.T) {
	user, _ := seedUserModelPermissionTest(t, common.RoleAdminUser)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group:     service.GlobalUserGroup,
		Model:     "gpt-5.5",
		ChannelId: 9,
		Enabled:   true,
	}).Error)
	previous := setting.UserUsableGroups2JSONString()
	t.Cleanup(func() { require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(previous)) })

	envelope := invokeGetUserModelsRequest(t, user.Id, common.RoleAdminUser, "?consumer=1", "global.beefapi.com")
	require.Equal(t, []string{"gpt-5.5"}, envelope.Data)
	require.Equal(t, []service.ConsumerChatRoute{
		{Model: "gpt-5.5", Group: service.GlobalUserGroup},
	}, envelope.Routes)
	require.Len(t, envelope.Groups, 1)
	_, ok := envelope.Groups[service.GlobalUserGroup]
	require.True(t, ok)
}
