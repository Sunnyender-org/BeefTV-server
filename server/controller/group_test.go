package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupGroupControllerTestDB 起一份独立 sqlite，注册 User 表足以让
// model.GetUserGroup 拿到 group 字段。
func setupGroupControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))

	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// seedGroupRatios 把 ratio_setting 的 GroupRatio map 重置成测试值，并把
// "用户可选" 表 (UserUsableGroups) 设置为只暴露 gpt-vip + claude-vip 两个
// 分组（模拟用户截图中的配置）。
func seedGroupRatios(t *testing.T) {
	t.Helper()

	rsJSON := `{
		"default": 1,
		"gpt-vip": 0.3,
		"claude-vip": 0.9,
		"claude-4-7": 2,
		"gemini": 1,
		"studio": 1
	}`
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(rsJSON))

	// 仅 gpt-vip / claude-vip 是 user_selectable
	usableJSON := `{
		"default": "默认分组",
		"gpt-vip": "gpt vip 分组",
		"claude-vip": "claude vip 分组"
	}`
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(usableJSON))
}

// invokeGetUserGroups 构造 gin.Context、写入 id+role，调 GetUserGroups
// 并解析 data 部分（map[name]map[ratio,desc]）。
func invokeGetUserGroups(t *testing.T, userID int, role int) (int, map[string]map[string]any) {
	return invokeGetUserGroupsQuery(t, userID, role, "")
}

func invokeGetUserGroupsQuery(t *testing.T, userID int, role int, rawQuery string) (int, map[string]map[string]any) {
	t.Helper()

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	path := "/api/user/self/groups"
	if rawQuery != "" {
		path += rawQuery
	}
	ctx.Request = httptest.NewRequest(http.MethodGet, path, nil)
	ctx.Set("id", userID)
	ctx.Set("role", role)

	GetUserGroups(ctx)

	var resp struct {
		Success bool                              `json:"success"`
		Message string                            `json:"message"`
		Data    map[string]map[string]interface{} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
	require.True(t, resp.Success, "response message: %s", resp.Message)
	out := make(map[string]map[string]any, len(resp.Data))
	for k, v := range resp.Data {
		out[k] = v
	}
	return rec.Code, out
}

func TestGetUserGroups_AdminSeesAllGroups(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)

	user := &model.User{Username: "admin", Password: "x", Group: "default", Role: common.RoleAdminUser}
	require.NoError(t, db.Create(user).Error)

	code, data := invokeGetUserGroups(t, user.Id, common.RoleAdminUser)
	assert.Equal(t, http.StatusOK, code)

	// 截图里的 5 个分组都应当对 admin 可见
	for _, g := range []string{"default", "gpt-vip", "claude-vip", "claude-4-7", "gemini", "studio"} {
		assert.Contains(t, data, g, "admin should see group %q", g)
	}
}

func TestGetUserGroups_CommonUserOnlySeesSelectable(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)

	user := &model.User{Username: "alice", Password: "x", Group: "default", Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)

	code, data := invokeGetUserGroups(t, user.Id, common.RoleCommonUser)
	assert.Equal(t, http.StatusOK, code)

	// 普通用户：能看到 default / gpt-vip / claude-vip（user_selectable + 自身分组）
	assert.Contains(t, data, "default")
	assert.Contains(t, data, "gpt-vip")
	assert.Contains(t, data, "claude-vip")
	// 不能看到内部分组
	assert.NotContains(t, data, "claude-4-7", "common user must not see admin-only group")
	assert.NotContains(t, data, "gemini")
	assert.NotContains(t, data, "studio")
}

func TestGetUserGroups_RootSeesAll(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)

	user := &model.User{Username: "root", Password: "x", Group: "default", Role: common.RoleRootUser}
	require.NoError(t, db.Create(user).Error)

	_, data := invokeGetUserGroups(t, user.Id, common.RoleRootUser)
	for _, g := range []string{"default", "gpt-vip", "claude-vip", "claude-4-7", "gemini", "studio"} {
		assert.Contains(t, data, g, "root should see group %q", g)
	}
}

func TestGetUserGroups_AutoOnlyExposedWhenConfigured(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t) // usable 里没有 auto

	user := &model.User{Username: "alice", Password: "x", Group: "default", Role: common.RoleAdminUser}
	require.NoError(t, db.Create(user).Error)

	_, data := invokeGetUserGroups(t, user.Id, common.RoleAdminUser)
	assert.NotContains(t, data, "auto", "auto should be absent when not configured in user_usable_groups")

	// 配上 auto 后再请求：admin 应能看到
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{
		"default": "默认分组",
		"gpt-vip": "gpt vip 分组",
		"auto": "自动分组"
	}`))
	_, data2 := invokeGetUserGroups(t, user.Id, common.RoleAdminUser)
	assert.Contains(t, data2, "auto")
}

func TestGetUserGroups_ConsumerHidesAdminAndUnpublishedPools(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)

	admin := &model.User{Username: "admin-chat", Password: "x", Group: "studio", Role: common.RoleAdminUser}
	require.NoError(t, db.Create(admin).Error)

	code, data := invokeGetUserGroupsQuery(t, admin.Id, common.RoleAdminUser, "?consumer=1")
	assert.Equal(t, http.StatusOK, code)
	assert.Contains(t, data, "default")
	assert.Contains(t, data, "gpt-vip")
	assert.Contains(t, data, "claude-vip")
	assert.NotContains(t, data, "studio")
	assert.NotContains(t, data, "claude-4-7")
	assert.NotContains(t, data, "gemini")

	_, power := invokeGetUserGroups(t, admin.Id, common.RoleAdminUser)
	assert.Contains(t, power, "studio")
}

func TestGetUserGroups_ConsumerHonorsSpecialRestrictions(t *testing.T) {
	db := setupGroupControllerTestDB(t)
	seedGroupRatios(t)

	user := &model.User{Username: "restricted", Password: "x", Group: "default", Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	special := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup
	previous := special.ReadAll()
	t.Cleanup(func() { special.Clear(); special.AddAll(previous) })
	special.Set("default", map[string]string{"-:claude-vip": ""})

	_, data := invokeGetUserGroupsQuery(t, user.Id, common.RoleCommonUser, "?consumer=1")
	assert.NotContains(t, data, "claude-vip")
	assert.Contains(t, data, "gpt-vip")
	assert.NotContains(t, data, "studio")
}

func TestGetGroupsAlwaysIncludesInternalGlobalGroupForChannelAdmin(t *testing.T) {
	previous := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previous)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/group/", nil)
	GetGroups(ctx)

	var response struct {
		Success bool     `json:"success"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Contains(t, response.Data, ratio_setting.GlobalUSDPricebookGroup)
	require.Equal(t, []string{"default", "global", "vip"}, response.Data)
}
