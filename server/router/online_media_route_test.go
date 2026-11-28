package router

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestOnlineImageQuoteAndSubmitSharePublicProRoute(t *testing.T) {
	f := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"gpt-pro":"Pro"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"member":1,"staff-only":1,"gpt-pro":0.6}`))
	var pro model.Channel
	require.NoError(t, f.db.First(&pro, 1).Error)
	pro.Id = 4
	pro.Group = "gpt-pro"
	require.NoError(t, f.db.Create(&pro).Error)
	require.NoError(t, f.db.Create(&model.Ability{Group: "gpt-pro", Model: onlineTaskRouteModel, ChannelId: 4, Enabled: true}).Error)
	body := []byte(`{"operation":"generate","model":"gpt-image-2","prompt":"public routing regression"}`)
	quoted := f.request(http.MethodPost, "/api/online/image/quote", onlineTaskRouteUserID, "", body)
	require.Equal(t, http.StatusOK, quoted.Code, quoted.Body.String())
	var quote struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(quoted.Body.Bytes(), &quote))
	require.Equal(t, "gpt-pro", quote.Data.Group)
	accepted := requireOnlineTaskAccepted(t, f.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "public-pro-route-0001", body))
	var op model.OnlineTaskOperation
	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, f.db.Where("task_id = ?", accepted.TaskID).First(&op).Error)
	require.NoError(t, f.db.Where("task_id = ?", accepted.TaskID).First(&ledger).Error)
	require.Equal(t, quote.Data.Group, op.RoutingGroup)
	require.Equal(t, quote.Data.EstimatedQuota, ledger.ReservedQuota)
	hidden := []byte(`{"operation":"generate","model":"gpt-image-2","group":"member","prompt":"not a public group"}`)
	for _, path := range []string{"/api/online/image/quote", "/api/online/tasks"} {
		r := f.request(http.MethodPost, path, onlineTaskRouteUserID, "hidden-public-route-0001", hidden)
		require.Equal(t, http.StatusUnprocessableEntity, r.Code, r.Body.String())
	}
	require.Zero(t, f.upstreamHit.Load())
}

func TestOnlineMediaCatalogSurvivesVisualGateAndKeepsUserScope(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOff})
	request := httptest.NewRequest(http.MethodGet, "/api/online/media/capabilities?group=staff-only", nil)
	request.Header.Set("New-Api-User", strconv.Itoa(onlineTaskRouteUserID))
	for _, cookie := range fixture.cookies[onlineTaskRouteUserID] {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Success bool                                `json:"success"`
		Data    dto.OnlineMediaCapabilitiesResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.False(t, envelope.Data.Enabled)
	require.Len(t, envelope.Data.Capabilities, 2)
	for _, capability := range envelope.Data.Capabilities {
		require.Equal(t, "member", capability.Group)
		require.Equal(t, "image", capability.MediaType)
		require.Equal(t, 1, *capability.MaxImages)
		require.Equal(t, "optional_passthrough", capability.ImageParameterPolicy)
		require.NotNil(t, capability.MaxReferenceImages)
		switch capability.Model {
		case "gpt-image-2":
			require.Equal(t, 16, *capability.MaxReferenceImages)
		case "image-generate-only":
			require.Equal(t, 1, *capability.MaxReferenceImages)
		}
	}
	anonymous := httptest.NewRecorder()
	fixture.engine.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "/api/online/media/capabilities", nil))
	require.Equal(t, http.StatusUnauthorized, anonymous.Code)
}

func TestOnlineImageQuoteValidatesWithoutCreatingTaskOrCharging(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOn})
	quote := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/online/image/quote", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("New-Api-User", strconv.Itoa(onlineTaskRouteUserID))
		for _, cookie := range fixture.cookies[onlineTaskRouteUserID] {
			request.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		fixture.engine.ServeHTTP(response, request)
		return response
	}
	response := quote(`{"operation":"generate","model":"gpt-image-2","prompt":"a cat","n":1}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Success bool                                   `json:"success"`
		Data    dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	require.Equal(t, int64(common.QuotaFromFloat(0.02*common.QuotaPerUnit)), envelope.Data.EstimatedQuota)
	require.False(t, envelope.Data.Approximate)
	require.NotEmpty(t, envelope.Data.Currency)
	require.Positive(t, envelope.Data.EstimatedAmount)
	for _, body := range []string{
		`{"operation":"generate","model":"gpt-image-2","prompt":"a cat","n":2}`,
		`{"operation":"generate","model":"gpt-image-2","prompt":"a cat","source_artifact_ids":["unknown"]}`,
		`{"operation":"edit","model":"gpt-image-2","prompt":"a cat","source_artifact_id":"foreign"}`,
		`{"operation":"generate","model":"gpt-image-staff","group":"staff-only","prompt":"a cat"}`,
	} {
		require.GreaterOrEqual(t, quote(body).Code, 400)
	}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	// A declared capability without a configured fee cannot return a zero quote.
	response = quote(`{"operation":"generate","model":"image-generate-only","prompt":"a cat"}`)
	require.GreaterOrEqual(t, response.Code, 400, response.Body.String())
	var count int64
	require.NoError(t, fixture.db.Model(&model.Task{}).Count(&count).Error)
	require.Zero(t, count)
	var user model.User
	require.NoError(t, fixture.db.First(&user, onlineTaskRouteUserID).Error)
	require.Equal(t, 5000000, user.Quota)
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineImageQuoteTokenSentinelMatchesSubmitReservation(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOn})
	previousRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-image-2":2}`))
	body := []byte(`{"operation":"generate","model":"gpt-image-2","prompt":"a cat"}`)
	response := fixture.request(http.MethodPost, "/api/online/image/quote", onlineTaskRouteUserID, "", body)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.True(t, envelope.Data.Approximate)
	require.Equal(t, "precharge", envelope.Data.EstimateBasis)
	require.Positive(t, envelope.Data.EstimatedQuota)
	accepted := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "token-quote-submit-0001", body))
	var ledger model.OnlineTaskBillingLedger
	require.NoError(t, fixture.db.Where("task_id = ?", accepted.TaskID).First(&ledger).Error)
	require.Equal(t, envelope.Data.EstimatedQuota, ledger.ReservedQuota)
	require.Contains(t, ledger.PricingSnapshotJSON, `"model_price":-1`)
	require.Zero(t, fixture.upstreamHit.Load())
}

