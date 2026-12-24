package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBeefTVControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	previousDB := model.DB
	previousMemoryCache := common.MemoryCacheEnabled
	model.DB = db
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled = previousMemoryCache
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestBeefTVCatalogOnlyExposesTencentBytePlusAndFalChannels(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}, &model.Task{}, &model.VideoBatch{}, &model.VideoBatchItem{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(previousVideos))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	seedance := ratio_setting.VideoTemplate("seedance")
	seedance.ID, seedance.Label = "seedance-2.5", "Seedance 2.5"
	seedance.Resolutions = []string{"720p"}
	seedance.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 70, Input: 42}}}
	relayOnlyVideo := ratio_setting.VideoTemplate("seedance")
	relayOnlyVideo.ID, relayOnlyVideo.Label = "seedance-relay-only", "Seedance Relay Only"
	relayOnlyVideo.Resolutions = []string{"720p"}
	relayOnlyVideo.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 23, Input: 14}}}
	h3 := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3.ID, h3.Label = "minimax-h3-max", "MiniMax H3 Max"
	h3.Resolutions = []string{"480p", "768p", "1080p"}
	h3.Pricing.Rates = map[string]ratio_setting.VideoRate{}
	for _, res := range h3.Resolutions {
		h3.Pricing.Rates[res] = ratio_setting.VideoRate{Output: 1}
	}
	videoCatalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		seedance.ID:       seedance,
		relayOnlyVideo.ID: relayOnlyVideo,
		h3.ID:             h3,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(videoCatalogRaw)))

	fixed := 0.2
	zero := 0.0
	seedancePricing := seedance.Pricing
	relayPricing := relayOnlyVideo.Pricing
	h3Pricing := h3.Pricing
	book := map[string]ratio_setting.EnterpriseCNYModelPrice{
		"hy-image-v3":         {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
		"moss-image-sft":      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
		"deepseek-v4.1-flash": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 4, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"dola-seedream-5-0-pro-260628/standard/2K": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
		seedance.ID:            {VideoPricing: &seedancePricing},
		relayOnlyVideo.ID:      {VideoPricing: &relayPricing},
		h3.ID:                  {VideoPricing: &h3Pricing},
		"claude-opus-5-5":      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 30, OutputCNY: 150, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"gpt-6-astra":          {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 20, OutputCNY: 100, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"wand-vega-vl-1.0-pro": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 1, OutputCNY: 2, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
	}
	bookRaw, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	strPtr := func(s string) *string { return &s }
	channels := []struct {
		id      int
		chType  int
		baseURL *string
		models  []string
		setting string
	}{
		{101, constant.ChannelTypeTencent, strPtr("https://vod.tencentcloudapi.com"), []string{"hy-image-v3"}, ""},
		{102, constant.ChannelTypeVolcEngine, strPtr("https://ark.ap-southeast.bytepluses.com"), []string{"dola-seedream-5-0-pro-260628", "deepseek-v4.1-flash"}, ""},
		{103, constant.ChannelTypeDoubaoVideo, strPtr("https://ark.cn-beijing.volces.com"), []string{seedance.ID}, ""},
		{104, constant.ChannelTypeFal, strPtr("https://queue.fal.run"), []string{h3.ID}, ""},
		{105, constant.ChannelTypeDoubaoVideo, strPtr("https://www.whatstoken.ai"), []string{relayOnlyVideo.ID}, ""},
		{106, constant.ChannelTypeAnthropic, strPtr("https://upstream-provider.example"), []string{"claude-opus-5-5"}, ""},
		{107, constant.ChannelTypeOpenAI, strPtr("https://upstream-provider.example"), []string{"gpt-6-astra"}, ""},
		{108, constant.ChannelTypeOpenAI, strPtr("https://mmu.vod-qcloud.com"), []string{"wand-vega-vl-1.0-pro"}, ""},
		{109, constant.ChannelTypeOpenAI, strPtr("https://selfhosted-image.example"), []string{"moss-image-sft"}, `{"beeftv_catalog_enabled":true,"image_capabilities":{"moss-image-sft":{"references":{"promptMaxChars":4000,"maxImages":0,"maxImageBytes":0,"maskSupported":false},"size":{"parameter":"size","values":["1024x1024"],"default":"1024x1024","allowCustom":false},"quality":{"supported":false,"values":[],"default":"auto"},"transparentBackground":{"supported":false,"default":false},"sequentialGeneration":{"supported":false,"default":false},"responseFormat":{"supported":true,"value":"url"},"outputFormat":{"supported":false},"maxOutputs":1}}}`},
	}
	for _, ch := range channels {
		var settingPtr *string
		if ch.setting != "" {
			settingPtr = strPtr(ch.setting)
		}
		require.NoError(t, db.Create(&model.Channel{
			Id: ch.id, Type: ch.chType, BaseURL: ch.baseURL, Status: common.ChannelStatusEnabled,
			Group: ratio_setting.EnterpriseBillingGroup, Models: strings.Join(ch.models, ","), Setting: settingPtr,
		}).Error)
		for _, m := range ch.models {
			require.NoError(t, db.Create(&model.Ability{
				ChannelId: ch.id, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
			}).Error)
		}
	}
	model.RefreshPricing()

	user := &model.User{Username: "beeftv-visibility-user", Password: "fixture-password", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	token := &model.Token{UserId: user.Id, Key: "beeftvcatalogvisibility123456", Name: "beeftv", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(token).Error)
	ownedTask := &model.Task{TaskID: "task_owned_pos0", UserId: user.Id, Status: model.TaskStatusInProgress, Platform: "doubao_video"}
	require.NoError(t, db.Create(ownedTask).Error)
	require.NoError(t, db.Create(&model.VideoBatch{
		ID:             "batch_owned_e2e",
		SubmissionID:   "sub_owned_e2e",
		UserID:         user.Id,
		TokenID:        token.Id,
		Market:         model.WalletMarketEnterprise,
		RequestedCount: 1,
		ModelName:      seedance.ID,
	}).Error)
	require.NoError(t, db.Create(&model.VideoBatchItem{
		BatchID:      "batch_owned_e2e",
		ItemIndex:    0,
		TaskID:       ownedTask.ID,
		PublicTaskID: "task_owned_pos0",
	}).Error)
	otherTask := &model.Task{TaskID: "task_other_pos0", UserId: user.Id + 999, Status: model.TaskStatusInProgress, Platform: "doubao_video"}
	require.NoError(t, db.Create(otherTask).Error)
	require.NoError(t, db.Create(&model.VideoBatch{
		ID:             "batch_other_user",
		SubmissionID:   "sub_other_user",
		UserID:         user.Id + 999,
		TokenID:        token.Id + 999,
		Market:         model.WalletMarketEnterprise,
		RequestedCount: 1,
		ModelName:      seedance.ID,
	}).Error)
	require.NoError(t, db.Create(&model.VideoBatchItem{
		BatchID:      "batch_other_user",
		ItemIndex:    0,
		TaskID:       otherTask.ID,
		PublicTaskID: "task_other_pos0",
	}).Error)

	expectedBeefTV := []string{"hy-image-v3", "moss-image-sft", "deepseek-v4.1-flash", "dola-seedream-5-0-pro-260628", seedance.ID, h3.ID}
	expectedEnterprise := append(append([]string{}, expectedBeefTV...), relayOnlyVideo.ID, "claude-opus-5-5", "gpt-6-astra", "wand-vega-vl-1.0-pro")

	router := gin.New()
	router.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.GET("/api/enterprise/catalog", GetEnterpriseCatalog)
	router.GET("/api/enterprise/workspace", func(c *gin.Context) {
		c.Set("id", user.Id)
		GetEnterpriseWorkspace(c)
	})
	router.GET("/v1/models", func(c *gin.Context) {
		hasAuth := c.GetHeader("Authorization") != "" || c.GetHeader("x-api-key") != "" || c.GetHeader("x-goog-api-key") != "" || c.Query("key") != ""
		if !hasAuth {
			ListPublicModels(c)
			return
		}
		middleware.TokenAuth()(c)
		if c.IsAborted() {
			return
		}
		if c.GetHeader("x-goog-api-key") != "" || c.Query("key") != "" {
			ListModels(c, constant.ChannelTypeGemini)
			return
		}
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	router.GET("/v1/models/:model", middleware.TokenAuth(), func(c *gin.Context) {
		if c.GetHeader("x-goog-api-key") != "" || c.Query("key") != "" {
			RetrieveModel(c, constant.ChannelTypeGemini)
			return
		}
		RetrieveModel(c, constant.ChannelTypeOpenAI)
	})
	router.GET("/v1beta/models/:model", middleware.TokenAuth(), func(c *gin.Context) {
		RetrieveModel(c, constant.ChannelTypeGemini)
	})
	router.GET("/v1/video/batches/:batch_id", middleware.TokenAuth(), GetVideoBatch)

	const proxySecret = "0123456789abcdef0123456789abcdef"
	t.Setenv("BEEFTV_PROXY_SECRET", proxySecret)

	for _, tc := range []struct {
		name       string
		host       string
		proxyToken string
		want       []string
	}{
		{"beeftv_host", "beeftv.app", "", expectedBeefTV},
		{"proxied_beeftv_on_enterprise_host", "enterprise.beefapi.com", proxySecret, expectedBeefTV},
		{"enterprise_host", "enterprise.beefapi.com", "", expectedEnterprise},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/api/enterprise/catalog", nil)
			if tc.proxyToken != "" {
				req.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var catResp struct {
				Data struct {
					Models []struct {
						ModelName string `json:"model_name"`
					} `json:"models"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &catResp))
			gotCatalog := make([]string, 0, len(catResp.Data.Models))
			for _, m := range catResp.Data.Models {
				gotCatalog = append(gotCatalog, m.ModelName)
			}
			require.ElementsMatch(t, tc.want, gotCatalog)

			wsReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/api/enterprise/workspace", nil)
			if tc.proxyToken != "" {
				wsReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			wsRec := httptest.NewRecorder()
			router.ServeHTTP(wsRec, wsReq)
			require.Equal(t, http.StatusOK, wsRec.Code, wsRec.Body.String())
			var wsResp struct {
				Data struct {
					Models []struct {
						ModelName              string                  `json:"model_name"`
						SupportedEndpointTypes []constant.EndpointType `json:"supported_endpoint_types"`
					} `json:"models"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(wsRec.Body.Bytes(), &wsResp))
			gotWS := make([]string, 0, len(wsResp.Data.Models))
			for _, m := range wsResp.Data.Models {
				gotWS = append(gotWS, m.ModelName)
				if m.ModelName == "moss-image-sft" {
					require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, m.SupportedEndpointTypes)
				}
			}
			require.ElementsMatch(t, tc.want, gotWS)

			for _, authed := range []bool{false, true} {
				mReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models", nil)
				if tc.proxyToken != "" {
					mReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
				}
				if authed {
					mReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
				}
				mRec := httptest.NewRecorder()
				router.ServeHTTP(mRec, mReq)
				require.Equal(t, http.StatusOK, mRec.Code, mRec.Body.String())
				var mResp struct {
					Data []dto.OpenAIModels `json:"data"`
				}
				require.NoError(t, common.Unmarshal(mRec.Body.Bytes(), &mResp))
				wantOwnedBy := "beefapi"
				if tc.host == "beeftv.app" || tc.proxyToken != "" {
					wantOwnedBy = "beeftv"
				}
				gotModels := make([]string, 0, len(mResp.Data))
				for _, m := range mResp.Data {
					gotModels = append(gotModels, m.Id)
					require.Equal(t, wantOwnedBy, m.OwnedBy, "model %s on %s", m.Id, tc.name)
					if m.Id == "moss-image-sft" {
						require.Equal(t, []constant.EndpointType{constant.EndpointTypeImageGeneration}, m.SupportedEndpointTypes)
						if authed {
							require.NotNil(t, m.ImageCapabilities)
							require.Equal(t, 0, m.ImageCapabilities.References.MaxImages)
							require.False(t, m.ImageCapabilities.Size.AllowCustom)
							require.Len(t, m.ImageCapabilitiesVersion, 64)
						}
					}
				}
				require.ElementsMatch(t, tc.want, gotModels)
			}

			gListReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models", nil)
			if tc.proxyToken != "" {
				gListReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			gListReq.Header.Set("x-goog-api-key", "sk-"+token.Key)
			gListRec := httptest.NewRecorder()
			router.ServeHTTP(gListRec, gListReq)
			require.Equal(t, http.StatusOK, gListRec.Code, gListRec.Body.String())
			var gListResp struct {
				Models []dto.GeminiModel `json:"models"`
			}
			require.NoError(t, common.Unmarshal(gListRec.Body.Bytes(), &gListResp))
			require.Len(t, gListResp.Models, len(tc.want))

			rReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models/deepseek-v4.1-flash", nil)
			if tc.proxyToken != "" {
				rReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			rReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
			rRec := httptest.NewRecorder()
			router.ServeHTTP(rRec, rReq)
			require.Equal(t, http.StatusOK, rRec.Code, rRec.Body.String())
			var retrieved dto.OpenAIModels
			require.NoError(t, common.Unmarshal(rRec.Body.Bytes(), &retrieved))
			require.Equal(t, "deepseek-v4.1-flash", retrieved.Id)
			wantRetrievedOwnedBy := "beefapi"
			if tc.host == "beeftv.app" || tc.proxyToken != "" {
				wantRetrievedOwnedBy = "beeftv"
			}
			require.Equal(t, wantRetrievedOwnedBy, retrieved.OwnedBy)

			gGetReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1beta/models/deepseek-v4.1-flash", nil)
			if tc.proxyToken != "" {
				gGetReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			gGetReq.Header.Set("x-goog-api-key", "sk-"+token.Key)
			gGetRec := httptest.NewRecorder()
			router.ServeHTTP(gGetRec, gGetReq)
			require.Equal(t, http.StatusOK, gGetRec.Code, gGetRec.Body.String())

			nfReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models/nonexistent-model-xyz", nil)
			if tc.proxyToken != "" {
				nfReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			nfReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
			nfRec := httptest.NewRecorder()
			router.ServeHTTP(nfRec, nfReq)
			require.Equal(t, http.StatusNotFound, nfRec.Code, nfRec.Body.String())

			if tc.host == "beeftv.app" || tc.proxyToken != "" {
				blockedReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models/claude-opus-5-5", nil)
				if tc.proxyToken != "" {
					blockedReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
				}
				blockedReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
				blockedRec := httptest.NewRecorder()
				router.ServeHTTP(blockedRec, blockedReq)
				require.Equal(t, http.StatusNotFound, blockedRec.Code, "BeefTV RetrieveModel must not leak non-compliant channel models")
			}

			ownedBatchReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/video/batches/batch_owned_e2e", nil)
			if tc.proxyToken != "" {
				ownedBatchReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			ownedBatchReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
			ownedBatchRec := httptest.NewRecorder()
			router.ServeHTTP(ownedBatchRec, ownedBatchReq)
			require.Equal(t, http.StatusOK, ownedBatchRec.Code, ownedBatchRec.Body.String())
			var batchReceipt service.VideoBatchReceipt
			require.NoError(t, common.Unmarshal(ownedBatchRec.Body.Bytes(), &batchReceipt))
			require.Equal(t, "video.batch", batchReceipt.Object)
			require.Equal(t, "batch_owned_e2e", batchReceipt.BatchID)

			otherBatchReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/video/batches/batch_other_user", nil)
			if tc.proxyToken != "" {
				otherBatchReq.Header.Set("X-BeefTV-Proxy-Token", tc.proxyToken)
			}
			otherBatchReq.Header.Set("Authorization", "Bearer sk-"+token.Key)
			otherBatchRec := httptest.NewRecorder()
			router.ServeHTTP(otherBatchRec, otherBatchReq)
			require.Equal(t, http.StatusNotFound, otherBatchRec.Code, otherBatchRec.Body.String())
		})
	}
}

func TestIsBeefTVCatalogChannel(t *testing.T) {
	cases := []struct {
		name        string
		channelType int
		baseURL     string
		want        bool
	}{
		{"tencent_vod", constant.ChannelTypeTencent, "https://vod.tencentcloudapi.com", true},
		{"fal_queue", constant.ChannelTypeFal, "https://queue.fal.run", true},
		{"volc_default_empty", constant.ChannelTypeVolcEngine, "", true},
		{"bytepluses_ark", constant.ChannelTypeVolcEngine, "https://ark.ap-southeast.bytepluses.com", true},
		{"byteplusapi_ark", constant.ChannelTypeDoubaoVideo, "https://ark.ap-southeast-1.byteplusapi.com", true},
		{"volces_ark", constant.ChannelTypeDoubaoVideo, "https://ark.cn-beijing.volces.com", true},
		{"volcengineapi", constant.ChannelTypeVolcEngine, "https://open.volcengineapi.com", true},
		{"ali_default_empty", constant.ChannelTypeAli, "", true},
		{"ali_dashscope_cn", constant.ChannelTypeAli, "https://dashscope.aliyuncs.com", true},
		{"ali_dashscope_intl", constant.ChannelTypeAli, "https://dashscope-intl.aliyuncs.com", true},
		{"ali_workspace_maas", constant.ChannelTypeAli, "https://ws-demo.cn-beijing.maas.aliyuncs.com", true},
		{"ali_third_party", constant.ChannelTypeAli, "https://proxy.example.com", false},
		{"ali_lookalike_suffix", constant.ChannelTypeAli, "https://dashscope.aliyuncs.com.evil.example", false},
		{"ali_userinfo_spoof", constant.ChannelTypeAli, "https://evil.example@ws-demo.cn-beijing.maas.aliyuncs.com", false},
		{"whatstoken_doubao", constant.ChannelTypeDoubaoVideo, "https://www.whatstoken.ai", false},
		{"lookalike_prefix", constant.ChannelTypeVolcEngine, "https://evilbytepluses.com", false},
		{"lookalike_suffix", constant.ChannelTypeVolcEngine, "https://bytepluses.com.attacker.example", false},
		{"userinfo_spoof", constant.ChannelTypeDoubaoVideo, "https://evil.example@ark.cn-beijing.volces.com", false},
		{"openai_relay", constant.ChannelTypeOpenAI, "https://ark.cn-beijing.volces.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, model.IsBeefTVCatalogChannel(tc.channelType, tc.baseURL))
		})
	}
	require.True(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeOpenAI, "https://selfhosted-image.example", `{"beeftv_catalog_enabled":true}`))
	require.False(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeOpenAI, "https://selfhosted-image.example", `{"beeftv_catalog_enabled":false}`))
	require.False(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeOpenAI, "https://selfhosted-image.example", `{malformed`))
	require.False(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeOpenAI, "https://upstream-provider.example", `{}`))
	require.True(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeAli, "https://custom-ali-gateway.example/tenant", `{"beeftv_catalog_enabled":true}`))
	require.False(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeAli, "https://custom-ali-gateway.example/tenant", `{}`))
	require.False(t, model.IsBeefTVCatalogChannelWithSetting(constant.ChannelTypeAnthropic, "https://upstream-provider.example", `{"beeftv_catalog_enabled":true}`))
}

func TestBeefTVCatalogAdmitsAllEnabledChannelsOnDedicatedServer(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	t.Setenv("BEEFTV_DEDICATED_SERVER", "true")
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(previousVideos))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))
	require.NoError(t, ratio_setting.UpdateVideoCatalog(`{}`))

	fixed := 0.2
	zero := 0.0
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"plain-openai-image": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
		"plain-claude-chat":  {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 10, OutputCNY: 30, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"disabled-model":     {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixed}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	baseURL := "https://custom-compliant-upstream.example"
	require.NoError(t, db.Create(&model.Channel{
		Id: 301, Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "plain-openai-image",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 301, Group: ratio_setting.EnterpriseBillingGroup, Model: "plain-openai-image", Enabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 302, Type: constant.ChannelTypeAnthropic, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "plain-claude-chat",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 302, Group: ratio_setting.EnterpriseBillingGroup, Model: "plain-claude-chat", Enabled: true,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 303, Type: constant.ChannelTypeOpenAI, BaseURL: &baseURL, Status: common.ChannelStatusManuallyDisabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "disabled-model",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 303, Group: ratio_setting.EnterpriseBillingGroup, Model: "disabled-model", Enabled: false,
	}).Error)
	model.RefreshPricing()

	router := gin.New()
	router.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.GET("/api/enterprise/catalog", GetEnterpriseCatalog)
	router.GET("/v1/models", ListPublicModels)

	catReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/enterprise/catalog", nil)
	catRec := httptest.NewRecorder()
	router.ServeHTTP(catRec, catReq)
	require.Equal(t, http.StatusOK, catRec.Code, catRec.Body.String())
	var catResp struct {
		Data struct {
			Models []struct {
				ModelName string `json:"model_name"`
			} `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(catRec.Body.Bytes(), &catResp))
	gotCat := make([]string, 0, len(catResp.Data.Models))
	for _, m := range catResp.Data.Models {
		gotCat = append(gotCat, m.ModelName)
	}
	require.ElementsMatch(t, []string{"plain-openai-image", "plain-claude-chat"}, gotCat)

	listReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	require.Equal(t, http.StatusOK, listRec.Code, listRec.Body.String())
	var listResp struct {
		Data []dto.OpenAIModels `json:"data"`
	}
	require.NoError(t, common.Unmarshal(listRec.Body.Bytes(), &listResp))
	gotList := make([]string, 0, len(listResp.Data))
	for _, m := range listResp.Data {
		gotList = append(gotList, m.Id)
	}
	require.ElementsMatch(t, []string{"plain-openai-image", "plain-claude-chat"}, gotList)
}

func TestOfficialPriceDefaultsDoNotLeakThirdPartyRelayBrand(t *testing.T) {
	refs := model.OfficialUSDPriceReferences()
	require.Equal(t, "https://help.aliyun.com/zh/model-studio/model-pricing", refs[ratio_setting.Wan3VideoModel].Source)
	for name, entry := range refs {
		raw, err := common.Marshal(entry)
		require.NoError(t, err, name)
		require.NotContains(t, strings.ToLower(string(raw)), "whatstoken", name)
	}
	for name, entry := range model.DefaultOfficialModelPrices() {
		require.NotContains(t, strings.ToLower(entry.Source), "whatstoken", name)
	}
}

func TestBeefTVSeedancePortraitModelsAreRetired(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(previousVideos))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1,"seedance":1}`))

	makeSeedance := func(id, label string, output, input float64) ratio_setting.VideoModelSpec {
		s := ratio_setting.VideoTemplate("seedance")
		s.ID, s.Label = id, label
		s.Resolutions = []string{"480p", "720p"}
		s.Pricing = ratio_setting.VideoPricing{
			Mode: "tokens",
			Rates: map[string]ratio_setting.VideoRate{
				"480p": {Output: output, Input: input},
				"720p": {Output: output, Input: input},
			},
		}
		return s
	}
	s20 := makeSeedance("seedance-2.0", "Seedance 2.0", 46, 28)
	s25 := makeSeedance("seedance-2.5", "Seedance 2.5", 70, 42)
	s20p := makeSeedance("seedance-2.0-portrait", "Seedance 2.0 真人素材版", 47.4698, 30.85537)
	s25p := makeSeedance("seedance-2.5-portrait", "Seedance 2.5 真人素材版", 88.022572, 54.115572)

	videoCatalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		s20.ID:  s20,
		s25.ID:  s25,
		s20p.ID: s20p,
		s25p.ID: s25p,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(videoCatalogRaw)))

	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		s20.ID:  {VideoPricing: &s20.Pricing},
		s25.ID:  {VideoPricing: &s25.Pricing},
		s20p.ID: {VideoPricing: &s20p.Pricing},
		s25p.ID: {VideoPricing: &s25p.Pricing},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	allModels := []string{s20.ID, s25.ID, s20p.ID, s25p.ID}
	arkURL := "https://ark.cn-beijing.volces.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 201, Type: constant.ChannelTypeDoubaoVideo, BaseURL: &arkURL, Status: common.ChannelStatusEnabled,
		Group: "企业,seedance", Models: strings.Join(allModels, ","),
	}).Error)
	for _, group := range []string{"企业", "seedance"} {
		for _, m := range allModels {
			require.NoError(t, db.Create(&model.Ability{ChannelId: 201, Group: group, Model: m, Enabled: true}).Error)
		}
	}
	model.RefreshPricing()

	user := &model.User{Username: "portrait-retire-user", Password: "fixture-password", Group: "seedance", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	entToken := &model.Token{UserId: user.Id, Key: "entportraitretire123456", Name: "ent", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(entToken).Error)
	domToken := &model.Token{UserId: user.Id, Key: "domportraitretire123456", Name: "dom", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketDomestic, Group: "seedance"}
	require.NoError(t, db.Create(domToken).Error)
	limitedDomToken := &model.Token{UserId: user.Id, Key: "limportraitretire123456", Name: "lim", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketDomestic, Group: "seedance", ModelLimitsEnabled: true, ModelLimits: strings.Join(allModels, ",")}
	require.NoError(t, db.Create(limitedDomToken).Error)

	router := gin.New()
	router.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.GET("/api/enterprise/catalog", GetEnterpriseCatalog)
	router.GET("/api/enterprise/workspace", func(c *gin.Context) {
		c.Set("id", user.Id)
		GetEnterpriseWorkspace(c)
	})
	router.POST("/v1/pricing/estimate", middleware.TokenAuth(), EstimatePricing)
	router.GET("/v1/models", func(c *gin.Context) {
		if c.GetHeader("Authorization") == "" {
			ListPublicModels(c)
			return
		}
		middleware.TokenAuth()(c)
		if c.IsAborted() {
			return
		}
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	router.GET("/v1/models/:model", middleware.TokenAuth(), func(c *gin.Context) {
		RetrieveModel(c, constant.ChannelTypeOpenAI)
	})

	checkList := func(host, authHeader string) map[string]dto.OpenAIModels {
		req := httptest.NewRequest(http.MethodGet, "https://"+host+"/v1/models", nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp struct {
			Data []dto.OpenAIModels `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		byID := map[string]dto.OpenAIModels{}
		for _, m := range resp.Data {
			byID[m.Id] = m
		}
		require.Contains(t, byID, "seedance-2.0")
		require.Contains(t, byID, "seedance-2.5")
		require.NotContains(t, byID, "seedance-2.0-portrait")
		require.NotContains(t, byID, "seedance-2.5-portrait")
		return byID
	}

	beeftvModels := checkList("beeftv.app", "")
	require.NotNil(t, beeftvModels["seedance-2.0"].VideoPricing["display_lines"])
	checkList("beeftv.app", "Bearer sk-"+entToken.Key)
	checkList("enterprise.beefapi.com", "")
	checkList("enterprise.beefapi.com", "Bearer sk-"+entToken.Key)
	checkList("beefapi.cn", "Bearer sk-"+domToken.Key)
	checkList("beefapi.cn", "Bearer sk-"+limitedDomToken.Key)

	for _, tc := range []struct {
		host, key string
	}{
		{"beeftv.app", entToken.Key},
		{"enterprise.beefapi.com", entToken.Key},
		{"beefapi.cn", domToken.Key},
	} {
		for _, retired := range []string{"seedance-2.0-portrait", "seedance-2.5-portrait"} {
			req := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models/"+retired, nil)
			req.Header.Set("Authorization", "Bearer sk-"+tc.key)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", tc.host, retired, rec.Body.String())
			require.Contains(t, rec.Body.String(), "model_not_found")
		}
		okReq := httptest.NewRequest(http.MethodGet, "https://"+tc.host+"/v1/models/seedance-2.0", nil)
		okReq.Header.Set("Authorization", "Bearer sk-"+tc.key)
		okRec := httptest.NewRecorder()
		router.ServeHTTP(okRec, okReq)
		if tc.host != "beefapi.cn" {
			require.Equal(t, http.StatusOK, okRec.Code, okRec.Body.String())
		}

		// Retired portrait models must return "暂无价格" on POST /v1/pricing/estimate.
		estBody, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "seedance-2.0-portrait", Kind: "video", Resolution: "720p", Seconds: 5},
				{Model: "seedance-2.5-portrait", Kind: "video", Resolution: "720p", Seconds: 5},
				{Model: "seedance-2.0", Kind: "video", Resolution: "720p", Seconds: 5},
			},
		})
		require.NoError(t, err)
		estReq := httptest.NewRequest(http.MethodPost, "https://"+tc.host+"/v1/pricing/estimate", strings.NewReader(string(estBody)))
		estReq.Header.Set("Content-Type", "application/json")
		estReq.Header.Set("Authorization", "Bearer sk-"+tc.key)
		estRec := httptest.NewRecorder()
		router.ServeHTTP(estRec, estReq)
		require.Equal(t, http.StatusOK, estRec.Code, "%s: %s", tc.host, estRec.Body.String())
		var estResp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(estRec.Body.Bytes(), &estResp))
		require.Len(t, estResp.Items, 3)
		require.Nil(t, estResp.Items[0].Amount)
		require.Equal(t, "暂无价格", estResp.Items[0].Basis)
		require.Nil(t, estResp.Items[1].Amount)
		require.Equal(t, "暂无价格", estResp.Items[1].Basis)
		require.NotNil(t, estResp.Items[2].Amount)
	}

	// Retired portrait models must also be absent from /api/enterprise/catalog and /api/enterprise/workspace.
	for _, host := range []string{"beeftv.app", "enterprise.beefapi.com"} {
		catReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/enterprise/catalog", nil)
		catRec := httptest.NewRecorder()
		router.ServeHTTP(catRec, catReq)
		require.Equal(t, http.StatusOK, catRec.Code, catRec.Body.String())
		var catResp struct {
			Data struct {
				Models []struct {
					ModelName string `json:"model_name"`
				} `json:"models"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(catRec.Body.Bytes(), &catResp))
		catNames := make([]string, 0, len(catResp.Data.Models))
		for _, m := range catResp.Data.Models {
			catNames = append(catNames, m.ModelName)
		}
		require.ElementsMatch(t, []string{"seedance-2.0", "seedance-2.5"}, catNames)

		wsReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/api/enterprise/workspace", nil)
		wsRec := httptest.NewRecorder()
		router.ServeHTTP(wsRec, wsReq)
		require.Equal(t, http.StatusOK, wsRec.Code, wsRec.Body.String())
		var wsResp struct {
			Data struct {
				Models []struct {
					ModelName string `json:"model_name"`
				} `json:"models"`
				Prices []struct {
					ModelName string `json:"model_name"`
				} `json:"prices"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(wsRec.Body.Bytes(), &wsResp))
		wsModelNames := make([]string, 0, len(wsResp.Data.Models))
		for _, m := range wsResp.Data.Models {
			wsModelNames = append(wsModelNames, m.ModelName)
		}
		wsPriceNames := make([]string, 0, len(wsResp.Data.Prices))
		for _, p := range wsResp.Data.Prices {
			wsPriceNames = append(wsPriceNames, p.ModelName)
		}
		require.ElementsMatch(t, []string{"seedance-2.0", "seedance-2.5"}, wsModelNames)
		require.ElementsMatch(t, []string{"seedance-2.0", "seedance-2.5"}, wsPriceNames)
	}
}
