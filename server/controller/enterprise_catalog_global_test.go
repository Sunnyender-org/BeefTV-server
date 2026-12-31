package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestGetEnterpriseCatalogGlobalReturnsUSDAndSeparateETag(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevUSD := ratio_setting.GlobalUSDPricebook2JSONString()
	prevEnt := ratio_setting.EnterpriseCNYPricebookJSON()
	prevGroups := ratio_setting.GroupRatio2JSONString()
	prevSQLite, prevMySQL, prevPG, prevRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupMPSControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(prevUSD))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(prevEnt))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(prevGroups))
		model.RefreshPricing()
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = prevSQLite, prevMySQL, prevPG, prevRedis
	})

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"global":1,"企业":1}`))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"deepseek-v4.1-flash":{"mode":"token","input_usd":0.28,"output_usd":1.1}}`))
	baseURL := "https://example.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 901, Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.GlobalUSDPricebookGroup, Models: "deepseek-v4.1-flash",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group: ratio_setting.GlobalUSDPricebookGroup, Model: "deepseek-v4.1-flash", ChannelId: 901, Enabled: true,
	}).Error)
	model.RefreshPricing()

	router := gin.New()
	router.Use(func(c *gin.Context) {
		switch c.Request.Host {
		case "beeftv.ai":
			c.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketGlobal, Brand: "beeftv"})
		case "beeftv.cn":
			c.Set(middleware.SiteContextKey, service.SiteContext{Market: service.SiteMarketEnterprise, Brand: "beeftv"})
		default:
			c.Set(middleware.SiteContextKey, service.SiteContext{Market: "other"})
		}
		c.Next()
	})
	router.GET("/api/enterprise/catalog", GetEnterpriseCatalog)

	// 1. Global host returns HTTP 200 + USD + global ETag prefix.
	reqGlobal := httptest.NewRequest(http.MethodGet, "https://beeftv.ai/api/enterprise/catalog", nil)
	recGlobal := httptest.NewRecorder()
	router.ServeHTTP(recGlobal, reqGlobal)
	require.Equal(t, http.StatusOK, recGlobal.Code)
	var globalPayload struct {
		Success bool `json:"success"`
		Data    struct {
			Currency string                    `json:"currency"`
			Models   []GlobalUSDPublicPriceRow `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recGlobal.Body.Bytes(), &globalPayload))
	require.True(t, globalPayload.Success)
	require.Equal(t, "USD", globalPayload.Data.Currency)
	require.Len(t, globalPayload.Data.Models, 1)
	require.Equal(t, "deepseek-v4.1-flash", globalPayload.Data.Models[0].ModelName)
	require.Equal(t, 0.28, globalPayload.Data.Models[0].InputUSD)
	globalETag := recGlobal.Header().Get("ETag")
	require.True(t, strings.HasPrefix(globalETag, globalPriceETagPrefix), "unexpected global ETag: %s", globalETag)

	// 2. Enterprise host keeps HTTP 200 + CNY + enterprise ETag prefix.
	reqEnt := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/enterprise/catalog", nil)
	recEnt := httptest.NewRecorder()
	router.ServeHTTP(recEnt, reqEnt)
	require.Equal(t, http.StatusOK, recEnt.Code)
	var entPayload struct {
		Success bool `json:"success"`
		Data    struct {
			Currency string `json:"currency"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recEnt.Body.Bytes(), &entPayload))
	require.True(t, entPayload.Success)
	require.Equal(t, "CNY", entPayload.Data.Currency)
	entETag := recEnt.Header().Get("ETag")
	require.True(t, strings.HasPrefix(entETag, enterprisePriceETagPrefix), "unexpected enterprise ETag: %s", entETag)
	require.NotEqual(t, globalETag, entETag)

	// 3. Unknown market still returns 404.
	reqOther := httptest.NewRequest(http.MethodGet, "https://unknown.example/api/enterprise/catalog", nil)
	recOther := httptest.NewRecorder()
	router.ServeHTTP(recOther, reqOther)
	require.Equal(t, http.StatusNotFound, recOther.Code)
}
