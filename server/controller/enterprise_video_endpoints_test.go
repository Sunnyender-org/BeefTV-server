package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEnterpriseVideoModelsAdvertiseExactVideoOnlyEndpoints(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	t.Setenv("ENTERPRISE_ENABLED", "true")
	t.Setenv("ENTERPRISE_RELAY_ENABLED", "true")
	t.Cleanup(func() {
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error)
		require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Channel{}).Error)
		model.RefreshPricing()
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(previousBook))
		require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(previousSources))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateVideoCatalog(previousVideos))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))
	s20 := ratio_setting.VideoTemplate("seedance")
	s20.ID, s20.Label = "seedance-2.0", "Seedance 2.0"
	s20.Resolutions = []string{"720p"}
	s20.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 40, Input: 24}}}

	s25 := ratio_setting.VideoTemplate("seedance")
	s25.ID, s25.Label = "seedance-2.5", "Seedance 2.5"
	s25.Resolutions = []string{"720p"}
	s25.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 70, Input: 42}}}

	customVideo := ratio_setting.VideoTemplate("seedance")
	customVideo.ID, customVideo.Label = "enterprise-custom-cinema", "Custom Cinema"
	customVideo.Resolutions = []string{"720p"}
	customVideo.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 50, Input: 30}}}

	h3 := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3.ID, h3.Label = "minimax-h3", "MiniMax H3"
	h3.Seconds.FractionalMin = 0
	h3.Images = ratio_setting.VideoReferenceLimits{Max: 5, MaxBytes: 20 * 1024 * 1024}
	h3.Resolutions = []string{"768p"}
	h3.Pricing = ratio_setting.VideoPricing{Mode: "seconds", FreeReferenceImages: 5, Rates: map[string]ratio_setting.VideoRate{"768p": {Output: 0.61}}}

	grok := ratio_setting.VideoTemplate("grok")
	grok.ID, grok.Label = "grok-imagine-video-1.5", "Grok Video 1.5"
	grok.Resolutions = []string{"720p"}
	grok.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 0.5, Input: 0.2}}}

	videoCatalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		s20.ID:         s20,
		s25.ID:         s25,
		customVideo.ID: customVideo,
		h3.ID:          h3,
		grok.ID:        grok,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(videoCatalogRaw)))

	s20Pricing := s20.Pricing
	s25Pricing := s25.Pricing
	customVideoPricing := customVideo.Pricing
	h3Pricing := h3.Pricing
	grokPricing := grok.Pricing
	zero := 0.0
	fixedWan := 2.5
	bookRaw, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"deepseek-v4.1-flash":      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 0.2, OutputCNY: 0.8, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"seedance-2.0-mini":        {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 15, OutputCNY: 15, CacheReadCNY: &zero, CacheWriteCNY: &zero}},
		"wan3.0-video":             {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &fixedWan}},
		"seedance-2.0":             {VideoPricing: &s20Pricing},
		"seedance-2.5":             {VideoPricing: &s25Pricing},
		"enterprise-custom-cinema": {VideoPricing: &customVideoPricing},
		"minimax-h3":               {VideoPricing: &h3Pricing},
		"grok-imagine-video-1.5":   {VideoPricing: &grokPricing},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))

	strPtr := func(s string) *string { return &s }
	channels := []struct {
		id      int
		chType  int
		baseURL *string
		models  []string
	}{
		{901, constant.ChannelTypeTencent, strPtr("https://vod.tencentcloudapi.com"), []string{"minimax-h3", "seedance-2.0", "seedance-2.5", "seedance-2.0-mini", "wan3.0-video"}},
		{902, constant.ChannelTypeVolcEngine, strPtr("https://ark.ap-southeast.bytepluses.com"), []string{"deepseek-v4.1-flash", "seedance-2.5"}},
		{903, constant.ChannelTypeGrokBuild, strPtr("https://grok.example"), []string{"grok-imagine-video-1.5"}},
		{904, constant.ChannelTypeAnthropic, strPtr("https://anthropic.example"), []string{"enterprise-custom-cinema", "minimax-h3"}},
	}
	for _, ch := range channels {
		require.NoError(t, db.Create(&model.Channel{
			Id: ch.id, Type: ch.chType, BaseURL: ch.baseURL, Status: common.ChannelStatusEnabled,
			Group: ratio_setting.EnterpriseBillingGroup, Models: strings.Join(ch.models, ","),
		}).Error)
		for _, m := range ch.models {
			require.NoError(t, db.Create(&model.Ability{
				ChannelId: ch.id, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
			}).Error)
		}
	}
	model.RefreshPricing()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "https://enterprise.beefapi.com/v1/models", nil)
	middleware.SiteContext()(c)

	expectedVideoIDs := []string{
		"minimax-h3",
		"seedance-2.0",
		"seedance-2.5",
		"seedance-2.0-mini",
		"wan3.0-video",
		"enterprise-custom-cinema",
		"grok-imagine-video-1.5",
	}

	openAIByID := map[string][]constant.EndpointType{}
	for _, entry := range enterpriseOpenAIModels(c) {
		openAIByID[entry.Id] = entry.SupportedEndpointTypes
	}
	for _, videoID := range expectedVideoIDs {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, openAIByID[videoID], "/v1/models %s", videoID)
	}
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, openAIByID["deepseek-v4.1-flash"])

	catalogByID := map[string][]constant.EndpointType{}
	for _, item := range enterpriseAvailablePricing(c) {
		catalogByID[item.ModelName] = item.SupportedEndpointTypes
	}
	for _, videoID := range expectedVideoIDs {
		require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, catalogByID[videoID], "enterprise catalog %s", videoID)
	}
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAI}, catalogByID["deepseek-v4.1-flash"])

	nonEnterpriseCustom := dto.OpenAIModels{
		Id:                     "enterprise-custom-cinema",
		SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeAnthropic, constant.EndpointTypeOpenAI},
	}
	applyVideoModelCapabilities(&nonEnterpriseCustom, ratio_setting.WorkBuddyCNYPricebookGroup)
	require.Equal(t, []constant.EndpointType{constant.EndpointTypeOpenAIVideo}, nonEnterpriseCustom.SupportedEndpointTypes)
}
