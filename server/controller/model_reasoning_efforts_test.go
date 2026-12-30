package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

func TestDeclaredModelReasoningEfforts(t *testing.T) {
	tests := []struct {
		model       string
		wantSupport bool
		wantDefault string
		wantValues  []string
	}{
		{
			model:       "deepseek-v4.1-flash",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"none", "minimal", "low", "medium", "high"},
		},
		{
			model:       "deepseek-v4-pro",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"none", "minimal", "low", "medium", "high"},
		},
		{
			model:       "qwen3.8-omni-flash",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"none", "minimal", "low", "medium", "high"},
		},
		{
			model:       "glm-5.3-flash",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"minimal", "low", "medium", "high"},
		},
		{
			model:       "coze-2-2-turbo-261215",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"none", "minimal", "low", "medium", "high"},
		},
		{
			model:       "kimi-k3.2-flash",
			wantSupport: true,
			wantDefault: "low",
			wantValues:  []string{"none", "minimal", "low", "medium", "high"},
		},
		{
			model:       "unknown-text-model",
			wantSupport: false,
			wantDefault: "",
			wantValues:  nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			entry := dto.OpenAIModels{Id: tc.model}
			applyDeclaredModelReasoningEfforts(&entry)
			require.Equal(t, tc.wantSupport, entry.SupportsReasoningEffort)
			require.Equal(t, tc.wantDefault, entry.ReasoningEffort)
			if tc.wantValues == nil {
				require.Nil(t, entry.ReasoningEfforts)
				return
			}
			gotValues := make([]string, 0, len(entry.ReasoningEfforts))
			defaults := 0
			for _, opt := range entry.ReasoningEfforts {
				gotValues = append(gotValues, opt.Value)
				if opt.Default {
					defaults++
					require.Equal(t, tc.wantDefault, opt.Value)
				}
			}
			require.Equal(t, tc.wantValues, gotValues)
			require.Equal(t, 1, defaults)
		})
	}

	t.Run("does_not_override_explicit_reasoning_efforts", func(t *testing.T) {
		explicit := []dto.ReasoningEffortOption{{ID: "high", Value: "high", Label: "深度", Default: true}}
		entry := dto.OpenAIModels{
			Id:                      "deepseek-v4.1-flash",
			SupportsReasoningEffort: true,
			ReasoningEffort:         "high",
			ReasoningEfforts:        explicit,
		}
		applyDeclaredModelReasoningEfforts(&entry)
		require.Equal(t, "high", entry.ReasoningEffort)
		require.Equal(t, explicit, entry.ReasoningEfforts)
	})

	t.Run("wire_json_round_trip", func(t *testing.T) {
		entry := dto.OpenAIModels{Id: "deepseek-v4-pro"}
		applyDeclaredModelReasoningEfforts(&entry)
		raw, err := json.Marshal(entry)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(raw, &decoded))
		require.Equal(t, true, decoded["supports_reasoning_effort"])
		require.Equal(t, "low", decoded["reasoning_effort"])
		efforts, ok := decoded["reasoning_efforts"].([]any)
		require.True(t, ok)
		require.Len(t, efforts, 5)
	})
}

func TestEnterpriseModelsListAndRetrieveExposeReasoningEfforts(t *testing.T) {
	previousBook := ratio_setting.EnterpriseCNYPricebookJSON()
	previousSources := ratio_setting.EnterpriseModelGroupsJSON()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousSQLite, previousMySQL, previousPostgres, previousRedis := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled

	db := setupMPSControllerTestDB(t)
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL, common.RedisEnabled = true, false, false, false
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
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

	require.NoError(t, ratio_setting.UpdateEnterpriseModelGroups(`{}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"企业":1}`))

	price := 1.0
	rawBook, err := common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{
		"deepseek-v4.1-flash": {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &price}},
		"deepseek-v4-pro":     {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &price}},
		"glm-5.3-flash":       {WorkBuddyCNYModelPrice: ratio_setting.WorkBuddyCNYModelPrice{FixedCNY: &price}},
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(rawBook)))

	baseURL := "https://ark.cn-beijing.volces.com"
	require.NoError(t, db.Create(&model.Channel{
		Id: 311, Type: constant.ChannelTypeVolcEngine, BaseURL: &baseURL, Status: common.ChannelStatusEnabled,
		Group: ratio_setting.EnterpriseBillingGroup, Models: "deepseek-v4.1-flash,deepseek-v4-pro,glm-5.3-flash",
	}).Error)
	for _, m := range []string{"deepseek-v4.1-flash", "deepseek-v4-pro", "glm-5.3-flash"} {
		require.NoError(t, db.Create(&model.Ability{
			ChannelId: 311, Group: ratio_setting.EnterpriseBillingGroup, Model: m, Enabled: true,
		}).Error)
	}
	model.RefreshPricing()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(middleware.SiteContext())
	router.GET("/v1/models", func(c *gin.Context) { ListModels(c, constant.ChannelTypeOpenAI) })
	router.GET("/v1/models/:model", func(c *gin.Context) { RetrieveModel(c, constant.ChannelTypeOpenAI) })

	req := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var listBody struct {
		Success bool             `json:"success"`
		Data    []map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listBody))
	require.True(t, listBody.Success)
	byID := map[string]map[string]any{}
	for _, item := range listBody.Data {
		id, _ := item["id"].(string)
		byID[id] = item
	}
	require.Equal(t, true, byID["deepseek-v4-pro"]["supports_reasoning_effort"])
	require.Equal(t, "low", byID["deepseek-v4-pro"]["reasoning_effort"])
	require.Len(t, byID["deepseek-v4-pro"]["reasoning_efforts"], 5)
	require.Len(t, byID["deepseek-v4.1-flash"]["reasoning_efforts"], 5)
	require.Len(t, byID["glm-5.3-flash"]["reasoning_efforts"], 4)

	retrieveReq := httptest.NewRequest(http.MethodGet, "https://beeftv.cn/v1/models/deepseek-v4-pro", nil)
	retrieveRec := httptest.NewRecorder()
	router.ServeHTTP(retrieveRec, retrieveReq)
	require.Equal(t, http.StatusOK, retrieveRec.Code, retrieveRec.Body.String())
	var single map[string]any
	require.NoError(t, json.Unmarshal(retrieveRec.Body.Bytes(), &single))
	require.Equal(t, "low", single["reasoning_effort"])
	require.Len(t, single["reasoning_efforts"], 5)
}
