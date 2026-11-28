package router

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOnlineImageGlobalSiteQuoteAndSubmitPreserveWalletMarket(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	require.NoError(t, fixture.db.AutoMigrate(&model.UserWallet{}))
	require.NoError(t, fixture.db.Create(&model.UserWallet{UserID: onlineTaskRouteUserID, Market: model.WalletMarketGlobal, Quota: 1000000}).Error)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"member":"member","global":"global"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":1,"global":1}`))
	require.NoError(t, fixture.db.Create(&model.Ability{Group: "global", Model: onlineTaskRouteModel, ChannelId: 1, Enabled: true}).Error)
	previousPricebook := ratio_setting.GlobalUSDPricebook2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(previousPricebook)) })
	require.NoError(t, ratio_setting.UpdateGlobalUSDPricebookByJSONString(`{"gpt-image-2":{"mode":"per_request","per_request_usd":0.08}}`))
	body := []byte(`{"operation":"generate","model":"gpt-image-2","group":"global","prompt":"a cat","wallet_market":"domestic"}`)
	request := func(path, host, key string) *httptest.ResponseRecorder {
		req := fixture.newRequest(http.MethodPost, path, onlineTaskRouteUserID, key, body)
		req.Host = host
		response := httptest.NewRecorder()
		fixture.engine.ServeHTTP(response, req)
		return response
	}
	quoted := request("/api/online/image/quote", "global.beefapi.com", "")
	require.Equal(t, http.StatusOK, quoted.Code, quoted.Body.String())
	var envelope struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quoted.Body.Bytes(), &envelope))
	require.Equal(t, "USD", envelope.Data.Currency)
	require.InDelta(t, 0.08, envelope.Data.EstimatedAmount, 0.000001)
	originalBody := body
	body = []byte(`{"operation":"generate","model":"gpt-image-2","prompt":"a cat"}`)
	defaultQuote := request("/api/online/image/quote", "global.beefapi.com", "")
	require.Equal(t, http.StatusOK, defaultQuote.Code, defaultQuote.Body.String())
	var defaultEnvelope struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(defaultQuote.Body.Bytes(), &defaultEnvelope))
	require.Equal(t, "global", defaultEnvelope.Data.Group)
	body = []byte(`{"operation":"generate","model":"gpt-image-2","group":"member","prompt":"a cat"}`)
	require.Equal(t, http.StatusUnprocessableEntity, request("/api/online/image/quote", "global.beefapi.com", "").Code)
	require.Equal(t, http.StatusUnprocessableEntity, request("/api/online/tasks", "global.beefapi.com", "global-wrong-group-0001").Code)
	body = originalBody
	catalogRequest := fixture.newRequest(http.MethodGet, "/api/online/media/capabilities", onlineTaskRouteUserID, "", nil)
	catalogRequest.Host = "global.beefapi.com"
	catalogResponse := httptest.NewRecorder()
	fixture.engine.ServeHTTP(catalogResponse, catalogRequest)
	require.Equal(t, http.StatusOK, catalogResponse.Code, catalogResponse.Body.String())
	var catalogEnvelope struct {
		Data dto.OnlineMediaCapabilitiesResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(catalogResponse.Body.Bytes(), &catalogEnvelope))
	require.True(t, catalogEnvelope.Data.Enabled)
	require.Len(t, catalogEnvelope.Data.Capabilities, 1)
	require.Equal(t, "global", catalogEnvelope.Data.Capabilities[0].Group)
	first := requireOnlineTaskAccepted(t, request("/api/online/tasks", "global.beefapi.com", "global-site-image-0001"))
	var task model.Task
	require.NoError(t, fixture.db.Where("task_id = ?", first.TaskID).First(&task).Error)
	require.Equal(t, model.WalletMarketGlobal, task.PrivateData.WalletMarket)
	require.Equal(t, model.WalletMarketGlobal, task.SiteMarket)
	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, fixture.db.Where("task_id = ?", first.TaskID).First(&ledger).Error)
	require.Equal(t, envelope.Data.EstimatedQuota, ledger.ReservedQuota)
	wallet, err := model.GetUserWalletForMarket(onlineTaskRouteUserID, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 1000000-int(envelope.Data.EstimatedQuota), wallet.Quota)
	var domestic model.User
	require.NoError(t, fixture.db.First(&domestic, onlineTaskRouteUserID).Error)
	require.Equal(t, 5000000, domestic.Quota)
	replay := requireOnlineTaskAccepted(t, request("/api/online/tasks", "global.beefapi.com", "global-site-image-0001"))
	require.True(t, replay.Replayed)
	require.Equal(t, first.TaskID, replay.TaskID)
	crossSite := request("/api/online/tasks", "beefapi.com", "global-site-image-0001")
	require.Equal(t, http.StatusConflict, crossSite.Code, crossSite.Body.String())
	require.GreaterOrEqual(t, request("/api/online/tasks", "enterprise.beefapi.com", "enterprise-image-0001").Code, 400)
	require.GreaterOrEqual(t, request("/api/online/image/quote", "enterprise.beefapi.com", "").Code, 400)
	wallet, err = model.GetUserWalletForMarket(onlineTaskRouteUserID, model.WalletMarketGlobal)
	require.NoError(t, err)
	require.Equal(t, 1000000-int(envelope.Data.EstimatedQuota), wallet.Quota)
	require.NoError(t, fixture.db.First(&domestic, onlineTaskRouteUserID).Error)
	require.Equal(t, 5000000, domestic.Quota)
	var count int64
	require.NoError(t, fixture.db.Model(&model.Task{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineVideoGlobalSiteCannotBillDomesticCNYCatalog(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	for _, group := range []string{"", "member"} {
		body, err := common.Marshal(map[string]any{"operation": "text2video", "model": onlineVideoRouteModel, "group": group, "prompt": "a short clip", "seconds": 4, "resolution": "720p"})
		require.NoError(t, err)
		quoted := fixture.request(http.MethodPost, "http://global.beefapi.com/api/online/video/quote", onlineVideoRouteUserID, "", body)
		require.Equal(t, http.StatusUnprocessableEntity, quoted.Code, quoted.Body.String())
		submitted := fixture.request(http.MethodPost, "http://global.beefapi.com/api/online/tasks", onlineVideoRouteUserID, "global-cny-video-0001", body)
		require.Equal(t, http.StatusUnprocessableEntity, submitted.Code, submitted.Body.String())
	}
	catalog := fixture.request(http.MethodGet, "http://global.beefapi.com/api/online/media/capabilities", onlineVideoRouteUserID, "", nil)
	require.Equal(t, http.StatusOK, catalog.Code, catalog.Body.String())
	var envelope struct {
		Data dto.OnlineMediaCapabilitiesResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(catalog.Body.Bytes(), &envelope))
	require.Empty(t, envelope.Data.Capabilities)
	require.Zero(t, fixture.hits)
	var count int64
	require.NoError(t, fixture.db.Model(&model.Task{}).Count(&count).Error)
	require.Zero(t, count)
}