func TestOnlineMediaVideoQuoteUsesCanonicalCNYAndExplicitAssumptions(t *testing.T) {
	fixture := setupOnlineVideoRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	response := fixture.request(http.MethodPost, "/api/online/video/quote", onlineVideoRouteUserID, "", []byte(`{"operation":"text2video","model":"online-ws-token-video","seconds":4,"resolution":"720p"}`))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var envelope struct {
		Data dto.OnlineExperienceVideoQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &envelope))
	require.Equal(t, "CNY", envelope.Data.Currency)
	require.Equal(t, float64(envelope.Data.EstimatedQuota)/common.QuotaPerUnit, envelope.Data.EstimatedAmount)
	require.True(t, envelope.Data.Approximate)
	require.Contains(t, envelope.Data.EstimateAssumptions, "video_geometry_16_9_24fps")
}

func TestOnlineMediaRecoverNeverCreatesAndIgnoresNewTaskAvailability(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOn})
	body := onlineTaskRequestBody(t, "recover same request", nil)
	created := requireOnlineTaskAccepted(t, fixture.request(http.MethodPost, "/api/online/tasks", onlineTaskRouteUserID, "recover-media-idempotency-0001", body))
	restoreOnlineExperienceRouteSetting(t, operation_setting.OnlineExperienceSetting{Mode: operation_setting.OnlineExperienceModeOff})
	response := fixture.request(http.MethodPost, "/api/online/tasks/recover", onlineTaskRouteUserID, "recover-media-idempotency-0001", body)
	recovered := requireOnlineTaskAccepted(t, response)
	require.Equal(t, created.TaskID, recovered.TaskID)
	require.True(t, recovered.Replayed)
	response = fixture.request(http.MethodPost, "/api/online/tasks/recover", onlineTaskRouteUserID, "recover-no-such-key-0000001", body)
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	var count int64
	require.NoError(t, fixture.db.Model(&model.Task{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Zero(t, fixture.upstreamHit.Load())
	request := httptest.NewRequest(http.MethodPost, "/api/online/tasks/recover", strings.NewReader(string(body)))
	denied := httptest.NewRecorder()
	fixture.engine.ServeHTTP(denied, request)
	require.Equal(t, http.StatusUnauthorized, denied.Code)
}

func TestOnlineImageQuoteReturnsCustomCurrencySymbolWithoutChangingAmount(t *testing.T) {
	fixture := setupOnlineTaskRouteFixture(t)
	enableOnlineTaskRouteV3(t)
	old := *operation_setting.GetGeneralSetting()
	t.Cleanup(func() { *operation_setting.GetGeneralSetting() = old })
	settings := operation_setting.GetGeneralSetting()
	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeCustom
	settings.CustomCurrencySymbol = "¥"
	settings.CustomCurrencyExchangeRate = 3
	req := httptest.NewRequest(http.MethodPost, "/api/online/image/quote", strings.NewReader(`{"operation":"generate","model":"gpt-image-2","prompt":"a cat","n":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("New-Api-User", strconv.Itoa(onlineTaskRouteUserID))
	for _, cookie := range fixture.cookies[onlineTaskRouteUserID] {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	fixture.engine.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var result struct {
		Data dto.OnlineExperienceImageQuoteResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.Equal(t, "CUSTOM", result.Data.Currency)
	require.Equal(t, "¥", result.Data.CurrencySymbol)
	require.InDelta(t, float64(result.Data.EstimatedQuota)/common.QuotaPerUnit*3, result.Data.EstimatedAmount, 0.000001)
	var count int64
	require.NoError(t, fixture.db.Model(&model.Task{}).Count(&count).Error)
	require.Zero(t, count)
}
