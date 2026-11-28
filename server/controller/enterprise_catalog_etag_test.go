package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEnterpriseCatalogETagAndInlinePricingSyncContract(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupMPSControllerTestDB(t)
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
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = previousSQLite, previousMySQL, previousPostgres, previousRedis
	})

	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	updateBook := func(hyPrice float64, includeSecond bool) {
		book := map[string]ratio_setting.EnterpriseCNYModelPrice{
			"hy-image-v3": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &hyPrice}},
		}
		if includeSecond {
			secondPrice := 0.35
			book["gpt-image-2"] = ratio_setting.EnterpriseCNYModelPrice{WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &secondPrice}}
		}
		raw, err := common.Marshal(book)
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(raw)))
	}
	updateBook(0.2, false)

	baseURL := "https://vod.tencentcloudapi.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 201, Type: constant.ChannelTypeTencent, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "hy-image-v3,gpt-image-2",
	}).Error)
	for _, m := range []string{"hy-image-v3", "gpt-image-2"} {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 201, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
		}).Error)
	}
	model.RefreshPricing()

	user := &model.User{Username: "beeftv-etag-user", Password: "fixture-password", Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(user).Error)
	require.NoError(t, db.Create(&model.UserWallet{UserID: user.Id, Market: model.WalletMarketEnterprise, Quota: 100000}).Error)
	token := &model.Token{UserId: user.Id, Key: "beeftvetagsynctoken1234567890", Name: "BeefTV", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup}
	require.NoError(t, db.Create(token).Error)
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.DesktopAuthDevice{
		DeviceCodeHash: model.HashDesktopDeviceCode("etag-sync-device-code"),
		UserCode:       "ETAG-SYNC",
		ClientId:       desktopAuthBeefTVClientID,
		Market:         service.SiteMarketEnterprise,
		Scope:          "inference",
		Status:         model.DesktopAuthStatusConsumed,
		UserId:         user.Id,
		TokenId:        token.Id,
		ExpiresTime:    now + 3600,
		CreatedTime:    now,
		ConsumedTime:   now,
	}).Error)

	router := gin.New()
	router.Use(middleware.SiteContext(), middleware.EnterpriseLocalBoundary())
	router.GET("/api/enterprise/catalog", GetEnterpriseCatalog)
	router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) {
		ListModels(c, constant.ChannelTypeOpenAI)
	})
	router.GET("/v1/beeftv/connection", middleware.TokenAuth(), GetBeefTVConnection)
	router.POST("/v1/pricing/estimate", middleware.TokenAuth(), EstimatePricing)

	authHeader := "Bearer sk-" + token.Key
	doReq := func(method, path, body, ifNoneMatch string, authed bool) *httptest.ResponseRecorder {
		var reader *strings.Reader
		if body != "" {
			reader = strings.NewReader(body)
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, "https://beeftv.app"+path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if authed {
			req.Header.Set("Authorization", authHeader)
		}
		if ifNoneMatch != "" {
			req.Header.Set("If-None-Match", ifNoneMatch)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. /v1/models returns inline pricing + weak ETag + Cache-Control/Vary headers.
	modelsRec := doReq(http.MethodGet, "/v1/models", "", "", true)
	require.Equal(t, http.StatusOK, modelsRec.Code, modelsRec.Body.String())
	etag1 := modelsRec.Header().Get("ETag")
	require.True(t, strings.HasPrefix(etag1, enterpriseCatalogETagPrefix), "got %s", etag1)
	require.Equal(t, etag1, modelsRec.Header().Get(BeefTVCatalogETagHeader))
	require.Equal(t, "inline", modelsRec.Header().Get(BeefTVCatalogPricingHeader))
	require.Equal(t, "private, no-cache", modelsRec.Header().Get("Cache-Control"))
	varyHeader := strings.Join(modelsRec.Header().Values("Vary"), ", ")
	require.Contains(t, varyHeader, "Authorization")
	require.Contains(t, varyHeader, "Accept-Encoding")
	var modelsPayload struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing *struct {
				Mode          string   `json:"mode"`
				PerRequestCNY *float64 `json:"per_request_cny"`
			} `json:"pricing"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(modelsRec.Body.Bytes(), &modelsPayload))
	require.Len(t, modelsPayload.Data, 1)
	require.Equal(t, "hy-image-v3", modelsPayload.Data[0].ID)
	require.NotNil(t, modelsPayload.Data[0].Pricing)
	require.NotNil(t, modelsPayload.Data[0].Pricing.PerRequestCNY)
	require.InDelta(t, 0.2, *modelsPayload.Data[0].Pricing.PerRequestCNY, 1e-9)

	// 2. Matching If-None-Match returns 304 with empty body (weak, strong, quoted-comma list, wildcard).
	strongETag1 := strings.TrimPrefix(etag1, "W/")
	for _, header := range []string{etag1, strongETag1, `"other,tag", ` + etag1, "*"} {
		notMod := doReq(http.MethodGet, "/v1/models", "", header, true)
		require.Equal(t, http.StatusNotModified, notMod.Code, "header=%s", header)
		require.Empty(t, notMod.Body.Bytes())
		require.Equal(t, etag1, notMod.Header().Get("ETag"))
		require.Equal(t, etag1, notMod.Header().Get(BeefTVCatalogETagHeader))
	}

	// 3. /v1/beeftv/connection and /v1/pricing/estimate piggyback the exact same ETag.
	connRec := doReq(http.MethodGet, "/v1/beeftv/connection", "", "", true)
	require.Equal(t, http.StatusOK, connRec.Code, connRec.Body.String())
	require.Equal(t, etag1, connRec.Header().Get(BeefTVCatalogETagHeader))
	var connBody struct {
		CatalogETag string `json:"catalog_etag"`
	}
	require.NoError(t, common.Unmarshal(connRec.Body.Bytes(), &connBody))
	require.Equal(t, etag1, connBody.CatalogETag)

	estRec := doReq(http.MethodPost, "/v1/pricing/estimate", `{"targets":[{"model":"hy-image-v3","kind":"image"}]}`, "", true)
	require.Equal(t, http.StatusOK, estRec.Code, estRec.Body.String())
	require.Equal(t, etag1, estRec.Header().Get(BeefTVCatalogETagHeader))

	// 4. /api/enterprise/catalog also supports weak ETag + Cache-Control/Vary + 304.
	catRec := doReq(http.MethodGet, "/api/enterprise/catalog", "", "", false)
	require.Equal(t, http.StatusOK, catRec.Code)
	require.Equal(t, "private, no-cache", catRec.Header().Get("Cache-Control"))
	require.Contains(t, strings.Join(catRec.Header().Values("Vary"), ", "), "Accept-Encoding")
	priceETag1 := catRec.Header().Get("ETag")
	require.True(t, strings.HasPrefix(priceETag1, enterprisePriceETagPrefix), "got %s", priceETag1)
	catNotMod := doReq(http.MethodGet, "/api/enterprise/catalog", "", priceETag1, false)
	require.Equal(t, http.StatusNotModified, catNotMod.Code)
	require.Empty(t, catNotMod.Body.Bytes())

	// 5. Updating only the price changes the ETag immediately across all endpoints.
	updateBook(0.45, false)
	modelsAfterPrice := doReq(http.MethodGet, "/v1/models", "", etag1, true)
	require.Equal(t, http.StatusOK, modelsAfterPrice.Code)
	etag2 := modelsAfterPrice.Header().Get("ETag")
	require.NotEmpty(t, etag2)
	require.NotEqual(t, etag1, etag2)
	require.NoError(t, common.Unmarshal(modelsAfterPrice.Body.Bytes(), &modelsPayload))
	require.InDelta(t, 0.45, *modelsPayload.Data[0].Pricing.PerRequestCNY, 1e-9)

	estAfterPrice := doReq(http.MethodPost, "/v1/pricing/estimate", `{"targets":[{"model":"hy-image-v3","kind":"image"}]}`, "", true)
	require.Equal(t, http.StatusOK, estAfterPrice.Code)
	require.Equal(t, etag2, estAfterPrice.Header().Get(BeefTVCatalogETagHeader))

	connAfterPrice := doReq(http.MethodGet, "/v1/beeftv/connection", "", "", true)
	require.Equal(t, http.StatusOK, connAfterPrice.Code)
	require.Equal(t, etag2, connAfterPrice.Header().Get(BeefTVCatalogETagHeader))

	catAfterPrice := doReq(http.MethodGet, "/api/enterprise/catalog", "", priceETag1, false)
	require.Equal(t, http.StatusOK, catAfterPrice.Code)
	require.NotEqual(t, priceETag1, catAfterPrice.Header().Get("ETag"))

	// 6. Adding a brand-new ability + pricebook entry and refreshing the pricing cache changes the ETag and exposes the model.
	require.NoError(t, db.Create(&model.Ability{
		ChannelId: 201, Group: ratio_setting.EnterpriseBillingGroup, Model: "kling-video-v3", Enabled: true,
	}).Error)
	model.RefreshPricing()
	klingPrice := 0.45
	secondPrice := 0.35
	rawWithNewModels, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"hy-image-v3":    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &klingPrice}},
		"gpt-image-2":    {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &secondPrice}},
		"kling-video-v3": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &secondPrice}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawWithNewModels)))

	modelsAfterAdd := doReq(http.MethodGet, "/v1/models", "", etag2, true)
	require.Equal(t, http.StatusOK, modelsAfterAdd.Code)
	etag3 := modelsAfterAdd.Header().Get("ETag")
	require.NotEqual(t, etag2, etag3)
	require.NoError(t, common.Unmarshal(modelsAfterAdd.Body.Bytes(), &modelsPayload))
	require.Len(t, modelsPayload.Data, 3)
	require.Equal(t, []string{"gpt-image-2", "hy-image-v3", "kling-video-v3"}, []string{
		modelsPayload.Data[0].ID, modelsPayload.Data[1].ID, modelsPayload.Data[2].ID,
	})

	// 7. Rebuilding the pricing cache repeatedly keeps the ETag deterministic (no map-order drift).
	for i := 0; i < 8; i++ {
		model.RefreshPricing()
		rec := doReq(http.MethodGet, "/v1/models", "", etag3, true)
		require.Equal(t, http.StatusNotModified, rec.Code)
		require.Equal(t, etag3, rec.Header().Get("ETag"))
	}

	// 8. Token model allowlist produces its own scoped ETag distinct from unrestricted tokens.
	limitedToken := &model.Token{
		UserId: user.Id, Key: "beeftvetaglimitedtoken1234567", Name: "BeefTV-Limited",
		Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true,
		SiteScope: model.WalletMarketEnterprise, Group: service.EnterpriseUserGroup,
		ModelLimitsEnabled: true, ModelLimits: "hy-image-v3",
	}
	require.NoError(t, db.Create(limitedToken).Error)
	limitedReq := httptest.NewRequest(http.MethodGet, "https://beeftv.app/v1/models", nil)
	limitedReq.Header.Set("Authorization", "Bearer sk-"+limitedToken.Key)
	limitedRec := httptest.NewRecorder()
	router.ServeHTTP(limitedRec, limitedReq)
	require.Equal(t, http.StatusOK, limitedRec.Code)
	require.NotEqual(t, etag3, limitedRec.Header().Get("ETag"))
	require.NoError(t, common.Unmarshal(limitedRec.Body.Bytes(), &modelsPayload))
	require.Len(t, modelsPayload.Data, 1)
	require.Equal(t, "hy-image-v3", modelsPayload.Data[0].ID)

	// Unauthenticated /v1/models fallback must omit inline pricing and operator notes.
	publicRouter := gin.New()
	publicRouter.GET("/v1/models", ListPublicModels)
	pubReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil)
	pubReq.Host = "beeftv.cn"
	pubRec := httptest.NewRecorder()
	publicRouter.ServeHTTP(pubRec, pubReq)
	require.Equal(t, http.StatusOK, pubRec.Code)
	var publicPayload struct {
		Data []map[string]any `json:"data"`
	}
	require.NoError(t, common.Unmarshal(pubRec.Body.Bytes(), &publicPayload))
	require.NotEmpty(t, publicPayload.Data)
	for _, entry := range publicPayload.Data {
		_, hasPricing := entry["pricing"]
		require.False(t, hasPricing, "public /v1/models must not expose inline pricing for %v", entry["id"])
	}
}

func TestAttachOfficialComparisonSortsPerSecondVideoOfficialDeterministically(t *testing.T) {
	official := map[string]model.OfficialModelPrice{
		"demo-video": {
			Source: "fixture",
			VideoTokenRates: []model.OfficialVideoTokenRate{
				{Resolution: "1080p", Output: 10, Input: 8},
				{Resolution: "720p", Output: 6, Input: 4},
				{Resolution: "480p", Output: 3, Input: 2},
			},
		},
	}
	var baseline []string
	for i := 0; i < 20; i++ {
		row := enterpriseModelPrice{
			ModelName: "demo-video",
			Mode:      "per_request",
			PerSecond: map[string]float64{
				"1080p": 1.2,
				"720p":  0.8,
				"480p":  0.4,
				"4k":    2.0,
			},
			VideoInputPerSecond: map[string]float64{
				"1080p": 0.9,
				"720p":  0.6,
				"480p":  0.3,
			},
		}
		attachOfficialComparison(&row, official)
		order := make([]string, 0, len(row.VideoOfficial))
		for _, item := range row.VideoOfficial {
			order = append(order, item.Resolution)
		}
		if baseline == nil {
			baseline = order
		}
		require.Equal(t, []string{"1080p", "480p", "4k", "720p"}, order)
		require.Equal(t, baseline, order)
	}
}
