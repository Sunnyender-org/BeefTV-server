package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setTokenSettingForTest(t *testing.T, externalAPIDisabled, manualCreationDisabled bool) {
	t.Helper()
	prev := operation_setting.GetTokenSettingSnapshot()
	t.Cleanup(func() {
		require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
			"external_api_disabled":          fmt.Sprintf("%t", prev.ExternalAPIDisabled),
			"manual_token_creation_disabled": fmt.Sprintf("%t", prev.ManualTokenCreationDisabled),
		}))
		operation_setting.RefreshTokenSettingSnapshot()
	})
	require.NoError(t, config.UpdateConfigFromMap(config.GlobalConfig.Get("token_setting"), map[string]string{
		"external_api_disabled":          fmt.Sprintf("%t", externalAPIDisabled),
		"manual_token_creation_disabled": fmt.Sprintf("%t", manualCreationDisabled),
	}))
	operation_setting.RefreshTokenSettingSnapshot()
}

func setupExternalAPIControlsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	gin.SetMode(gin.TestMode)

	prevDB, prevLogDB := model.DB, model.LOG_DB
	prevSQLite, prevMySQL, prevPG, prevRedis, prevMem := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled, common.MemoryCacheEnabled
	prevBook := ratio_setting.EnterpriseCNYPricebookJSON()
	prevGroups := ratio_setting.GroupRatio2JSONString()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled, common.MemoryCacheEnabled = true, false, false, false, true
	require.NoError(t, db.AutoMigrate(
		&model.Option{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{},
		&model.UserWallet{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{},
		&model.Task{}, &model.ImageSubmission{},
	))
	t.Cleanup(func() {
		_ = db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error
		_ = db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Channel{}).Error
		model.RefreshPricing()
		_ = ratio_setting.UpdateEnterpriseCNYPricebook(prevBook)
		_ = ratio_setting.UpdateGroupRatioByJSONString(prevGroups)
		model.DB, model.LOG_DB = prevDB, prevLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled, common.MemoryCacheEnabled = prevSQLite, prevMySQL, prevPG, prevRedis, prevMem
		if prevMem && prevDB != nil {
			model.InitChannelCache()
		}
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestExternalAPIControlsChannelRoutingAndModelFiltering(t *testing.T) {
	db := setupExternalAPIControlsTestDB(t)
	setTokenSettingForTest(t, false, false)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))
	zero := 0.0
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"volc-restricted-model": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"dual-channel-model":    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	baseURL := "https://ark.ap-southeast.bytepluses.com"
	restrictedSetting := `{"external_api_disabled":true}`
	pHigh, pLow := int64(100), int64(10)
	weight := uint(1)

	require.NoError(t, db.Create(&model.Channel{
		Id: 301, Name: "volc-product-only", Type: constant.ChannelTypeVolcEngine, BaseURL: &baseURL,
		Status: common.ChannelStatusEnabled, Group: ratio_setting.EnterpriseBillingGroup,
		Models: "volc-restricted-model,dual-channel-model", Setting: &restrictedSetting, Priority: &pHigh, Weight: &weight,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 302, Name: "open-api-channel", Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL,
		Status: common.ChannelStatusEnabled, Group: ratio_setting.EnterpriseBillingGroup,
		Models: "dual-channel-model", Priority: &pLow, Weight: &weight,
	}).Error)
	for _, ab := range []model.Ability{
		{ChannelId: 301, Group: ratio_setting.EnterpriseBillingGroup, Model: "volc-restricted-model", Enabled: true, Priority: &pHigh, Weight: weight},
		{ChannelId: 301, Group: ratio_setting.EnterpriseBillingGroup, Model: "dual-channel-model", Enabled: true, Priority: &pHigh, Weight: weight},
		{ChannelId: 302, Group: ratio_setting.EnterpriseBillingGroup, Model: "dual-channel-model", Enabled: true, Priority: &pLow, Weight: weight},
	} {
		require.NoError(t, db.Create(&ab).Error)
	}
	model.InitChannelCache()
	model.RefreshPricing()

	user := &model.User{Username: "api-control-user", Password: "pw", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Quota: 100000}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)

	manualToken := &model.Token{UserId: user.Id, Key: "manualextkey1234567890", Name: "Manual Key", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(manualToken).Error)
	desktopToken := &model.Token{UserId: user.Id, Key: "desktopkey123456789012", Name: "BeefTV Desktop", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(desktopToken).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "desktop-hash-1", UserCode: "ABCD-EFGH", ClientId: model.DesktopAuthBeefTVClientID,
		UserId: user.Id, TokenId: desktopToken.Id,
		Status: model.DesktopAuthStatusConsumed, ExpiresTime: time.Now().Add(time.Hour).Unix(),
	}).Error)

	require.True(t, model.IsBeefTVDesktopManagedTokenID(desktopToken.Id))
	require.False(t, model.IsBeefTVDesktopManagedTokenID(manualToken.Id))

	r := gin.New()
	r.Use(middleware.SiteContext())
	r.GET("/v1/models", func(c *gin.Context) {
		if strings.TrimSpace(c.GetHeader("Authorization")) == "" {
			ListPublicModels(c)
			return
		}
		middleware.TokenAuth()(c)
		if c.IsAborted() {
			return
		}
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	r.GET("/v1/models/:model", middleware.TokenAuth(), func(c *gin.Context) {
		RetrieveModel(c, constant.ChannelTypeOpenAI)
	})
	r.GET("/v1beta/models", middleware.TokenAuth(), func(c *gin.Context) {
		ListModels(c, constant.ChannelTypeGemini)
	})
	r.GET("/v1/video-models", middleware.TokenAuth(), ListVideoModels)
	r.GET("/api/enterprise/catalog", GetEnterpriseCatalog)
	r.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"channel_id": c.GetInt("channel_id")})
	})
	r.POST("/v1/tools/search", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	r.GET("/v1/videos/:task_id", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"task_id": c.Param("task_id")})
	})
	r.POST("/v1/videos/:video_id/remix", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"remix": c.Param("video_id")})
	})
	r.POST("/pg/chat/completions", func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("role", user.Role)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, ratio_setting.EnterpriseBillingGroup)
		common.SetContextKey(c, constant.ContextKeyUserGroup, ratio_setting.EnterpriseBillingGroup)
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"channel_id": c.GetInt("channel_id")})
	})

	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://beeftv.cn"+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer sk-"+key)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Model restricted to product-only channel: manual key gets 403, desktop key & playground get channel 301.
	rec := call(http.MethodPost, "/v1/chat/completions", manualToken.Key, `{"model":"volc-restricted-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "BeefTV 产品内使用")

	rec = call(http.MethodPost, "/v1/chat/completions", desktopToken.Key, `{"model":"volc-restricted-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"channel_id":301`)

	rec = call(http.MethodPost, "/pg/chat/completions", "", `{"model":"volc-restricted-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"channel_id":301`)

	// 2. Dual-channel model: manual key skips 301 and routes to 302; desktop key takes higher-priority 301.
	rec = call(http.MethodPost, "/v1/chat/completions", manualToken.Key, `{"model":"dual-channel-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"channel_id":302`)

	rec = call(http.MethodPost, "/v1/chat/completions", desktopToken.Key, `{"model":"dual-channel-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"channel_id":301`)

	// 3. /v1/models hides product-only model from manual key, keeps it for desktop key and anonymous public catalog.
	extractModelIDs := func(rec *httptest.ResponseRecorder) []string {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var payload struct {
			Data []dto.OpenAIModels `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &payload))
		ids := make([]string, 0, len(payload.Data))
		for _, item := range payload.Data {
			ids = append(ids, item.Id)
		}
		return ids
	}
	manualModels := extractModelIDs(call(http.MethodGet, "/v1/models", manualToken.Key, ""))
	require.NotContains(t, manualModels, "volc-restricted-model")
	require.Contains(t, manualModels, "dual-channel-model")

	desktopModels := extractModelIDs(call(http.MethodGet, "/v1/models", desktopToken.Key, ""))
	require.Contains(t, desktopModels, "volc-restricted-model")
	require.Contains(t, desktopModels, "dual-channel-model")

	publicModels := extractModelIDs(call(http.MethodGet, "/v1/models", "", ""))
	require.Contains(t, publicModels, "volc-restricted-model")
	require.Contains(t, publicModels, "dual-channel-model")

	require.Equal(t, http.StatusNotFound, call(http.MethodGet, "/v1/models/volc-restricted-model", manualToken.Key, "").Code)
	require.Equal(t, http.StatusOK, call(http.MethodGet, "/v1/models/volc-restricted-model", desktopToken.Key, "").Code)

	extractGeminiModelNames := func(rec *httptest.ResponseRecorder) []string {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var payload struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &payload))
		names := make([]string, 0, len(payload.Models))
		for _, item := range payload.Models {
			names = append(names, item.Name)
		}
		return names
	}
	manualGemini := extractGeminiModelNames(call(http.MethodGet, "/v1beta/models", manualToken.Key, ""))
	require.NotContains(t, manualGemini, "volc-restricted-model")
	require.Contains(t, manualGemini, "dual-channel-model")
	desktopGemini := extractGeminiModelNames(call(http.MethodGet, "/v1beta/models", desktopToken.Key, ""))
	require.Contains(t, desktopGemini, "volc-restricted-model")

	// 4. Global pause: blocks manual key across all submit/tool/remix routes and empties /v1/models + /v1beta/models + /v1/video-models,
	// while still allowing read-only task polling, anonymous /v1/models, /api/enterprise/catalog, and BeefTV desktop-managed keys.
	setTokenSettingForTest(t, true, false)

	rec = call(http.MethodPost, "/v1/chat/completions", manualToken.Key, `{"model":"dual-channel-model","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "已暂停外部 API Key 调用")

	rec = call(http.MethodPost, "/v1/videos/vid_existing_1/remix", manualToken.Key, `{"prompt":"remix me"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "已暂停外部 API Key 调用")

	rec = call(http.MethodPost, "/v1/tools/search", manualToken.Key, `{"query":"beeftv"}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// In-flight task status read stays allowed for manual key!
	rec = call(http.MethodGet, "/v1/videos/task_existing_1", manualToken.Key, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Manual key sees empty /v1/models, /v1beta/models, and /v1/video-models;
	// anonymous /v1/models, /api/enterprise/catalog, and desktop key stay intact.
	require.Empty(t, extractModelIDs(call(http.MethodGet, "/v1/models", manualToken.Key, "")))
	require.Empty(t, extractGeminiModelNames(call(http.MethodGet, "/v1beta/models", manualToken.Key, "")))
	videoRec := call(http.MethodGet, "/v1/video-models", manualToken.Key, "")
	require.Equal(t, http.StatusOK, videoRec.Code, videoRec.Body.String())
	var videoPayload struct {
		Data struct {
			Models []any `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(videoRec.Body.Bytes(), &videoPayload))
	require.Empty(t, videoPayload.Data.Models)

	publicUnderPause := extractModelIDs(call(http.MethodGet, "/v1/models", "", ""))
	require.Contains(t, publicUnderPause, "volc-restricted-model")
	require.Contains(t, publicUnderPause, "dual-channel-model")

	catalogRec := call(http.MethodGet, "/api/enterprise/catalog", "", "")
	require.Equal(t, http.StatusOK, catalogRec.Code, catalogRec.Body.String())
	require.NotEmpty(t, catalogRec.Header().Get("ETag"))
	require.Contains(t, catalogRec.Body.String(), "volc-restricted-model")

	require.Contains(t, extractModelIDs(call(http.MethodGet, "/v1/models", desktopToken.Key, "")), "volc-restricted-model")
	require.Equal(t, http.StatusOK, call(http.MethodPost, "/v1/chat/completions", desktopToken.Key, `{"model":"dual-channel-model","messages":[{"role":"user","content":"hi"}]}`).Code)
	require.Equal(t, http.StatusOK, call(http.MethodPost, "/v1/videos/vid_existing_1/remix", desktopToken.Key, `{"prompt":"remix me"}`).Code)
	require.Equal(t, http.StatusOK, call(http.MethodPost, "/v1/tools/search", desktopToken.Key, `{"query":"beeftv"}`).Code)
}

func TestExternalAPIControlsRemixPresetsMediaImageAndSyncImageGuard(t *testing.T) {
	db := setupExternalAPIControlsTestDB(t)
	setTokenSettingForTest(t, false, false)
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")

	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))
	zero := 0.0
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"restricted-image-model":   {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		constant.KlingV4VideoModel: {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	upstreamHits := 0
	klingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"data":[]}`))
	}))
	defer klingUpstream.Close()

	restrictedSetting := `{"external_api_disabled":true}`
	pHigh := int64(100)
	weight := uint(1)
	klingURL := klingUpstream.URL
	imgURL := "https://img.example.invalid"

	require.NoError(t, db.Create(&model.Channel{
		Id: 501, Name: "kling-product-only", Type: constant.ChannelTypeKlingV4, Key: "kling-secret-key",
		BaseURL: &klingURL, Status: common.ChannelStatusEnabled, Group: ratio_setting.EnterpriseBillingGroup,
		Models: constant.KlingV4VideoModel, Setting: &restrictedSetting, Priority: &pHigh, Weight: &weight,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 502, Name: "img-product-only", Type: constant.ChannelTypeOpenAI, Key: "img-secret-key",
		BaseURL: &imgURL, Status: common.ChannelStatusEnabled, Group: ratio_setting.EnterpriseBillingGroup,
		Models: "restricted-image-model", Setting: &restrictedSetting, Priority: &pHigh, Weight: &weight,
	}).Error)
	for _, ab := range []model.Ability{
		{ChannelId: 501, Group: ratio_setting.EnterpriseBillingGroup, Model: constant.KlingV4VideoModel, Enabled: true, Priority: &pHigh, Weight: weight},
		{ChannelId: 502, Group: ratio_setting.EnterpriseBillingGroup, Model: "restricted-image-model", Enabled: true, Priority: &pHigh, Weight: weight},
	} {
		require.NoError(t, db.Create(&ab).Error)
	}
	model.InitChannelCache()
	model.RefreshPricing()

	user := &model.User{Username: "guard-user", Password: "pw", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Quota: 100000, AffCode: "aff-g1"}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)

	manualToken := &model.Token{UserId: user.Id, Key: "manualguardkey12345678", Name: "Manual Key", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(manualToken).Error)
	desktopToken := &model.Token{UserId: user.Id, Key: "desktopguardkey1234567", Name: "BeefTV Desktop", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(desktopToken).Error)
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: "desktop-guard-hash", UserCode: "WXYZ-1234", ClientId: model.DesktopAuthBeefTVClientID,
		UserId: user.Id, TokenId: desktopToken.Id,
		Status: model.DesktopAuthStatusConsumed, ExpiresTime: time.Now().Add(time.Hour).Unix(),
	}).Error)

	// Origin task pinned to product-only channel 501.
	originTask := &model.Task{
		TaskID: "task_origin_501", UserId: user.Id, ChannelId: 501,
		Platform: constant.TaskPlatform(fmt.Sprintf("%d", constant.ChannelTypeKlingV4)), Status: model.TaskStatusSuccess,
		SiteMarket:  model.WalletMarketEnterprise,
		Properties:  model.Properties{OriginModelName: constant.KlingV4VideoModel},
		PrivateData: model.TaskPrivateData{WalletMarket: model.WalletMarketEnterprise},
		Data:        json.RawMessage(`{"id":"up_501","model":"kling-v4"}`),
	}
	require.NoError(t, db.Create(originTask).Error)

	// B1: ResolveOriginTask blocks external manual key on product-only origin channel, allows desktop key.
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos/task_origin_501/remix", strings.NewReader(`{"prompt":"remix"}`))
		c.Params = gin.Params{{Key: "video_id", Value: "task_origin_501"}}
		service.ApplyTokenCallerContext(c, manualToken.Id)
		info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}, UserId: user.Id, WalletMarket: model.WalletMarketEnterprise}
		taskErr := relay.ResolveOriginTask(c, info)
		require.NotNil(t, taskErr)
		require.Equal(t, http.StatusForbidden, taskErr.StatusCode)
		require.True(t, c.GetBool(service.VideoSubmissionReleaseClaimKey))
	}
	{
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/videos/task_origin_501/remix", strings.NewReader(`{"prompt":"remix"}`))
		c.Params = gin.Params{{Key: "video_id", Value: "task_origin_501"}}
		service.ApplyTokenCallerContext(c, desktopToken.Id)
		info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}, UserId: user.Id, WalletMarket: model.WalletMarketEnterprise}
		taskErr := relay.ResolveOriginTask(c, info)
		require.Nil(t, taskErr)
		lockedCh, ok := info.LockedChannel.(*model.Channel)
		require.True(t, ok)
		require.NotNil(t, lockedCh)
		require.Equal(t, 501, lockedCh.Id)
	}

	// B3: /v1/kling/presets/elements blocked with 403 for external manual key without hitting upstream; desktop key succeeds.
	klingRouter := gin.New()
	klingRouter.Use(middleware.SiteContext())
	klingGroup := klingRouter.Group("/v1/kling/presets", middleware.TokenAuth(), middleware.BlockExternalAPIWhenGloballyDisabled())
	klingGroup.GET("/elements", ListKlingPresetElements)
	klingGroup.GET("/voices", ListKlingPresetVoices)

	req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/kling/presets/elements", nil)
	req.Header.Set("Authorization", "Bearer sk-"+manualToken.Key)
	rec := httptest.NewRecorder()
	klingRouter.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Zero(t, upstreamHits, "blocked external key must not hit upstream Kling server")

	deskReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/kling/presets/elements", nil)
	deskReq.Header.Set("Authorization", "Bearer sk-"+desktopToken.Key)
	deskRec := httptest.NewRecorder()
	klingRouter.ServeHTTP(deskRec, deskReq)
	require.Equal(t, http.StatusOK, deskRec.Code, deskRec.Body.String())
	require.Equal(t, 1, upstreamHits)

	// B5: Managed POST /v1/media/tasks (media_type: "image", async: true) returns HTTP 403 directly (not 202) and releases claim.
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(t.TempDir() + "/pending"))
	t.Cleanup(service.SetArtifactObjectStoreForTest(service.NewLocalObjectStore(t.TempDir())))
	var dispatchedCount int
	dispatcher := service.NewManagedImageAsyncDispatcher(
		middleware.MediaTaskRelayInput(),
		middleware.Distribute(),
		func(c *gin.Context) {
			dispatchedCount++
			c.JSON(http.StatusOK, gin.H{"ok": true})
		},
	)
	mediaRouter := gin.New()
	mediaRouter.Use(middleware.RequestId(), middleware.SiteContext())
	mediaRouter.POST("/v1/media/tasks",
		middleware.MediaTaskEnvelope(),
		middleware.TokenAuth(),
		middleware.MediaTaskSubmissionGuard(dispatcher),
		middleware.MediaTaskRelayInput(),
		middleware.Distribute(),
		func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		},
	)
	mediaRouter.POST("/v1/images/generations",
		middleware.TokenAuth(),
		middleware.ImageSubmissionGuard(),
		middleware.Distribute(),
		func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true})
		},
	)

	imgTaskBody := `{"media_type":"image","operation":"generate","task_ref":"mtask_img_blocked_1","model":"restricted-image-model","async":true,"input":{"prompt":"hello"}}`
	imgReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/media/tasks", strings.NewReader(imgTaskBody))
	imgReq.Header.Set("Content-Type", "application/json")
	imgReq.Header.Set("Authorization", "Bearer sk-"+manualToken.Key)
	imgRec := httptest.NewRecorder()
	mediaRouter.ServeHTTP(imgRec, imgReq)
	require.Equal(t, http.StatusForbidden, imgRec.Code, imgRec.Body.String())
	require.Zero(t, dispatchedCount, "blocked managed image task must not dispatch async goroutine")
	var claimCount int64
	require.NoError(t, db.Model(&model.ImageSubmission{}).Count(&claimCount).Error)
	require.Zero(t, claimCount, "blocked managed image task must release ImageSubmission claim")

	// B5: Sync POST /v1/images/generations with Idempotency-Key returns 403 and releases ImageSubmission claim.
	syncReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/generations", strings.NewReader(`{"model":"restricted-image-model","prompt":"hello"}`))
	syncReq.Header.Set("Content-Type", "application/json")
	syncReq.Header.Set("Authorization", "Bearer sk-"+manualToken.Key)
	syncReq.Header.Set("Idempotency-Key", "idem-img-blocked-1")
	syncRec := httptest.NewRecorder()
	mediaRouter.ServeHTTP(syncRec, syncReq)
	require.Equal(t, http.StatusForbidden, syncRec.Code, syncRec.Body.String())
	require.NoError(t, db.Model(&model.ImageSubmission{}).Count(&claimCount).Error)
	require.Zero(t, claimCount, "blocked sync image request must release ImageSubmission claim instead of poisoning Idempotency-Key")
}

