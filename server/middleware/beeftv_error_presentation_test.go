package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBeefTVDistributorTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if err := i18n.Init(); err != nil {
		t.Fatalf("failed to initialize i18n: %v", err)
	}

	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	if err := ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"gpt-plus":1,"gpt-vip":2,"studio":1,"claude 特惠":1.5}`); err != nil {
		t.Fatalf("failed to seed group ratios: %v", err)
	}
	if err := setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","gpt-plus":"GPT Plus","gpt-vip":"GPT VIP","claude 特惠":"Claude 特惠"}`); err != nil {
		t.Fatalf("failed to seed usable groups: %v", err)
	}

	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	if err := db.AutoMigrate(&model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.Channel{}, &model.Ability{}); err != nil {
		t.Fatalf("failed to migrate distributor tables: %v", err)
	}
	t.Cleanup(func() {
		_ = setting.UpdateUserUsableGroupsByJSONString(`{"default":"默认分组","vip":"vip分组"}`)
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestBeefTVDistributorUnavailableResponse(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	const targetModel = "test-unavailable-model"
	require.NoError(t, db.Create(&model.Channel{
		Id:     91,
		Type:   constant.ChannelTypeOpenAI,
		Key:    "test-openai-key",
		Status: common.ChannelStatusEnabled,
		Name:   "unavailable-target",
		Models: targetModel,
		Group:  "gpt-plus",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     "gpt-plus",
		Model:     targetModel,
		ChannelId: 91,
		Enabled:   false,
		Weight:    1,
	}).Error)

	for _, brand := range []string{"beeftv", ""} {
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set("site_brand", brand)
			i18n.PinLang(c, "zh-CN")
			c.Set(common.RequestIdKey, "req-test-3")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "gpt-plus")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "gpt-plus")
		}, Distribute())
		router.POST("/v1/responses", func(c *gin.Context) { t.Fatal("unavailable request must not reach upstream") })
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(`{"model":"`+targetModel+`","input":"hello"}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `"code":"model_not_found"`)
		if brand == "beeftv" {
			for _, text := range []string{"gpt-plus", "distributor", "渠道", "分组"} {
				require.NotContains(t, w.Body.String(), text)
			}
			require.Contains(t, w.Body.String(), "服务暂时不可用")
			require.Contains(t, w.Body.String(), "请求编号: req-test-3")
		} else {
			require.Contains(t, w.Body.String(), "gpt-plus")
			require.Contains(t, w.Body.String(), "distributor")
		}
	}
}

func TestBeefTVCapabilityResponseRetainsCode(t *testing.T) {
	for _, brand := range []string{"beeftv", ""} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(""))
		c.Set("site_brand", brand)
		i18n.PinLang(c, "zh-CN")
		message := channelCapabilityUnavailableMessage(c, service.ChannelCapabilityXSearch, "private-group", "grok-test")
		abortWithOpenAiMessage(c, http.StatusBadRequest, message, types.ErrorCodeInvalidRequest)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Contains(t, w.Body.String(), `"code":"invalid_request"`)
		require.Contains(t, w.Body.String(), "grok-test")
		if brand == "beeftv" {
			require.NotContains(t, w.Body.String(), "private-group")
			require.NotContains(t, w.Body.String(), "渠道")
		} else {
			require.Contains(t, w.Body.String(), "private-group")
		}
	}
}
