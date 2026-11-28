package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperienceBootstrapIsAuthenticatedAndIgnoresBrowserRoutingGuesses(t *testing.T) {
	db, engine, user, cookies := setupOnlineExperienceBootstrapRouteTest(t, true)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{
		Mode:           operation_setting.OnlineExperienceModeOff,
		RolloutVersion: "route-default-off",
	})

	seedOnlineExperienceRouteChannel(t, db, 1, constant.ChannelTypeChatGPTWeb, "gpt-image-member", "member")
	seedOnlineExperienceRouteChannel(t, db, 2, constant.ChannelTypeChatGPTWeb, "gpt-image-staff", "staff-only")

	unauthorized := httptest.NewRecorder()
	engine.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/online/bootstrap", nil))
	require.Equal(t, http.StatusUnauthorized, unauthorized.Code)

	request := httptest.NewRequest(
		http.MethodGet,
		"/api/online/bootstrap?surface=v3&group=staff-only&channel_id=2",
		nil,
	)
	request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
	for _, sessionCookie := range cookies {
		request.AddCookie(sessionCookie)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Equal(t, "private, no-store", recorder.Header().Get("Cache-Control"))
	require.Contains(t, recorder.Header().Values("Vary"), "Cookie, New-Api-User")
	var response onlineExperienceBootstrapEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, service.OnlineExperienceSurfaceLegacy, response.Data.Surface)
	require.Equal(t, "route-default-off", response.Data.RolloutVersion)
	require.Equal(t, []dto.OnlineExperienceCapability{
		{Model: "gpt-image-member", Group: "member", Operations: []string{"generate", "edit"}, MaxReferenceImages: common.GetPointer(4)},
	}, response.Data.Capabilities)
}

func TestOnlineExperienceBootstrapCapabilityFailureFailsClosedToLegacy(t *testing.T) {
	_, engine, user, cookies := setupOnlineExperienceBootstrapRouteTest(t, false)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{
		Mode:           operation_setting.OnlineExperienceModeOn,
		RolloutVersion: "route-failure",
	})

	request := httptest.NewRequest(http.MethodGet, "/api/online/bootstrap", nil)
	request.Header.Set("New-Api-User", strconv.Itoa(user.Id))
	for _, sessionCookie := range cookies {
		request.AddCookie(sessionCookie)
	}
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response onlineExperienceBootstrapEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, service.OnlineExperienceSurfaceLegacy, response.Data.Surface)
	require.Equal(t, "route-failure", response.Data.RolloutVersion)
	require.Empty(t, response.Data.Capabilities)
}

type onlineExperienceBootstrapEnvelope struct {
	Success bool `json:"success"`
	Data    struct {
		Surface        string                           `json:"surface"`
		RolloutVersion string                           `json:"rollout_version"`
		Capabilities   []dto.OnlineExperienceCapability `json:"capabilities"`
	} `json:"data"`
}

func setupOnlineExperienceBootstrapRouteTest(t *testing.T, migrateCapabilityTables bool) (*gorm.DB, *gin.Engine, *model.User, []*http.Cookie) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousUsingSQLite := common.UsingSQLite
	previousUsingMySQL := common.UsingMySQL
	previousUsingPostgreSQL := common.UsingPostgreSQL
	previousRedisEnabled := common.RedisEnabled
	previousMemoryCacheEnabled := common.MemoryCacheEnabled
	previousGlobalAPIRateLimitEnabled := common.GlobalApiRateLimitEnable
	previousGroups := setting.UserUsableGroups2JSONString()

	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	common.GlobalApiRateLimitEnable = false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member"}`))

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}))
	if migrateCapabilityTables {
		require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	}

	user := &model.User{
		Username: "online-bootstrap-user",
		Password: "password",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "member",
	}
	require.NoError(t, db.Create(user).Error)

	engine := gin.New()
	store := cookie.NewStore([]byte("online-experience-bootstrap-route-secret"))
	engine.Use(sessions.Sessions("session", store))
	engine.GET("/set-session", func(c *gin.Context) {
		session := sessions.Default(c)
		session.Set("id", user.Id)
		session.Set("username", user.Username)
		session.Set("role", user.Role)
		session.Set("status", user.Status)
		session.Set("group", user.Group)
		require.NoError(t, session.Save())
		c.Status(http.StatusNoContent)
	})
	SetApiRouter(engine)

	loginRecorder := httptest.NewRecorder()
	engine.ServeHTTP(loginRecorder, httptest.NewRequest(http.MethodGet, "/set-session", nil))
	require.Equal(t, http.StatusNoContent, loginRecorder.Code)
	require.NotEmpty(t, loginRecorder.Result().Cookies())

	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.UsingSQLite = previousUsingSQLite
		common.UsingMySQL = previousUsingMySQL
		common.UsingPostgreSQL = previousUsingPostgreSQL
		common.RedisEnabled = previousRedisEnabled
		common.MemoryCacheEnabled = previousMemoryCacheEnabled
		common.GlobalApiRateLimitEnable = previousGlobalAPIRateLimitEnabled
		_ = setting.UpdateUserUsableGroupsByJSONString(previousGroups)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	return db, engine, user, loginRecorder.Result().Cookies()
}

func seedOnlineExperienceRouteChannel(t *testing.T, db *gorm.DB, id, channelType int, modelName, group string) {
	t.Helper()
	channel := &model.Channel{
		Id:     id,
		Type:   channelType,
		Key:    "test-key",
		Name:   modelName,
		Status: common.ChannelStatusEnabled,
		Models: modelName,
		Group:  group,
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
	}).Error)
}

func restoreOnlineExperienceRouteSetting(t *testing.T, next operation_setting.OnlineExperienceSetting) {
	t.Helper()
	previous := operation_setting.GetOnlineExperienceSettingSnapshot()
	require.NoError(t, applyOnlineExperienceRouteSetting(next))
	t.Cleanup(func() {
		require.NoError(t, applyOnlineExperienceRouteSetting(previous))
	})
}

func applyOnlineExperienceRouteSetting(next operation_setting.OnlineExperienceSetting) error {
	values, err := config.ConfigToMap(&next)
	if err != nil {
		return err
	}
	if err := config.UpdateConfigFromMap(config.GlobalConfig.Get("online_experience_setting"), values); err != nil {
		return err
	}
	operation_setting.RefreshOnlineExperienceSettingSnapshot()
	return nil
}