func TestManualTokenCreationDisabledAndBatchChannelToggle(t *testing.T) {
	db := setupExternalAPIControlsTestDB(t)
	setTokenSettingForTest(t, false, true)

	user := &model.User{Username: "token-create-user", Password: "pw", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "aff-u1"}
	admin := &model.User{Username: "token-create-admin", Password: "pw", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleAdminUser, AffCode: "aff-a1"}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(admin).Error)

	r := gin.New()
	r.Use(middleware.SiteContext())
	r.POST("/api/token/user", func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("role", user.Role)
		AddToken(c)
	})
	r.POST("/api/token/admin", func(c *gin.Context) {
		c.Set("id", admin.Id)
		c.Set("role", admin.Role)
		AddToken(c)
	})
	r.POST("/api/channel/batch/external_api", BatchSetChannelExternalAPIDisabled)

	// Non-admin blocked from creating manual key when manual_token_creation_disabled=true.
	req := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/token/user", strings.NewReader(`{"name":"test-key","unlimited_quota":true,"expired_time":-1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "已暂停创建新的外部 API Key")

	// Admin still allowed to create key.
	adminReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/token/admin", strings.NewReader(`{"name":"admin-key","unlimited_quota":true,"expired_time":-1}`))
	adminReq.Header.Set("Content-Type", "application/json")
	adminRec := httptest.NewRecorder()
	r.ServeHTTP(adminRec, adminReq)
	require.Equal(t, http.StatusOK, adminRec.Code, adminRec.Body.String())
	require.Contains(t, adminRec.Body.String(), `"success":true`)

	// Batch toggle preserves existing channel setting fields cleanly.
	existing := `{"auto_test_disabled":true,"media_delivery_mode":"direct","proxy":"http://proxy.internal:8080"}`
	require.NoError(t, db.Create(&model.Channel{Id: 401, Name: "ch-1", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o", Setting: &existing}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 402, Name: "ch-2", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-4o"}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 401, Group: "default", Model: "gpt-4o", Enabled: true}).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 402, Group: "default", Model: "gpt-4o", Enabled: true}).Error)

	// Missing boolean rejected with 400.
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/channel/batch/external_api", bytes.NewBufferString(`{"ids":[401,402]}`))
	badReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)

	// Disable external API on both channels (and verify idempotent second call succeeds).
	for i := 0; i < 2; i++ {
		disableRec := httptest.NewRecorder()
		disableReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/channel/batch/external_api", bytes.NewBufferString(`{"ids":[401,402],"external_api_disabled":true}`))
		disableReq.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(disableRec, disableReq)
		require.Equal(t, http.StatusOK, disableRec.Code, disableRec.Body.String())
	}

	ch1, err := model.GetChannelById(401, true)
	require.NoError(t, err)
	require.True(t, ch1.GetSetting().IsExternalAPIDisabled())
	require.True(t, ch1.GetSetting().AutoTestDisabled)
	require.Equal(t, "direct", ch1.GetSetting().MediaDeliveryMode)
	require.Equal(t, "http://proxy.internal:8080", ch1.GetSetting().Proxy)

	ch2, err := model.GetChannelById(402, true)
	require.NoError(t, err)
	require.True(t, ch2.GetSetting().IsExternalAPIDisabled())

	// Re-enable external API on ch1 and verify other settings stay intact.
	enableRec := httptest.NewRecorder()
	enableReq := httptest.NewRequest(http.MethodPost, "https://beeftv.cn/api/channel/batch/external_api", bytes.NewBufferString(`{"ids":[401],"external_api_disabled":false}`))
	enableReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(enableRec, enableReq)
	require.Equal(t, http.StatusOK, enableRec.Code, enableRec.Body.String())

	ch1, err = model.GetChannelById(401, true)
	require.NoError(t, err)
	require.False(t, ch1.GetSetting().IsExternalAPIDisabled())
	require.True(t, ch1.GetSetting().AutoTestDisabled)
	require.Equal(t, "direct", ch1.GetSetting().MediaDeliveryMode)
	require.Equal(t, "http://proxy.internal:8080", ch1.GetSetting().Proxy)

	// Concurrent batch updates preserve existing JSON fields cleanly without corruption.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(disable bool) {
			defer wg.Done()
			_, batchErr := model.BatchSetChannelExternalAPIDisabled([]int{401, 402}, disable)
			if batchErr != nil && !strings.Contains(batchErr.Error(), "locked") && !strings.Contains(batchErr.Error(), "deadlocked") && !strings.Contains(batchErr.Error(), "SQLITE_BUSY") {
				errs <- batchErr
			}
		}(i%2 == 0)
	}
	wg.Wait()
	close(errs)
	for batchErr := range errs {
		require.NoError(t, batchErr)
	}
	_, err = model.BatchSetChannelExternalAPIDisabled([]int{401}, true)
	require.NoError(t, err)
	ch1, err = model.GetChannelById(401, true)
	require.NoError(t, err)
	require.True(t, ch1.GetSetting().IsExternalAPIDisabled())
	require.True(t, ch1.GetSetting().AutoTestDisabled)
	require.Equal(t, "http://proxy.internal:8080", ch1.GetSetting().Proxy)
}
