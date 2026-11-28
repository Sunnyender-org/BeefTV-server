package controller

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetOptionsMasksAnywayMerchantKeyAndExposesConfiguredState(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousConfig := setting.GetGlobalAnywayConfiguration()
	fixtureConfig := previousConfig
	fixtureConfig.MerchantAPIKey = "ak_fixture_secret"
	setting.ApplyGlobalAnywayConfiguration(fixtureConfig)
	previousGoogle := *system_setting.GetGoogleSettings()
	system_setting.GetGoogleSettings().BeefTVClientId = "beeftv-client-id"
	system_setting.GetGoogleSettings().BeefTVClientSecret = "beeftv_google_fixture_secret"
	common.OptionMapRWMutex.Lock()
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{
		"GlobalAnywayEnabled":         "true",
		"GlobalAnywayMerchantAPIKey":  fixtureConfig.MerchantAPIKey,
		"BeefTVSMTPAccountPool":       `[{"account":"notifications@beeftv.app","token":"smtp_fixture_secret"}]`,
		"google.beeftv_client_id":     "beeftv-client-id",
		"google.beeftv_client_secret": "beeftv_google_fixture_secret",
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		setting.ApplyGlobalAnywayConfiguration(previousConfig)
		*system_setting.GetGoogleSettings() = previousGoogle
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		common.OptionMapRWMutex.Unlock()
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	GetOptions(ctx)
	require.Equal(t, 200, recorder.Code)

	var response struct {
		Data []model.Option `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	values := make(map[string]string, len(response.Data))
	beefTVConfiguredCount := 0
	for _, option := range response.Data {
		values[option.Key] = option.Value
		if option.Key == "BeefTVSMTPAccountPoolConfigured" {
			beefTVConfiguredCount++
		}
	}
	require.Equal(t, "", values["GlobalAnywayMerchantAPIKey"])
	require.Equal(t, "true", values["GlobalAnywayMerchantAPIKeyConfigured"])
	require.NotContains(t, recorder.Body.String(), "ak_fixture_secret")
	require.NotContains(t, recorder.Body.String(), "smtp_fixture_secret")
	require.NotContains(t, recorder.Body.String(), "beeftv_google_fixture_secret")
	require.NotContains(t, values, "BeefTVSMTPAccountPool")
	require.NotContains(t, values, "google.beeftv_client_secret")
	require.Equal(t, "beeftv-client-id", values["google.beeftv_client_id"])
	require.Equal(t, "true", values["BeefTVGoogleClientSecretConfigured"])
	require.Equal(t, "true", values["BeefTVGoogleOAuthConfigured"])
	require.Equal(t, "true", values["BeefTVSMTPAccountPoolConfigured"])
	require.Equal(t, 1, beefTVConfiguredCount)

	// Half-configured states must report BeefTVGoogleOAuthConfigured=false.
	for _, partial := range []map[string]string{
		{"google.beeftv_client_id": "beeftv-client-id", "google.beeftv_client_secret": ""},
		{"google.beeftv_client_id": "", "google.beeftv_client_secret": "beeftv_google_fixture_secret"},
	} {
		common.OptionMapRWMutex.Lock()
		common.OptionMap["google.beeftv_client_id"] = partial["google.beeftv_client_id"]
		common.OptionMap["google.beeftv_client_secret"] = partial["google.beeftv_client_secret"]
		common.OptionMapRWMutex.Unlock()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		GetOptions(c)
		require.Equal(t, 200, rec.Code)
		var partialResp struct {
			Data []model.Option `json:"data"`
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &partialResp))
		partialValues := make(map[string]string, len(partialResp.Data))
		for _, opt := range partialResp.Data {
			partialValues[opt.Key] = opt.Value
		}
		require.Equal(t, "false", partialValues["BeefTVGoogleOAuthConfigured"])
		require.NotContains(t, rec.Body.String(), "beeftv_google_fixture_secret")
	}
}

func TestUpdateOptionRejectsAnywaySingleFieldWrites(t *testing.T) {
	payload, err := common.Marshal(OptionUpdateRequest{
		Key:   "GlobalAnywayEnabled",
		Value: "true",
	})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(payload))
	UpdateOption(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), "专用原子配置接口")
}

func setupAnywayOptionControllerTest(t *testing.T) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.PaymentTransaction{}))
	previousDB := model.DB
	previousConfig := setting.GetGlobalAnywayConfiguration()
	previousCardPresets := setting.AnywayCardPresetLinks
	previousCryptoPresets := setting.AnywayCryptoPresetLinks
	setting.AnywayCardPresetLinks = nil
	setting.AnywayCryptoPresetLinks = nil
	previousValidator := validateAnywayConfiguration
	common.OptionMapRWMutex.Lock()
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
		setting.ApplyGlobalAnywayConfiguration(previousConfig)
		setting.AnywayCardPresetLinks = previousCardPresets
		setting.AnywayCryptoPresetLinks = previousCryptoPresets
		validateAnywayConfiguration = previousValidator
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		common.OptionMapRWMutex.Unlock()
	})
}

func callAnywayOptionUpdate(t *testing.T, request GlobalAnywayConfigurationRequest) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := common.Marshal(request)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option/anyway", bytes.NewReader(payload))
	UpdateGlobalAnywayConfiguration(ctx)
	return recorder
}

func TestUpdateGlobalAnywayConfigurationValidatesThenCommitsAllFacts(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	validateAnywayConfiguration = func(_ context.Context, config setting.GlobalAnywayConfiguration) error {
		require.Equal(t, "ak_fixture", config.MerchantAPIKey)
		require.True(t, config.CryptoEnabled)
		require.Equal(t, "CRYPTO", config.CryptoProvider)
		return nil
	}
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL_CRYPTO", CryptoPaymentLink: "https://app.anyway.sh/pay/PL_CRYPTO",
	})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	config := setting.GetGlobalAnywayConfiguration()
	require.True(t, config.Enabled)
	require.True(t, config.FlexibleAmount)
	require.Equal(t, "PRD_FIXTURE", config.ProductID)
	require.True(t, config.CryptoEnabled)
	require.Equal(t, "PL_CRYPTO", config.CryptoPaymentLinkID)
	var count int64
	require.NoError(t, model.DB.Model(&model.Option{}).Where("key LIKE ?", "GlobalAnyway%").Count(&count).Error)
	require.EqualValues(t, 12, count)
	var cardOption model.Option
	require.NoError(t, model.DB.Where("key = ?", "GlobalAnywayCardEnabled").First(&cardOption).Error)
	require.Equal(t, "true", cardOption.Value, "omitted card switch keeps the stored value")
}

func TestUpdateGlobalAnywayConfigurationCanPauseCardWhileKeepingCrypto(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	validateAnywayConfiguration = func(_ context.Context, config setting.GlobalAnywayConfiguration) error {
		require.False(t, config.CardEnabled)
		require.True(t, config.CryptoEnabled)
		return nil
	}
	cardOff := false
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: true, CardEnabled: &cardOff, FlexibleAmount: true,
		MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL_CRYPTO", CryptoPaymentLink: "https://app.anyway.sh/pay/PL_CRYPTO",
	})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	config := setting.GetGlobalAnywayConfiguration()
	require.True(t, config.Enabled)
	require.False(t, config.CardEnabled)
	require.Equal(t, []string{"crypto"}, config.EnabledPaymentMethods())
}

func TestUpdateGlobalAnywayConfigurationDisablesBeforeConsideringFactEdits(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	current := setting.GlobalAnywayConfiguration{
		Enabled: true, MerchantAPIKey: "ak_fixture", ProductID: "broken",
		PaymentLinkID: "broken", PaymentLink: "broken",
	}
	setting.ApplyGlobalAnywayConfiguration(current)
	require.NoError(t, model.DB.Create(&model.Option{Key: "GlobalAnywayEnabled", Value: "true"}).Error)
	validateAnywayConfiguration = func(context.Context, setting.GlobalAnywayConfiguration) error {
		t.Fatal("disable must not contact Anyway")
		return nil
	}
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: false, ProductID: "broken", PaymentLink: "broken",
	})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	config := setting.GetGlobalAnywayConfiguration()
	require.False(t, config.Enabled)
	require.Equal(t, current.ProductID, config.ProductID)
	require.Equal(t, current.PaymentLink, config.PaymentLink)
}

func TestUpdateGlobalAnywayConfigurationRejectsFactRotationWhileEnabled(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	current := setting.GlobalAnywayConfiguration{
		Enabled: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://app.anyway.sh/pay/PL_FIXTURE",
	}
	setting.ApplyGlobalAnywayConfiguration(current)
	validateAnywayConfiguration = func(context.Context, setting.GlobalAnywayConfiguration) error {
		t.Fatal("active configuration rotation must fail before provider readback")
		return nil
	}
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: true, MerchantAPIKey: "ak_other", ProductID: "PRD_OTHER",
		PaymentLinkID: "PL_OTHER", PaymentLink: "https://app.anyway.sh/pay/PL_OTHER",
	})
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), "必须先关闭支付")
	require.Equal(t, current, setting.GetGlobalAnywayConfiguration())
}

func TestUpdateGlobalAnywayConfigurationAllowsCatalogRotationWithPendingOrders(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	current := setting.GlobalAnywayConfiguration{
		Enabled: false, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://checkout.anyway.sh/b/flexible-link",
	}
	setting.ApplyGlobalAnywayConfiguration(current)
	require.NoError(t, model.DB.Create(&model.PaymentTransaction{Provider: "anyway", Status: model.PaymentStatusPending}).Error)
	validateAnywayConfiguration = func(context.Context, setting.GlobalAnywayConfiguration) error {
		return nil
	}
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_fixture", ProductID: "PRD_NEW",
		PaymentLinkID: "PL_NEW", PaymentLink: "https://app.anyway.sh/pay/PL_NEW",
	})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), `"success":true`)
	config := setting.GetGlobalAnywayConfiguration()
	require.True(t, config.Enabled)
	require.True(t, config.FlexibleAmount)
	require.Equal(t, "PRD_NEW", config.ProductID)
}

func TestUpdateGlobalAnywayConfigurationRejectsMerchantKeyChangeWithPendingOrders(t *testing.T) {
	setupAnywayOptionControllerTest(t)
	current := setting.GlobalAnywayConfiguration{
		Enabled: false, MerchantAPIKey: "ak_fixture", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://checkout.anyway.sh/b/flexible-link",
	}
	setting.ApplyGlobalAnywayConfiguration(current)
	require.NoError(t, model.DB.Create(&model.PaymentTransaction{Provider: "anyway", Status: model.PaymentStatusPending}).Error)
	validateAnywayConfiguration = func(context.Context, setting.GlobalAnywayConfiguration) error {
		t.Fatal("pending merchant-key guard must fail before provider readback")
		return nil
	}
	recorder := callAnywayOptionUpdate(t, GlobalAnywayConfigurationRequest{
		Enabled: true, FlexibleAmount: true, MerchantAPIKey: "ak_other", ProductID: "PRD_FIXTURE",
		PaymentLinkID: "PL_FIXTURE", PaymentLink: "https://checkout.anyway.sh/b/flexible-link",
	})
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "不能更换 Merchant API Key")
	require.Equal(t, "ak_fixture", setting.GetGlobalAnywayConfiguration().MerchantAPIKey)
}
