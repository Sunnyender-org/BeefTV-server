package controller

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBeefTVPricingEstimateEndpointEnterpriseAndGroupFlows(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousVideos := ratio_setting.VideoCatalogJSON()
	previousGlobal := ratio_setting.GlobalUSDPricebook2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupBeefTVControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.User{}, &model.Token{}, &model.DesktopAuthDevice{}, &model.UserWallet{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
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
		require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousGlobal))
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1,"seedance":1,"global":1}`))

	h3Base := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3Base.ID, h3Base.Label = ratio_setting.FalH3BaseModel, "MiniMax H3"
	h3Base.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	h3Base.Resolutions = []string{"768p", "480p", "2k", "4k"}
	h3Base.Pricing = ratio_setting.VideoPricing{
		Mode:                "seconds",
		FreeReferenceImages: 5,
		ReferenceImage:      0.813768,
		Rates: map[string]ratio_setting.VideoRate{
			"480p": {Output: 0.508605},
			"768p": {Output: 0.610326},
			"2k":   {Output: 1.322373},
			"4k":   {Output: 1.627536},
		},
	}

	h3Turbo := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3Turbo.ID, h3Turbo.Label = ratio_setting.FalH3Model, "MiniMax H3 Max Turbo"
	h3Turbo.Resolutions = []string{"768p", "480p", "1080p"}
	h3Turbo.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.1525815},
			"768p":  {Output: 0.2441304},
			"1080p": {Output: 0.4882608},
		},
	}

	h3Max := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	h3Max.ID, h3Max.Label = ratio_setting.FalH3MaxModel, "MiniMax H3 Max"
	h3Max.Images = ratio_setting.VideoReferenceLimits{Max: 9, MaxBytes: 30 * 1024 * 1024}
	h3Max.Resolutions = []string{"768p", "480p", "1080p"}
	h3Max.Pricing = ratio_setting.VideoPricing{
		Mode: "seconds",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 0.305163},
			"768p":  {Output: 0.4882608},
			"1080p": {Output: 0.9765216},
		},
		FalReference: &ratio_setting.FalReferencePricing{USDCNY: 6.7814, ReserveUSD: 2},
	}

	kling := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	kling.ID, kling.Label = "kling-video-v3", "Kling V3"
	kling.Pricing.Rates = map[string]ratio_setting.VideoRate{"720p": {Output: 0.9}}

	seedance20 := ratio_setting.VideoTemplate("seedance")
	seedance20.ID, seedance20.Label = "seedance-2.0", "Seedance 2.0"
	seedance20.Resolutions = []string{"720p", "480p", "1080p", "4k"}
	seedance20.Pricing = ratio_setting.VideoPricing{
		Mode: "tokens",
		Rates: map[string]ratio_setting.VideoRate{
			"480p":  {Output: 46, Input: 28},
			"720p":  {Output: 46, Input: 28},
			"1080p": {Output: 51, Input: 31},
			"4k":    {Output: 26, Input: 16},
		},
	}

	seedance20Fast := ratio_setting.VideoTemplate("seedance")
	seedance20Fast.ID, seedance20Fast.Label = "seedance-2.0-fast", "Seedance 2.0 Fast"
	seedance20Fast.Resolutions = []string{"480p", "720p"}
	seedance20Fast.Pricing = ratio_setting.VideoPricing{
		Mode: "tokens",
		Rates: map[string]ratio_setting.VideoRate{
			"480p": {Output: 22, Input: 14},
			"720p": {Output: 22, Input: 14},
		},
	}

	videoCatalogRaw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{
		h3Base.ID:         h3Base,
		h3Turbo.ID:        h3Turbo,
		h3Max.ID:          h3Max,
		kling.ID:          kling,
		seedance20.ID:     seedance20,
		seedance20Fast.ID: seedance20Fast,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(videoCatalogRaw)))

	fixedPtr := func(v float64) *float64 { return &v }
	zero := 0.0
	book := map[string]ratio_setting.EnterpriseCNYModelPrice{
		h3Base.ID:         {VideoPricing: &h3Base.Pricing},
		h3Turbo.ID:        {VideoPricing: &h3Turbo.Pricing},
		h3Max.ID:          {VideoPricing: &h3Max.Pricing},
		kling.ID:          {VideoPricing: &kling.Pricing},
		seedance20.ID:     {VideoPricing: &seedance20.Pricing},
		seedance20Fast.ID: {VideoPricing: &seedance20Fast.Pricing},
		ratio_setting.Wan3VideoModel: {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.405)},
		},
		"topaz-proteus": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(27.1256)},
		},
		"gpt-image-2":                                {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.35)}},
		"gpt-image-2/low/1K":                         {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.35)}},
		"gpt-image-2/medium/1K":                      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.6)}},
		"gpt-image-2/high/2K":                        {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(4.4)}},
		"gpt-image-2/reference":                      {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.15)}},
		"gpt-image-2.5":                              {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.4)}},
		"gpt-image-2.5/medium/1K":                    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.4)}},
		"gpt-image-2.5/reference":                    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.15)}},
		"dola-seedream-5-5-261028/standard/1K":       {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.0135628)}},
		"dola-seedream-5-5-261028/standard/2K":       {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.0237349)}},
		"dola-seedream-5-5-261028/layers/1K":         {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.0135628)}},
		"dola-seedream-5-5-261028/layers/2K":         {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.0237349)}},
		"dola-seedream-5-5-261028/reference":         {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.00542512)}},
		"dola-seedream-5-0-pro-260628/standard/1K":   {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.0915489)}},
		"dola-seedream-5-0-pro-260628/standard/2K":   {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.1830978)}},
		"dola-seedream-5-0-pro-260628/reference":     {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.00610326)}},
		"dola-seedream-5-0-flash-260915/standard/2K": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.03661956)}},
		"dola-seedream-5-0-flash-260915/layers/2K":   {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.03661956)}},
		"midjourney-v8.2": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.405)},
		},
		"minimax-speech-2.8-hd": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{InputCNY: 350, OutputCNY: 0, CacheReadCNY: &zero, CacheWriteCNY: &zero},
		},
		"minimax-music-v3.0": {
			WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(1.0)},
		},
	}
	bookRaw, err := common.Marshal(book)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"midjourney-v8.2":{"mode":"per_request","per_request_usd":0.5}}`))

	strPtr := func(s string) *string { return &s }
	channels := []struct {
		id      int
		chType  int
		baseURL *string
		groups  []string
		models  []string
	}{
		{301, constant.ChannelTypeFal, strPtr("https://queue.fal.run"), []string{"企业"}, []string{h3Base.ID, h3Turbo.ID, h3Max.ID, "topaz-proteus"}},
		{302, constant.ChannelTypeTencent, strPtr("https://vod.tencentcloudapi.com"), []string{"企业"}, []string{kling.ID, ratio_setting.Wan3VideoModel, "gpt-image-2", "gpt-image-2.5", "midjourney-v8.2", "minimax-speech-2.8-hd", "minimax-music-v3.0"}},
		{303, constant.ChannelTypeVolcEngine, strPtr("https://ark.ap-southeast.bytepluses.com"), []string{"企业"}, []string{"dola-seedream-5-5-261028", "dola-seedream-5-0-pro-260628", "dola-seedream-5-0-flash-260915"}},
		{304, constant.ChannelTypeDoubaoVideo, strPtr("https://ark.cn-beijing.volces.com"), []string{"企业", "seedance"}, []string{seedance20.ID, seedance20Fast.ID}},
		{305, constant.ChannelTypeOpenAI, strPtr("https://api.example.invalid"), []string{"global"}, []string{"midjourney-v8.2"}},
	}
	for _, ch := range channels {
		require.NoError(t, db.Create(&model.Channel{
			Id: ch.id, Type: ch.chType, BaseURL: ch.baseURL, Status: common.ChannelStatusEnabled,
			Group: strings.Join(ch.groups, ","), Models: strings.Join(ch.models, ","),
		}).Error)
		for _, group := range ch.groups {
			for _, m := range ch.models {
				require.NoError(t, db.Create(&model.Ability{ChannelId: ch.id, Group: group, Model: m, Enabled: true}).Error)
			}
		}
	}
	model.RefreshPricing()

	user := &model.User{Username: "pricing-est-user", Password: "fixture-password", Group: "seedance", AffCode: "estu1", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	globalUser := &model.User{Username: "pricing-est-global-user", Password: "fixture-password", Group: ratio_setting.GlobalUSDPricebookGroup, AffCode: "estu2", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(globalUser).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: globalUser.Id, Market: model.WalletMarketGlobal, Quota: 100000}).Error)

	entToken := &model.Token{UserId: user.Id, Key: "entpricingestimate123456", Name: "ent", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(entToken).Error)
	limitedEntToken := &model.Token{UserId: user.Id, Key: "limentpricingestimate1234", Name: "liment", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup, ModelLimitsEnabled: true, ModelLimits: h3Turbo.ID}
	require.NoError(t, db.Create(limitedEntToken).Error)
	domToken := &model.Token{UserId: user.Id, Key: "dompricingestimate123456", Name: "dom", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketDomestic, Group: "seedance"}
	require.NoError(t, db.Create(domToken).Error)
	globalToken := &model.Token{UserId: globalUser.Id, Key: "glbpricingestimate123456", Name: "glb", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketGlobal, Group: ratio_setting.GlobalUSDPricebookGroup}
	require.NoError(t, db.Create(globalToken).Error)

	router := gin.New()
	router.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.POST("/v1/pricing/estimate", middleware.TokenAuth(), EstimatePricing)

	postEstimate := func(host, key string, rawBody []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://"+host+"/v1/pricing/estimate", bytes.NewReader(rawBody))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer sk-"+key)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("rejects unauthenticated requests", func(t *testing.T) {
		rec := postEstimate("beeftv.app", "", []byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":5}]}`))
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("validates request shape and returns 400", func(t *testing.T) {
		tooMany := PricingEstimateRequest{Targets: make([]PricingEstimateTarget, 2001)}
		for i := range tooMany.Targets {
			tooMany.Targets[i] = PricingEstimateTarget{Model: h3Turbo.ID, Kind: "video", Resolution: "768p", Seconds: 5}
		}
		tooManyBytes, err := common.Marshal(tooMany)
		require.NoError(t, err)

		invalidBodies := [][]byte{
			[]byte(`{invalid`),
			[]byte(`{"targets":[]}`),
			tooManyBytes,
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"text"}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","count":-1}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","referenceImages":-1}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","referenceVideos":-1}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","seconds":-2}]}`),
			[]byte(`{"targets":[{"model":"minimax-speech-2.8-hd","kind":"audio","characters":-5}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":1e308,"count":10}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":86401}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":5,"count":10001}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":5,"referenceImages":1001}]}`),
			[]byte(`{"targets":[{"model":"minimax-h3","kind":"video","resolution":"768p","seconds":5,"referenceVideos":1001}]}`),
			[]byte(`{"targets":[{"model":"minimax-speech-2.8-hd","kind":"audio","characters":10000001}]}`),
		}
		for _, body := range invalidBodies {
			rec := postEstimate("beeftv.app", entToken.Key, body)
			require.Equal(t, http.StatusBadRequest, rec.Code, string(body))
			require.Contains(t, rec.Body.String(), `"invalid_request"`, string(body))
		}
	})

	t.Run("enterprise comprehensive batch matches client pricing engine 100%", func(t *testing.T) {
		reqBody, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "minimax-h3", Kind: "video", Resolution: "768p", Seconds: 6, ReferenceImages: 7},
				{Model: "minimax-h3-max-turbo", Kind: "video", Resolution: "1080", Seconds: 10},
				{Model: "minimax-h3-max", Kind: "video", Resolution: "768p", Seconds: 5, ReferenceImages: 1},
				{Model: "seedance-2.0", Kind: "video", Resolution: "720p", Seconds: 5},
				{Model: "seedance-2.0-fast", Kind: "video", Resolution: "480p", Seconds: 10, Count: 2},
				{Model: "seedance-2.0", Kind: "video", Resolution: "720p", Seconds: 5, ReferenceVideos: 1},
				{Model: "wan3.0-video", Kind: "video", Resolution: "720p", Seconds: 5},
				{Model: "wan3.0-video", Kind: "video", Resolution: "720p", Seconds: 5, ReferenceVideos: 1},
				{Model: "kling-video-v3", Kind: "video", Resolution: "1080p", Seconds: 5},
				{Model: "minimax-h3", Kind: "video", Resolution: "768p"},
				{Model: "gpt-image-2", Kind: "image", Size: "1024x1024", Quality: "low", Count: 4, ReferenceImages: 2},
				{Model: "gpt-image-2", Kind: "image", Size: "2048x2048", Quality: "high", Count: 3},
				{Model: "gpt-image-2.5", Kind: "image", Size: "1536x1024", Quality: "auto"},
				{Model: "dola-seedream-5-5-261028", Kind: "image", Size: "2K", ReferenceImages: 1},
				{Model: "dola-seedream-5-5-261028", Kind: "image", Size: "2000x1300"},
				{Model: "dola-seedream-5-5-261028", Kind: "image", Size: "2000x1304"},
				{Model: "dola-seedream-5-0-pro-260628", Kind: "image", Size: "2K", ReferenceImages: 3},
				{Model: "dola-seedream-5-0-flash-260915", Kind: "image", Layers: true},
				{Model: "midjourney-v8.2", Kind: "image", Count: 4},
				{Model: "minimax-speech-2.8-hd", Kind: "audio", Characters: 100},
				{Model: "minimax-speech-2.8-hd", Kind: "audio"},
				{Model: "minimax-music-v3.0", Kind: "audio", Count: 2},
				{Model: "topaz-proteus", Kind: "video"},
				{Model: "unknown-model", Kind: "image"},
			},
		})
		require.NoError(t, err)

		rec := postEstimate("beeftv.app", entToken.Key, reqBody)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))

		var resp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 24)

		// 0: minimax-h3 per-second + paid refs
		require.NotNil(t, resp.Items[0].Amount)
		require.Equal(t, 5.2895, *resp.Items[0].Amount)
		require.Equal(t, "768p ¥0.6103/秒 × 6 秒 + 参考图 2 张 × ¥0.8138", resp.Items[0].Basis)
		require.Equal(t, "预计 ¥5.29", resp.Items[0].Label)
		require.Equal(t, "预计 ¥5.29（768p ¥0.6103/秒 × 6 秒 + 参考图 2 张 × ¥0.8138）", resp.Items[0].Text)

		// 1: minimax-h3-max-turbo resolution without p suffix
		require.NotNil(t, resp.Items[1].Amount)
		require.Equal(t, 4.8826, *resp.Items[1].Amount)
		require.Equal(t, "1080p ¥0.4883/秒 × 10 秒", resp.Items[1].Basis)

		// 2: minimax-h3-max with reference_invoice reservation
		require.Nil(t, resp.Items[2].Amount)
		require.NotNil(t, resp.Items[2].Reserve)
		require.Equal(t, 20.3442, *resp.Items[2].Reserve)
		require.Equal(t, "先扣 ¥20.34", resp.Items[2].Label)
		require.Equal(t, "参考生成先扣 ¥20.34，出账后按实际美元账单 × 6.7814 × 1.5 结算", resp.Items[2].Basis)

		// 3: seedance-2.0 token converted per second
		require.NotNil(t, resp.Items[3].Amount)
		require.Equal(t, 4.968, *resp.Items[3].Amount)
		require.True(t, resp.Items[3].Approx)
		require.Equal(t, "720p ¥0.9936/秒 × 5 秒，按 Token 折算", resp.Items[3].Basis)

		// 4: seedance-2.0-fast count=2
		require.NotNil(t, resp.Items[4].Amount)
		require.Equal(t, 4.4194, *resp.Items[4].Amount)
		require.True(t, resp.Items[4].Approx)
		require.Equal(t, "每个 480p ¥0.221/秒 × 10 秒，共 2 个，按 Token 折算", resp.Items[4].Basis)

		// 5: seedance-2.0 with ref video
		require.Nil(t, resp.Items[5].Amount)
		require.True(t, resp.Items[5].Variable)
		require.Equal(t, "按量结算", resp.Items[5].Label)
		require.Equal(t, "含参考视频，生成与参考视频合并按实际视频 Token 结算（720p ¥28/百万 Token）；参考视频较短时按最低时长保底，总价不低于无参考视频", resp.Items[5].Basis)

		// 6 & 7: wan3.0-video without & with ref video
		require.NotNil(t, resp.Items[6].Amount)
		require.Equal(t, 4.05, *resp.Items[6].Amount)
		require.Equal(t, "720p ¥0.81/秒 × 5 秒", resp.Items[6].Basis)
		require.Nil(t, resp.Items[7].Amount)
		require.True(t, resp.Items[7].Variable)
		require.Equal(t, "含参考视频，按生成和参考视频的实际秒数结算（720p ¥0.81/秒）", resp.Items[7].Basis)

		// 8: kling unlisted resolution
		require.Nil(t, resp.Items[8].Amount)
		require.Equal(t, "1080p 暂无价格", resp.Items[8].Basis)

		// 9: minimax-h3 model-chosen duration
		require.Nil(t, resp.Items[9].Amount)
		require.True(t, resp.Items[9].Variable)
		require.Equal(t, "时长由模型决定，按实际时长结算", resp.Items[9].Basis)

		// 10-12: gpt-image-2 & gpt-image-2.5
		require.NotNil(t, resp.Items[10].Amount, resp.Items[10].Text)
		require.Equal(t, 1.7, *resp.Items[10].Amount)
		require.Equal(t, "1K 低质量 ¥0.35/张 × 4 张 + 参考图 2 张 × ¥0.15", resp.Items[10].Basis)
		require.NotNil(t, resp.Items[11].Amount, resp.Items[11].Text)
		require.Equal(t, 13.2, *resp.Items[11].Amount)
		require.Equal(t, "预计 ¥13.2（2K 高质量 ¥4.4/张 × 3 张）", resp.Items[11].Text)
		require.NotNil(t, resp.Items[12].Amount, resp.Items[12].Text)
		require.Equal(t, 0.4, *resp.Items[12].Amount)
		require.Equal(t, "1K 中质量 ¥0.4/张 × 1 张", resp.Items[12].Basis)

		// 13-15: seedream 5.5 first ref billed & 2601123 pixel boundary
		require.NotNil(t, resp.Items[13].Amount, resp.Items[13].Text)
		require.Equal(t, 0.0292, *resp.Items[13].Amount)
		require.Equal(t, "2K ¥0.0237/张 × 1 张 + 参考图 1 张 × ¥0.0054", resp.Items[13].Basis)
		require.NotNil(t, resp.Items[14].Amount, resp.Items[14].Text)
		require.Equal(t, 0.0136, *resp.Items[14].Amount)
		require.Equal(t, "1K ¥0.0136/张 × 1 张", resp.Items[14].Basis)
		require.NotNil(t, resp.Items[15].Amount, resp.Items[15].Text)
		require.Equal(t, 0.0237, *resp.Items[15].Amount)
		require.Equal(t, "2K ¥0.0237/张 × 1 张", resp.Items[15].Basis)

		// 16: seedream 5.0 pro first ref free
		require.NotNil(t, resp.Items[16].Amount, resp.Items[16].Text)
		require.Equal(t, 0.1953, *resp.Items[16].Amount)
		require.Equal(t, "2K ¥0.1831/张 × 1 张 + 参考图 2 张 × ¥0.0061", resp.Items[16].Basis)

		// 17: seedream 5.0 flash layers
		require.Nil(t, resp.Items[17].Amount)
		require.True(t, resp.Items[17].Variable)
		require.Equal(t, "每层 ¥0.0366", resp.Items[17].Label)
		require.Equal(t, "图层拆分按实际拆出的图层数计费，每层 ¥0.0366", resp.Items[17].Basis)

		// 18: midjourney flat image
		require.NotNil(t, resp.Items[18].Amount, resp.Items[18].Text)
		require.Equal(t, 1.62, *resp.Items[18].Amount)
		require.Equal(t, "¥0.405/张 × 4 张", resp.Items[18].Basis)

		// 19 & 20: speech audio & empty speech
		require.NotNil(t, resp.Items[19].Amount, resp.Items[19].Text)
		require.Equal(t, 0.035, *resp.Items[19].Amount)
		require.True(t, resp.Items[19].Approx)
		require.Equal(t, "100 字 × ¥350/百万字", resp.Items[19].Basis)
		require.Nil(t, resp.Items[20].Amount)
		require.Equal(t, "台词为空，暂无价格", resp.Items[20].Basis)

		// 21: music audio
		require.NotNil(t, resp.Items[21].Amount, resp.Items[21].Text)
		require.Equal(t, 2.0, *resp.Items[21].Amount)
		require.Equal(t, "¥1/次 × 2 次", resp.Items[21].Basis)

		// 22: topaz-proteus invoice reservation excluded from summary amount
		require.Nil(t, resp.Items[22].Amount)
		require.NotNil(t, resp.Items[22].Reserve)
		require.Equal(t, 27.1256, *resp.Items[22].Reserve)
		require.Equal(t, "先扣 ¥27.13，账单核对后按实际结算", resp.Items[22].Basis)

		// 23: unknown model
		require.Nil(t, resp.Items[23].Amount)
		require.Equal(t, "暂无价格", resp.Items[23].Basis)

		// Summary
		require.Equal(t, 15, resp.Summary.Priced)
		require.Equal(t, 9, resp.Summary.Unknown)
		require.True(t, resp.Summary.Approx)
		require.Equal(t, 42.8263, resp.Summary.Amount)
		require.Equal(t, "预计费用：已知部分约 ¥42.83，另有 4 项按实际用量结算、5 项暂无价格", resp.Summary.Text)
	})

	t.Run("midjourney tiered-only 1K/2K and flat-only 2K fail-closed estimates", func(t *testing.T) {
		// Flat-only book must fail closed on 2K and invalid sizes/qualities.
		flatReq, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "midjourney-v8.2", Kind: "image", Size: "2048x2048", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "1456x816", Quality: "hd", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "4K", Count: 4},
			},
		})
		require.NoError(t, err)
		flatRec := postEstimate("beeftv.app", entToken.Key, flatReq)
		require.Equal(t, http.StatusOK, flatRec.Code, flatRec.Body.String())
		var flatResp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(flatRec.Body.Bytes(), &flatResp))
		require.Len(t, flatResp.Items, 3)
		require.Nil(t, flatResp.Items[0].Amount)
		require.Equal(t, "2K 暂无价格", flatResp.Items[0].Basis)
		require.Nil(t, flatResp.Items[1].Amount)
		require.Equal(t, "2K 暂无价格", flatResp.Items[1].Basis)
		require.Nil(t, flatResp.Items[2].Amount)

		// Tiered-only book (without flat "midjourney-v8.2" key) must still resolve and quote.
		tieredBook := map[string]ratio_setting.EnterpriseCNYModelPrice{}
		for k, v := range book {
			if k == "midjourney-v8.2" {
				continue
			}
			tieredBook[k] = v
		}
		tieredBook["midjourney-v8.2/standard/1K"] = ratio_setting.EnterpriseCNYModelPrice{WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.405)}}
		tieredBook["midjourney-v8.2/standard/2K"] = ratio_setting.EnterpriseCNYModelPrice{WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: fixedPtr(0.513)}}
		rawTiered, err := common.Marshal(tieredBook)
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawTiered)))
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(bookRaw)))
		})

		reqBody, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "midjourney-v8.2", Kind: "image", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "1680x720", Count: 4, ReferenceImages: 1},
				{Model: "midjourney-v8.2", Kind: "image", Size: "16:9", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "2048x2048", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "2944x1648", Count: 4, ReferenceImages: 1},
				{Model: "midjourney-v8.2", Kind: "image", Size: "1456x816", Quality: "hd", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "4K", Count: 4},
				{Model: "midjourney-v8.2", Kind: "image", Size: "1024x1024", Quality: "high", Count: 4},
			},
		})
		require.NoError(t, err)
		rec := postEstimate("beeftv.app", entToken.Key, reqBody)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 8)
		for _, idx := range []int{0, 1, 2} {
			require.NotNil(t, resp.Items[idx].Amount, "idx=%d %s", idx, resp.Items[idx].Text)
			require.Equal(t, 1.62, *resp.Items[idx].Amount)
			require.Equal(t, "1K ¥0.405/张 × 4 张", resp.Items[idx].Basis)
		}
		for _, idx := range []int{3, 4, 5} {
			require.NotNil(t, resp.Items[idx].Amount, "idx=%d %s", idx, resp.Items[idx].Text)
			require.Equal(t, 2.052, *resp.Items[idx].Amount)
			require.Equal(t, "2K ¥0.513/张 × 4 张", resp.Items[idx].Basis)
		}
		require.Nil(t, resp.Items[6].Amount)
		require.Nil(t, resp.Items[7].Amount)
	})

	t.Run("wire JSON shape matches pinned client contract", func(t *testing.T) {
		body, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "minimax-h3-max-turbo", Kind: "video", Resolution: "768p", Seconds: 5},
				{Model: "minimax-h3-max", Kind: "video", Resolution: "768p", Seconds: 5, ReferenceImages: 1},
				{Model: "unknown-model", Kind: "image"},
			},
		})
		require.NoError(t, err)
		rec := postEstimate("beeftv.app", entToken.Key, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		raw := rec.Body.String()
		require.Contains(t, raw, `"amount":1.2207`)
		require.Contains(t, raw, `"amount":null,"label":"先扣 ¥20.34"`)
		require.Contains(t, raw, `"reserve":20.3442`)
		require.Contains(t, raw, `{"amount":null,"basis":"暂无价格","text":"暂无价格"}`)
		require.Contains(t, raw, `"summary":{"amount":1.2207,"priced":1,"unknown":2,"text":"预计费用：已知部分¥1.22，另有 2 项暂无价格"}`)
	})

	t.Run("enforces token model allowlist", func(t *testing.T) {
		body, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: h3Turbo.ID, Kind: "video", Resolution: "768p", Seconds: 5},
				{Model: h3Base.ID, Kind: "video", Resolution: "768p", Seconds: 5},
			},
		})
		require.NoError(t, err)
		rec := postEstimate("beeftv.app", limitedEntToken.Key, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.Items[0].Amount)
		require.Equal(t, 1.2207, *resp.Items[0].Amount)
		require.Nil(t, resp.Items[1].Amount)
		require.Equal(t, "暂无价格", resp.Items[1].Basis)
		require.Equal(t, 1, resp.Summary.Priced)
		require.Equal(t, 1, resp.Summary.Unknown)
	})

	t.Run("domestic CNY group resolves live video pricing", func(t *testing.T) {
		body, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "seedance-2.0", Kind: "video", Resolution: "720p", Seconds: 5},
			},
		})
		require.NoError(t, err)
		rec := postEstimate("beefapi.cn", domToken.Key, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		require.NotNil(t, resp.Items[0].Amount)
		require.Equal(t, 4.968, *resp.Items[0].Amount)
		require.Equal(t, "预计费用：约 ¥4.97", resp.Summary.Text)
	})

	t.Run("global USD market quotes in USD without CNY symbol", func(t *testing.T) {
		body, err := common.Marshal(PricingEstimateRequest{
			Targets: []PricingEstimateTarget{
				{Model: "midjourney-v8.2", Kind: "image", Count: 4},
			},
		})
		require.NoError(t, err)
		rec := postEstimate("global.beefapi.com", globalToken.Key, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp PricingEstimateResponse
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.Len(t, resp.Items, 1)
		require.Equal(t, "USD", resp.Currency)
		require.NotNil(t, resp.Items[0].Amount)
		require.NotContains(t, resp.Items[0].Text, "¥")
		require.Contains(t, resp.Items[0].Text, "$")
		require.NotContains(t, resp.Summary.Text, "¥")
		require.Contains(t, resp.Summary.Text, "$")
	})
}

func TestBeefTVPricingEstimateHelperEdgeCases(t *testing.T) {
	t.Run("summarize variants", func(t *testing.T) {
		exactAmt := 0.35
		approxAmt := 4.968
		exact := PricingEstimateItem{Amount: &exactAmt, Label: "预计 ¥0.35"}
		approx := PricingEstimateItem{Amount: &approxAmt, Approx: true, Label: "约 ¥4.97"}
		missing := pricingUnknown("暂无价格")
		variable := pricingVariableUnknown("¥20/百万 Token", "按实际音频 Token 结算（¥20/百万 Token）")

		require.Equal(t, "预计费用：¥0.35", summarizePricingEstimates([]PricingEstimateItem{exact}).Text)
		require.Equal(t, "预计费用：约 ¥5.32", summarizePricingEstimates([]PricingEstimateItem{approx, exact}).Text)
		require.Equal(t, "预计费用：已知部分约 ¥5.32，另有 1 项暂无价格", summarizePricingEstimates([]PricingEstimateItem{approx, exact, missing}).Text)
		require.Equal(t, "预计费用：暂无价格，按所选渠道实际计费", summarizePricingEstimates([]PricingEstimateItem{missing}).Text)
		require.Equal(t, "预计费用：按实际用量结算（详见各项单价说明）", summarizePricingEstimates([]PricingEstimateItem{variable}).Text)
		require.Equal(t, "预计费用：1 项按实际用量结算，另有 1 项暂无价格", summarizePricingEstimates([]PricingEstimateItem{variable, missing}).Text)
		require.Equal(t, "预计费用：已知部分¥0.35，另有 1 项按实际用量结算", summarizePricingEstimates([]PricingEstimateItem{exact, variable}).Text)
		require.Equal(t, "预计费用：已知部分¥0.35，另有 1 项按实际用量结算、1 项暂无价格", summarizePricingEstimates([]PricingEstimateItem{exact, variable, missing}).Text)
	})

	t.Run("video resolution missing and token without conversion", func(t *testing.T) {
		row := enterpriseModelPrice{
			ModelName: "custom-token-video",
			Mode:      "video_tokens",
			VideoTokenRates: []ratio_setting.VideoTokenRate{
				{Resolution: "720p", OutputCNY: 47.4698, InputCNY: 30.85537},
			},
		}
		table, ok := pricingTableFromEnterpriseRow(row)
		require.True(t, ok)

		noRes := quotePricingTarget(table, PricingEstimateTarget{Kind: "video", Seconds: 5})
		require.Nil(t, noRes.Amount)
		require.Equal(t, "分辨率未定，暂无价格", noRes.Basis)

		noConv := quotePricingTarget(table, PricingEstimateTarget{Kind: "video", Resolution: "720p", Seconds: 5})
		require.Nil(t, noConv.Amount)
		require.True(t, noConv.Variable)
		require.Equal(t, "720p 按实际视频 Token 结算（¥47.4698/百万 Token）", noConv.Basis)
	})

	t.Run("video_tokens with reference video quotes combined duration with no-ref floor", func(t *testing.T) {
		outSec, inSec := 0.9072, 0.54
		row := enterpriseModelPrice{
			ModelName: "seedance-2.5-flash",
			Mode:      "video_tokens",
			VideoTokenRates: []ratio_setting.VideoTokenRate{
				{Resolution: "720p", OutputCNY: 42, InputCNY: 25},
			},
			VideoOfficial: []enterpriseVideoOfficial{
				{Resolution: "720p", OutputPerSecondCNY: &outSec, InputPerSecondCNY: &inSec},
			},
		}
		table, ok := pricingTableFromEnterpriseRow(row)
		require.True(t, ok)

		// Normal case: 10s output + 10.03s reference video -> 20.03 * 0.54 = 10.8162
		normal := quotePricingTarget(table, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 10, ReferenceVideos: 1, ReferenceVideoSeconds: 10.03,
		})
		require.NotNil(t, normal.Amount)
		require.True(t, normal.Approx)
		require.InDelta(t, 10.8162, *normal.Amount, 0.001)
		require.Contains(t, normal.Basis, "生成 10 秒 + 参考视频 10.03 秒")
		require.NotContains(t, normal.Basis, "保底")

		// Short reference video: 10s output + 2s ref -> 12 * 0.54 = 6.48 < 10 * 0.9072 = 9.072 (floored!)
		shortRef := quotePricingTarget(table, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 10, ReferenceVideos: 1, ReferenceVideoSeconds: 2,
		})
		require.NotNil(t, shortRef.Amount)
		require.True(t, shortRef.Approx)
		require.InDelta(t, 9.072, *shortRef.Amount, 0.001)
		require.Contains(t, shortRef.Basis, "不低于无参考视频保底")

		// Count > 1 keeps ", 按 Token 折算" after count suffix
		multi := quotePricingTarget(table, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 10, ReferenceVideos: 1, ReferenceVideoSeconds: 10.03, Count: 2,
		})
		require.NotNil(t, multi.Amount)
		require.True(t, multi.Approx)
		require.InDelta(t, 21.6324, *multi.Amount, 0.001)
		require.True(t, strings.HasPrefix(multi.Basis, "每个 "), multi.Basis)
		require.True(t, strings.HasSuffix(multi.Basis, "，共 2 个，按 Token 折算"), multi.Basis)

		// SourceDurationSeconds fallback appends source-duration note
		fromSrc := quotePricingTarget(table, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 0, SourceDurationSeconds: 10, ReferenceVideos: 1, ReferenceVideoSeconds: 10.03,
		})
		require.NotNil(t, fromSrc.Amount)
		require.True(t, fromSrc.Approx)
		require.InDelta(t, 10.8162, *fromSrc.Amount, 0.001)
		require.True(t, strings.HasSuffix(fromSrc.Basis, "，按 Token 折算（生成时长随原视频估算）"), fromSrc.Basis)

		// Unknown reference video duration stays variable unknown
		noDur := quotePricingTarget(table, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 10, ReferenceVideos: 1,
		})
		require.Nil(t, noDur.Amount)
		require.True(t, noDur.Variable)

		// Missing VideoOfficial conversion stays variable unknown
		rowNoOfficial := row
		rowNoOfficial.VideoOfficial = nil
		tableNoOff, ok := pricingTableFromEnterpriseRow(rowNoOfficial)
		require.True(t, ok)
		noOff := quotePricingTarget(tableNoOff, PricingEstimateTarget{
			Kind: "video", Resolution: "720p", Seconds: 10, ReferenceVideos: 1, ReferenceVideoSeconds: 10.03,
		})
		require.Nil(t, noOff.Amount)
		require.True(t, noOff.Variable)
	})

	t.Run("image table validation rejects invalid negative prices", func(t *testing.T) {
		neg := -1.0
		_, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  "bad",
			Mode:       "per_request",
			PerRequest: &neg,
		})
		require.False(t, ok)

		_, ok = pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName: "bad-image",
			Mode:      "per_request",
			ImagePriceTable: &types.ImagePriceTable{
				Output: map[string]map[string]float64{"low": {"1K": 0}},
			},
		})
		require.False(t, ok)
	})

	t.Run("numeric overflow guards never produce Inf or NaN", func(t *testing.T) {
		_, _, ok := pricingImagePixels("2000000X2000000")
		require.False(t, ok)
		w, h, ok := pricingImagePixels("1000000X1000000")
		require.True(t, ok)
		require.Equal(t, 1_000_000, w)
		require.Equal(t, 1_000_000, h)

		infKnown := pricingKnown(math.Inf(1), false, "huge")
		require.Nil(t, infKnown.Amount)
		require.Equal(t, "参数超出范围，暂无价格", infKnown.Basis)

		nanReserved := pricingReserved(math.NaN(), "bad")
		require.Nil(t, nanReserved.Reserve)
		require.Equal(t, "参数超出范围，暂无价格", nanReserved.Basis)

		infReserved := pricingReserved(math.Inf(1), "huge")
		require.Nil(t, infReserved.Reserve)
		require.Equal(t, "参数超出范围，暂无价格", infReserved.Basis)
	})

	t.Run("tencent OG image 1088px short side stays in 1K tier", func(t *testing.T) {
		tbl := &pricingImageTable{DefaultSize: "1K"}
		require.Equal(t, "1K", pricingImageTier(tbl, "gpt-image-2.6", "1088x1088", "", false))
		require.Equal(t, "1K", pricingImageTier(tbl, " gpt-image-2.6 ", "1088x1088", "", false))
		require.Equal(t, "1K", pricingImageTier(tbl, "gpt-image-2.5", "1536x1088", "", false))
		require.Equal(t, "1K", pricingImageTier(tbl, "tencent-og-image2.6-flare", "1088x1088", "", false))
		require.Equal(t, "2K", pricingImageTier(tbl, "gpt-image-2.6", "1104x1104", "", false))
		require.Equal(t, "2K", pricingImageTier(tbl, "other-image-model", "1088x1088", "", false))
		// Seedream rejects bare colon ratios rather than quoting 1K.
		require.Equal(t, "", pricingImageTier(&pricingImageTable{DefaultSize: "2K"}, "dola-seedream-5-5-261028", "16:9", "", true))
	})

	t.Run("midjourney estimate trims model name, forces 4-image batches, and handles mixed flat+2K books", func(t *testing.T) {
		tbl := &pricingQuoteTable{
			Image: &pricingImageTable{
				Output:         map[string]map[string]float64{"standard": {"1K": 0.405, "2K": 0.81}},
				DefaultQuality: "standard",
				DefaultSize:    "1K",
			},
		}
		omitted := quotePricingTarget(tbl, PricingEstimateTarget{Model: " midjourney-v8.2 ", Kind: "image", Size: "1024x1024"})
		require.NotNil(t, omitted.Amount)
		require.InDelta(t, 1.62, *omitted.Amount, 1e-6)

		hd8 := quotePricingTarget(tbl, PricingEstimateTarget{Model: "midjourney-v8.2", Kind: "image", Size: "2048x2048", Count: 8})
		require.NotNil(t, hd8.Amount)
		require.InDelta(t, 6.48, *hd8.Amount, 1e-6)

		badCount := quotePricingTarget(tbl, PricingEstimateTarget{Model: "midjourney-v8.2", Kind: "image", Size: "1024x1024", Count: 5})
		require.Nil(t, badCount.Amount)
	})

	t.Run("per-minute Seed Audio 1.5 modes quote rate or duration estimate across audio and video kinds", func(t *testing.T) {
		synthRate := 1.0172
		synthTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  ratio_setting.SeedAudio15,
			Mode:       "per_request",
			Unit:       "minute",
			PerRequest: &synthRate,
		})
		require.True(t, ok)
		synthEst := quotePricingTarget(synthTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15, Kind: "audio"})
		require.Nil(t, synthEst.Amount)
		require.True(t, synthEst.Variable)
		require.Equal(t, "¥1.02/分钟", synthEst.Label)
		require.Contains(t, synthEst.Text, "¥1.0172/分钟")

		dubRate := 6.1033
		dubTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  ratio_setting.SeedAudio15VideoDubbing,
			Mode:       "per_request",
			Unit:       "minute",
			PerRequest: &dubRate,
		})
		require.True(t, ok)
		dubNoDur := quotePricingTarget(dubTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15VideoDubbing, Kind: "audio"})
		require.Nil(t, dubNoDur.Amount)
		require.True(t, dubNoDur.Variable)
		require.Equal(t, "¥6.1/分钟", dubNoDur.Label)

		dub15s := quotePricingTarget(dubTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15VideoDubbing, Kind: "audio", Seconds: 15})
		require.NotNil(t, dub15s.Amount)
		require.True(t, dub15s.Approx)
		require.InDelta(t, 1.5258, *dub15s.Amount, 1e-4)
		require.Equal(t, "约 ¥1.53", dub15s.Label)
		require.Contains(t, dub15s.Basis, "15 秒")

		transRate := 4.0688
		transTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  ratio_setting.SeedAudio15VideoTranslation,
			Mode:       "per_request",
			Unit:       "minute",
			PerRequest: &transRate,
		})
		require.True(t, ok)
		transNoDur := quotePricingTarget(transTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15VideoTranslation, Kind: "video"})
		require.Nil(t, transNoDur.Amount)
		require.True(t, transNoDur.Variable)
		require.Equal(t, "¥4.07/分钟", transNoDur.Label)

		trans15s := quotePricingTarget(transTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15VideoTranslation, Kind: "video", Seconds: 15})
		require.NotNil(t, trans15s.Amount)
		require.True(t, trans15s.Approx)
		require.InDelta(t, 1.0172, *trans15s.Amount, 1e-4)
		require.Equal(t, "约 ¥1.02", trans15s.Label)

		stemRate := 0.3391
		stemTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  ratio_setting.SeedAudio15StemSeparation,
			Mode:       "per_request",
			Unit:       "minute",
			PerRequest: &stemRate,
		})
		require.True(t, ok)
		stem30s := quotePricingTarget(stemTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15StemSeparation, Kind: "audio", Seconds: 30})
		require.Nil(t, stem30s.Amount)
		require.True(t, stem30s.Variable)
		require.Equal(t, "¥0.3391/分钟", stem30s.Label)
		require.Contains(t, stem30s.Text, "每条音轨约 ¥0.1696")

		// Kind mismatch (e.g. kind=image) must still honor per-minute unit rather than misquoting per-image.
		mismatch := quotePricingTarget(synthTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15, Kind: "image"})
		require.Nil(t, mismatch.Amount)
		require.True(t, mismatch.Variable)
		require.Equal(t, "¥1.02/分钟", mismatch.Label)
	})

	t.Run("buildGroupPriceRow builds minute-unit Seed Audio rows and fails closed on invalid FX without fixed price", func(t *testing.T) {
		origFX := operation_setting.USDExchangeRate
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			operation_setting.USDExchangeRate = origFX
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		})
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))

		operation_setting.USDExchangeRate = 6.7814
		row, ok := buildGroupPriceRow(model.Pricing{ModelName: ratio_setting.SeedAudio15VideoTranslation}, "default", nil, true)
		require.True(t, ok)
		require.Equal(t, "per_request", row.Mode)
		require.Equal(t, "minute", row.Unit)
		require.NotNil(t, row.PerRequest)
		require.InDelta(t, 0.60*6.7814, *row.PerRequest, 1e-4)

		table, ok := pricingTableFromEnterpriseRow(row)
		require.True(t, ok)
		est := quotePricingTarget(table, PricingEstimateTarget{Model: ratio_setting.SeedAudio15VideoTranslation, Kind: "video", Seconds: 15})
		require.NotNil(t, est.Amount)
		require.Equal(t, "约 ¥1.02", est.Label)

		// Invalid FX with empty pricebook must fail closed rather than emitting a broken 0/nil row.
		operation_setting.USDExchangeRate = 0
		_, ok = buildGroupPriceRow(model.Pricing{ModelName: ratio_setting.SeedAudio15}, "default", nil, false)
		require.False(t, ok)
	})

	t.Run("quotes seed-audio-1.0 as variable audio tokens instead of underquoting by characters", func(t *testing.T) {
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		})
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
			"seed-audio-1.0":{"input_cny":20,"output_cny":0,"cache_read_cny":0,"cache_write_cny":0},
			"minimax-speech-2.8-hd":{"input_cny":350,"output_cny":0,"cache_read_cny":0,"cache_write_cny":0}
		}`))
		rows := enterprisePriceRows([]model.Pricing{
			{ModelName: "seed-audio-1.0"},
			{ModelName: "minimax-speech-2.8-hd"},
		})
		byName := map[string]enterpriseModelPrice{}
		for _, r := range rows {
			byName[r.ModelName] = r
		}
		require.Equal(t, "audio_tokens", byName["seed-audio-1.0"].Unit)
		require.Empty(t, byName["minimax-speech-2.8-hd"].Unit)

		saTable, ok := pricingTableFromEnterpriseRow(byName["seed-audio-1.0"])
		require.True(t, ok)
		saEst := quotePricingTarget(saTable, PricingEstimateTarget{Model: "seed-audio-1.0", Kind: "audio", Characters: 6})
		require.Nil(t, saEst.Amount)
		require.Nil(t, saEst.Reserve)
		require.True(t, saEst.Variable)
		require.Equal(t, "¥20/百万 Token", saEst.Label)
		require.Contains(t, saEst.Text, "音频 Token")

		murekaPerM := 20.0
		murekaTable := &pricingQuoteTable{Mode: "tokens", Kind: "audio", Unit: "audio_tokens", InputPerMillion: &murekaPerM}
		murekaEst := quotePricingTarget(murekaTable, PricingEstimateTarget{Model: ratio_setting.MurekaMusicV95Model, Kind: "audio", Count: 1})
		require.True(t, murekaEst.Variable)
		require.Nil(t, murekaEst.Amount)
		require.NotNil(t, murekaEst.Reserve)
		require.InDelta(t, 6.0, *murekaEst.Reserve, 1e-9)
		require.Equal(t, "先扣 ¥6 · 多退", murekaEst.Label)
		require.Contains(t, murekaEst.Basis, "需余额 ≥ ¥6")
		require.Contains(t, murekaEst.Text, "自动退差")
		require.Contains(t, murekaEst.Text, "¥20/百万音频 Token")
		murekaZero := quotePricingTarget(murekaTable, PricingEstimateTarget{Model: ratio_setting.MurekaMusicV95Model, Kind: "audio", Count: 0})
		require.NotNil(t, murekaZero.Reserve)
		require.InDelta(t, 6.0, *murekaZero.Reserve, 1e-9)
		murekaTwo := quotePricingTarget(murekaTable, PricingEstimateTarget{Model: ratio_setting.MurekaMusicV95Model, Kind: "audio", Count: 2})
		require.NotNil(t, murekaTwo.Reserve)
		require.InDelta(t, 12.0, *murekaTwo.Reserve, 1e-9)
		require.Equal(t, "先扣 ¥12 · 多退", murekaTwo.Label)

		// Global USD row must also carry audio_tokens unit and render English USD copy.
		usdRow := buildGlobalUSDPublicPriceRow(ratio_setting.MurekaMusicV95Model, ratio_setting.GlobalUSDModelPrice{
			Mode: "token", InputUSD: 20.0, OutputUSD: 0,
		})
		require.Equal(t, "audio_tokens", usdRow.Unit)
		usdTable, ok := pricingTableFromGlobalUSD(ratio_setting.MurekaMusicV95Model, ratio_setting.GlobalUSDModelPrice{
			Mode: "token", InputUSD: 20.0, OutputUSD: 0,
		})
		require.True(t, ok)
		usdItem := quotePricingTargetForCurrency(usdTable, PricingEstimateTarget{Model: ratio_setting.MurekaMusicV95Model, Kind: "audio", Count: 1}, true)
		usdResp := PricingEstimateResponse{
			Currency: "USD",
			Items:    []PricingEstimateItem{usdItem},
			Summary:  summarizePricingEstimatesForCurrency([]PricingEstimateItem{usdItem}, true),
		}
		require.Equal(t, "USD", usdResp.Currency)
		require.Equal(t, "Hold $6 · refund excess", usdResp.Items[0].Label)
		require.NotContains(t, usdResp.Items[0].Text, "¥")
		require.Contains(t, usdResp.Items[0].Text, "$6")
		require.NotContains(t, usdResp.Summary.Text, "¥")

		// Biz credits mode preserves "· 多退" on variable reserve labels.
		creditsResp := PricingEstimateResponse{
			Items:   []PricingEstimateItem{murekaEst},
			Summary: summarizePricingEstimates([]PricingEstimateItem{murekaEst}),
		}
		applyBizCreditsPricingEstimate(&creditsResp, 100)
		require.Equal(t, "先扣 600 积分 · 多退", creditsResp.Items[0].Label)
		require.Contains(t, creditsResp.Items[0].Text, "600 积分")

		mmTable, ok := pricingTableFromEnterpriseRow(byName["minimax-speech-2.8-hd"])
		require.True(t, ok)
		mmEst := quotePricingTarget(mmTable, PricingEstimateTarget{Model: "minimax-speech-2.8-hd", Kind: "audio", Characters: 10})
		require.NotNil(t, mmEst.Amount)
		require.InDelta(t, 0.0035, *mmEst.Amount, 1e-6)
	})

	t.Run("quotes nano-banana-3 1K/2K/4K/8K tiers and every reference image without Seedream misrouting", func(t *testing.T) {
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		})
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
			"nano-banana-3/standard/1K":{"fixed_cny":0.314},
			"nano-banana-3/standard/2K":{"fixed_cny":0.440},
			"nano-banana-3/standard/4K":{"fixed_cny":0.912},
			"nano-banana-3/standard/8K":{"fixed_cny":2.681},
			"nano-banana-3/reference":{"fixed_cny":0.0125}
		}`))
		rows := enterprisePriceRows([]model.Pricing{{ModelName: constant.NanoBanana3Model}})
		require.Len(t, rows, 1)
		require.Equal(t, "image", rows[0].DisplayKind)
		table, ok := pricingTableFromEnterpriseRow(rows[0])
		require.True(t, ok)

		q1k := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "1024x1024"})
		require.NotNil(t, q1k.Amount)
		require.InDelta(t, 0.314, *q1k.Amount, 1e-4)

		q4k := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "5440x3060", ReferenceImages: 1})
		require.NotNil(t, q4k.Amount)
		require.InDelta(t, 0.9245, *q4k.Amount, 1e-4)
		require.Contains(t, q4k.Basis, "4K")
		require.Contains(t, q4k.Basis, "参考图 1 张")

		q8k := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "8192x8192", ReferenceImages: 2})
		require.NotNil(t, q8k.Amount)
		require.InDelta(t, 2.706, *q8k.Amount, 1e-4)
		require.Contains(t, q8k.Basis, "8K")
		require.Contains(t, q8k.Basis, "参考图 2 张")

		// Ratio + explicit quality tier must quote the requested tier, never silently fall back to 1K.
		q8kRatio := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "16:9", Quality: "8K"})
		require.NotNil(t, q8kRatio.Amount)
		require.InDelta(t, 2.681, *q8kRatio.Amount, 1e-4)
		require.Contains(t, q8kRatio.Basis, "8K")

		q4kAuto := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "auto", Quality: "4K"})
		require.NotNil(t, q4kAuto.Amount)
		require.InDelta(t, 0.912, *q4kAuto.Amount, 1e-4)
		require.Contains(t, q4kAuto.Basis, "4K")

		// Unsupported arbitrary custom sizes return unknown instead of snapping.
		qCustom := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "3840x2160"})
		require.Nil(t, qCustom.Amount)

		// Layered SVG on nano-banana-3 always emits 2 outputs (.svg + .png preview) and settles at 2x tier price.
		q1kSVG := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "1024x1024", OutputFormat: "svg"})
		require.NotNil(t, q1kSVG.Amount)
		require.InDelta(t, 0.628, *q1kSVG.Amount, 1e-4)
		require.Equal(t, "预计 ¥0.628", q1kSVG.Label)
		require.Contains(t, q1kSVG.Basis, "× 2 张（分层 SVG 含预览图）")

		q2kSVGRefs := quotePricingTarget(table, PricingEstimateTarget{Model: constant.NanoBanana3Model, Kind: "image", Size: "2048x2048", OutputFormat: "SVG", ReferenceImages: 2})
		require.NotNil(t, q2kSVGRefs.Amount)
		require.InDelta(t, 0.905, *q2kSVGRefs.Amount, 1e-4)
		require.Contains(t, q2kSVGRefs.Basis, "分层 SVG")
		require.Contains(t, q2kSVGRefs.Basis, "参考图 2 张")

		// Non-nano-banana-3 image models declaring SVG (e.g. gpt-image-2.6) remain single-output.
		qOtherSVG := quotePricingTarget(table, PricingEstimateTarget{Model: "gpt-image-2.6", Kind: "image", Size: "1024x1024", OutputFormat: "svg"})
		require.NotNil(t, qOtherSVG.Amount)
		require.InDelta(t, 0.314, *qOtherSVG.Amount, 1e-4)
		require.NotContains(t, qOtherSVG.Basis, "分层 SVG")
	})

	t.Run("MiniMax speech weighted characters and Seed Audio 1.5 reserve disclosure", func(t *testing.T) {
		mmRate := 350.0
		mmTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName: "minimax-speech-2.8-hd",
			Mode:      "tokens",
			Unit:      "characters",
			Input:     &mmRate,
		})
		require.True(t, ok)
		weighted := quotePricingTarget(mmTable, PricingEstimateTarget{
			Model:              "minimax-speech-2.8-hd",
			Kind:               "audio",
			Characters:         100,
			WeightedCharacters: 200,
		})
		require.NotNil(t, weighted.Amount)
		require.InDelta(t, 0.07, *weighted.Amount, 1e-6)
		require.Contains(t, weighted.Basis, "200 计费字符")

		saRate := 1.0172
		saTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  ratio_setting.SeedAudio15,
			Mode:       "per_request",
			Unit:       "minute",
			PerRequest: &saRate,
		})
		require.True(t, ok)
		saEst := quotePricingTarget(saTable, PricingEstimateTarget{Model: ratio_setting.SeedAudio15, Kind: "audio"})
		require.NotNil(t, saEst.Reserve)
		require.InDelta(t, 6.1032, *saEst.Reserve, 1e-3)
		require.Contains(t, saEst.Basis, "预冻结上限")
	})

	t.Run("video HDR estimate fails closed across flat-second, zero-second, and token models and propagates in buildGroupPriceRow", func(t *testing.T) {
		// 1) Flat per-second model (e.g. video depth) rejects HDR.
		depthRate := 0.05
		depthTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:  "video-depth-anything-small-beeftv",
			Mode:       "per_request",
			Unit:       "second",
			PerRequest: &depthRate,
		})
		require.True(t, ok)
		depthHDR := quotePricingTarget(depthTable, PricingEstimateTarget{
			Model:        "video-depth-anything-small-beeftv",
			Kind:         "video",
			Seconds:      5,
			DynamicRange: "hdr",
		})
		require.Nil(t, depthHDR.Amount)
		require.False(t, depthHDR.Variable)
		require.Contains(t, depthHDR.Basis, "不支持 HDR")

		// 2) Resolution-tiered per-second model rejects HDR on unsupported resolution even when seconds == 0 (smart duration).
		primeTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName:           ratio_setting.HappyWanVideoPrimeModel,
			Mode:                "per_request",
			PerSecond:           map[string]float64{"720p": 0.8, "4k": 2.95},
			VideoInputPerSecond: map[string]float64{"720p": 0.48, "4k": 1.77},
			HDRPerSecond:        map[string]float64{"4k": 0.45},
		})
		require.True(t, ok)
		prime720ZeroHDR := quotePricingTarget(primeTable, PricingEstimateTarget{
			Model:        ratio_setting.HappyWanVideoPrimeModel,
			Kind:         "video",
			Resolution:   "720p",
			Seconds:      0,
			DynamicRange: "hdr",
		})
		require.Nil(t, prime720ZeroHDR.Amount)
		require.False(t, prime720ZeroHDR.Variable)
		require.Contains(t, prime720ZeroHDR.Basis, "720p 不支持 HDR")

		// Supported 4k HDR with seconds == 0 remains variable ("按量结算").
		prime4KZeroHDR := quotePricingTarget(primeTable, PricingEstimateTarget{
			Model:        ratio_setting.HappyWanVideoPrimeModel,
			Kind:         "video",
			Resolution:   "4k",
			Seconds:      0,
			DynamicRange: "hdr",
		})
		require.Nil(t, prime4KZeroHDR.Amount)
		require.True(t, prime4KZeroHDR.Variable)

		// 3) Token-billed video model (e.g. seedance-2.0) rejects HDR instead of silently quoting SDR.
		tokenTable, ok := pricingTableFromEnterpriseRow(enterpriseModelPrice{
			ModelName: "seedance-2.0",
			Mode:      "video_tokens",
			VideoTokenRates: []ratio_setting.VideoTokenRate{
				{Resolution: "720p", OutputCNY: 46, InputCNY: 28},
			},
		})
		require.True(t, ok)
		tokenHDR := quotePricingTarget(tokenTable, PricingEstimateTarget{
			Model:        "seedance-2.0",
			Kind:         "video",
			Resolution:   "720p",
			Seconds:      5,
			DynamicRange: "hdr",
		})
		require.Nil(t, tokenHDR.Amount)
		require.False(t, tokenHDR.Variable)
		require.Contains(t, tokenHDR.Basis, "720p 不支持 HDR")

		// 4) Non-enterprise buildGroupPriceRow propagates HDRPerSecond for kling-4.0.
		oldCatalog := ratio_setting.VideoCatalogJSON()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
		klingSpec := ratio_setting.VideoTemplate(ratio_setting.PayloadKlingV4)
		klingSpec.SourceGroup = "default"
		klingSpec.Pricing = ratio_setting.VideoPricing{
			Mode: "kling_v4_seconds",
			Rates: map[string]ratio_setting.VideoRate{
				"720p":  {Output: 1.0, Input: 0.6},
				"1080p": {Output: 1.5, Input: 0.9, HDR: 0.3},
				"4k":    {Output: 3.5, Input: 2.1, HDR: 0.5},
			},
		}
		catalogBytes, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{"kling-4.0": klingSpec})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalogBytes)))
		klingRow, ok := buildGroupPriceRow(model.Pricing{ModelName: "kling-4.0", QuotaType: 1}, "default", nil, true)
		require.True(t, ok)
		require.InDelta(t, 0.3, klingRow.HDRPerSecond["1080p"], 1e-6)
		require.InDelta(t, 0.5, klingRow.HDRPerSecond["4k"], 1e-6)
		klingTable, ok := pricingTableFromEnterpriseRow(klingRow)
		require.True(t, ok)
		klingHDR := quotePricingTarget(klingTable, PricingEstimateTarget{
			Model:        "kling-4.0",
			Kind:         "video",
			Resolution:   "4k",
			Seconds:      5,
			DynamicRange: "hdr",
		})
		require.NotNil(t, klingHDR.Amount)
		require.InDelta(t, 20.0, *klingHDR.Amount, 1e-6)
		require.Contains(t, klingHDR.Basis, "4k HDR")
	})
}
