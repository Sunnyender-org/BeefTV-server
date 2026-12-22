package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetOptionsExposesOfficialModelPricesBuiltin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.OptionMapRWMutex.Lock()
	previousMap := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousMap
		common.OptionMapRWMutex.Unlock()
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	GetOptions(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)

	var response struct {
		Success bool           `json:"success"`
		Data    []model.Option `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)

	values := make(map[string]string, len(response.Data))
	for _, option := range response.Data {
		values[option.Key] = option.Value
	}
	builtinRaw, ok := values["OfficialModelPricesBuiltin"]
	require.True(t, ok, "expected OfficialModelPricesBuiltin in GetOptions response")

	var builtin map[string]model.OfficialModelPrice
	require.NoError(t, common.UnmarshalJsonStr(builtinRaw, &builtin))
	require.Contains(t, builtin, "minimax-h3-beeftv")
	require.Contains(t, builtin, "flashvsr-plus-beeftv")
	require.Contains(t, builtin, "hy-image-v3")
}

func TestUpdateOptionRejectsBuiltinWriteAndInvalidDisplayOverride(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// OfficialModelPricesBuiltin is read-only.
	payload, err := common.Marshal(OptionUpdateRequest{
		Key:   "OfficialModelPricesBuiltin",
		Value: "{}",
	})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(payload))
	UpdateOption(ctx)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "只读")

	// Invalid EnterprisePricingDisplay display_kind is rejected before touching DB.
	badDisplayPayload, err := common.Marshal(OptionUpdateRequest{
		Key:   model.EnterprisePricingDisplayOptionKey,
		Value: `{"minimax-h3-beeftv":{"display_kind":"invalid_kind"}}`,
	})
	require.NoError(t, err)
	rec2 := httptest.NewRecorder()
	ctx2, _ := gin.CreateTestContext(rec2)
	ctx2.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(badDisplayPayload))
	UpdateOption(ctx2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Contains(t, rec2.Body.String(), `"success":false`)
	require.Contains(t, rec2.Body.String(), "展示分类无效")

	// Invalid EnterprisePricingSectionOrder is rejected before touching DB.
	badOrderPayload, err := common.Marshal(OptionUpdateRequest{
		Key:   model.EnterprisePricingSectionOrderOptionKey,
		Value: `["video","video"]`,
	})
	require.NoError(t, err)
	rec3 := httptest.NewRecorder()
	ctx3, _ := gin.CreateTestContext(rec3)
	ctx3.Request = httptest.NewRequest(http.MethodPut, "/api/option/", bytes.NewReader(badOrderPayload))
	UpdateOption(ctx3)
	require.Equal(t, http.StatusOK, rec3.Code)
	require.Contains(t, rec3.Body.String(), `"success":false`)
	require.Contains(t, rec3.Body.String(), "重复分类")
}

func TestGetEnterprisePricingPreviewReturnsSuccessFromNonEnterpriseHost(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previousDB
	})

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "https://beefapi.com/api/option/enterprise_pricing_preview", nil)
	GetEnterprisePricingPreview(ctx)
	require.Equal(t, http.StatusOK, rec.Code)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Currency string                 `json:"currency"`
			Models   []enterpriseModelPrice `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, "CNY", response.Data.Currency)
	require.NotNil(t, response.Data.Models)
}
