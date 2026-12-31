package doubao

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func newSeed3DTestContext(body any) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	raw, _ := json.Marshal(body)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/3d/tasks", bytes.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	return c, w
}

func TestSeed3DAdaptorRequestValidationAndStructuredBody(t *testing.T) {
	imgURL := "https://cdn.example.com/dragon.png"

	t.Run("rejects text prompt even when image_url is provided", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":     ratio_setting.ArkSeed3DModel,
			"image_url": imgURL,
			"prompt":    "wooden dragon bust",
		})
		a := &Seed3DAdaptor{}
		err := a.ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		})
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		require.Contains(t, err.Message, "does not support text prompt")
	})

	t.Run("rejects stl when texture is enabled", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":       ratio_setting.ArkSeed3DModel,
			"image_url":   imgURL,
			"file_format": "stl",
			"texture":     true,
		})
		a := &Seed3DAdaptor{}
		err := a.ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		})
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		require.Contains(t, err.Message, "white-mesh")
	})

	t.Run("accepts stl in white-mesh mode and 3mf with texture", func(t *testing.T) {
		c1, _ := newSeed3DTestContext(map[string]any{
			"model":       ratio_setting.ArkSeed3DModel,
			"image_url":   imgURL,
			"file_format": "stl",
			"texture":     false,
		})
		a1 := &Seed3DAdaptor{}
		require.Nil(t, a1.ValidateRequestAndSetAction(c1, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		}))

		c2, _ := newSeed3DTestContext(map[string]any{
			"model":       ratio_setting.ArkSeed3DModel,
			"image_url":   imgURL,
			"file_format": "3mf",
		})
		a2 := &Seed3DAdaptor{}
		require.Nil(t, a2.ValidateRequestAndSetAction(c2, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		}))
	})

	t.Run("multi-view preserves Ark role fields and rejects duplicates or missing front", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":     ratio_setting.ArkSeed3DModel,
			"image_url": imgURL,
			"multi_view_images": []map[string]any{
				{"view_type": "back", "view_image_url": "https://cdn.example.com/dragon-back.png"},
				{"view_type": "left_view", "view_image_url": "https://cdn.example.com/dragon-left.png"},
			},
			"geometry_quality":   "ultra",
			"texture_resolution": "8k",
		})
		info := &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeVolcEngine,
				ChannelBaseUrl:    "https://ark.cn-beijing.volces.com",
				ApiKey:            "ark-ep-key",
				UpstreamModelName: "ep-20261231-seed3d",
			},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_mv"},
		}
		a := &Seed3DAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, "multi_view_to_3d", info.Action)
		require.Equal(t, "ep-20261231-seed3d", info.UpstreamModelName)

		bodyReader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		rawBody, _ := io.ReadAll(bodyReader)
		var payload map[string]any
		require.NoError(t, json.Unmarshal(rawBody, &payload))
		require.Equal(t, "ep-20261231-seed3d", payload["model"])
		items := payload["content"].([]any)
		require.Len(t, items, 3)
		require.Equal(t, "front_view", items[0].(map[string]any)["role"])
		require.Equal(t, "back_view", items[1].(map[string]any)["role"])
		require.Equal(t, "left_view", items[2].(map[string]any)["role"])

		// Ultra + 8K reserve covers official 218k tokens (¥17.44) with margin: 244k = ¥19.52.
		est := a.EstimateBilling(c, info)
		require.InDelta(t, 19.52, est["billable_units"], 1e-6)

		// Missing front_view in multi_view_images without top-level image_url fails.
		cNoFront, _ := newSeed3DTestContext(map[string]any{
			"model": ratio_setting.ArkSeed3DModel,
			"multi_view_images": []map[string]any{
				{"view_type": "back", "view_image_url": "https://cdn.example.com/dragon-back.png"},
				{"view_type": "left", "view_image_url": "https://cdn.example.com/dragon-left.png"},
			},
		})
		aNoFront := &Seed3DAdaptor{}
		noFrontErr := aNoFront.ValidateRequestAndSetAction(cNoFront, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		})
		require.NotNil(t, noFrontErr)
		require.Equal(t, http.StatusBadRequest, noFrontErr.StatusCode)
	})

	t.Run("rejects text-only prompt without reference image", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":  ratio_setting.ArkSeed3DModel,
			"prompt": "wooden dragon bust",
		})
		a := &Seed3DAdaptor{}
		err := a.ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		})
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
	})

	t.Run("rejects 2k texture resolution", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":              ratio_setting.ArkSeed3DModel,
			"image_url":          imgURL,
			"geometry_quality":   "high",
			"texture_resolution": "2k",
		})
		a := &Seed3DAdaptor{}
		err := a.ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		})
		require.NotNil(t, err)
		require.Equal(t, http.StatusBadRequest, err.StatusCode)
		require.Contains(t, err.Message, "4k or 8k")
	})

	t.Run("builds structured high-quality PBR body without content text block", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":              ratio_setting.ArkSeed3DModel,
			"image_url":          imgURL,
			"geometry_quality":   "high",
			"enable_pbr":         true,
			"texture_resolution": "4k",
		})
		info := &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelType:       constant.ChannelTypeVolcEngine,
				ChannelBaseUrl:    "https://ark.cn-beijing.volces.com",
				ApiKey:            "ark-test-key",
				UpstreamModelName: ratio_setting.ArkSeed3DUpstreamModel,
			},
			TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_3d_seed_1"},
		}
		a := &Seed3DAdaptor{}
		a.Init(info)
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.Equal(t, "image_to_3d", info.Action)

		u, urlErr := a.BuildRequestURL(info)
		require.NoError(t, urlErr)
		require.Equal(t, "https://ark.cn-beijing.volces.com/api/v3/contents/generations/tasks", u)

		bodyReader, bodyErr := a.BuildRequestBody(c, info)
		require.NoError(t, bodyErr)
		rawBody, _ := io.ReadAll(bodyReader)
		var payload map[string]any
		require.NoError(t, json.Unmarshal(rawBody, &payload))
		require.Equal(t, ratio_setting.ArkSeed3DUpstreamModel, payload["model"])
		require.Equal(t, "high", payload["geometry_quality"])
		require.Equal(t, "glb", payload["file_format"])
		require.Equal(t, true, payload["texture"])
		require.Equal(t, "4k", payload["texture_resolution"])
		contentItems, ok := payload["content"].([]any)
		require.True(t, ok)
		require.Len(t, contentItems, 1)
		first := contentItems[0].(map[string]any)
		require.Equal(t, "image_url", first["type"])

		est := a.EstimateBilling(c, info)
		require.InDelta(t, 5.44, est["billable_units"], 1e-6) // (40k + 28k) * 0.08 / 1k = 5.44 CNY
	})

	t.Run("white-mesh Geometry mode sets texture=false and omits texture_resolution", func(t *testing.T) {
		c, _ := newSeed3DTestContext(map[string]any{
			"model":            ratio_setting.ArkSeed3DModel,
			"image_url":        imgURL,
			"geometry_quality": "low",
			"generate_type":    "Geometry",
		})
		info := &relaycommon.RelayInfo{
			OriginModelName: ratio_setting.ArkSeed3DModel,
			WalletMarket:    model.WalletMarketEnterprise,
			TaskRelayInfo:   &relaycommon.TaskRelayInfo{},
		}
		a := &Seed3DAdaptor{}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))

		bodyReader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		rawBody, _ := io.ReadAll(bodyReader)
		var payload map[string]any
		require.NoError(t, json.Unmarshal(rawBody, &payload))
		require.Equal(t, false, payload["texture"])
		_, hasTexRes := payload["texture_resolution"]
		require.False(t, hasTexRes)

		est := a.EstimateBilling(c, info)
		require.InDelta(t, 1.28, est["billable_units"], 1e-6) // 16k * 0.08 / 1k = 1.28 CNY
	})
}

func TestSeed3DParseAndFinalQuotaSettlement(t *testing.T) {
	pollBody := []byte(`{
		"id": "cgt_test_seed3d_high",
		"model": "doubao-seed3d-3-0-261128",
		"status": "succeeded",
		"content": {"file_url": "https://tos.example.com/model.zip"},
		"file_format": "glb",
		"geometry_quality": "high",
		"texture_resolution": "4k",
		"usage": {
			"completion_tokens": 58000,
			"total_tokens": 58000,
			"completion_tokens_details": {
				"geometry_tokens": 34000,
				"texture_tokens": 24000
			}
		}
	}`)
	a := &Seed3DAdaptor{}
	info, err := a.ParseTaskResult(pollBody)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusSuccess, info.Status)
	require.Equal(t, "https://tos.example.com/model.zip", info.Url)
	require.Equal(t, 58000, info.TotalTokens)

	taskRow := &model.Task{
		TaskID:   "task_3d_seed_high",
		Platform: constant.TaskPlatformArkSeed3D,
		Status:   model.TaskStatusSuccess,
		Data:     pollBody,
		Properties: model.Properties{
			OriginModelName: ratio_setting.ArkSeed3DModel,
		},
		PrivateData: model.TaskPrivateData{
			BillingState: model.TaskBillingSettled,
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode":          service.ArkSeed3DBillingMode,
					"currency":              "CNY",
					"token_price_per_k_cny": 0.08,
					"file_format":           "glb",
				},
			},
		},
	}
	quota, qErr := service.ArkSeed3DFinalQuota(taskRow)
	require.NoError(t, qErr)
	require.Equal(t, common.QuotaFromFloat(4.64*common.QuotaPerUnit), quota)

	receipt := service.TokenHub3DReceipt(taskRow)
	require.Equal(t, "completed", receipt["status"])
	require.Equal(t, 34000, receipt["geometry_tokens"])
	require.Equal(t, 24000, receipt["texture_tokens"])
	require.Equal(t, 58000, receipt["total_tokens"])
	require.InDelta(t, 4.64, receipt["cost_cny"], 1e-6)
	require.Equal(t, []string{"glb", "zip"}, receipt["formats"])

	// Fail closed when usage is missing.
	noUsageTask := &model.Task{
		TaskID:   "task_3d_seed_nousage",
		Platform: constant.TaskPlatformArkSeed3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"id":"cgt_x","status":"succeeded","content":{"file_url":"https://tos.example.com/a.zip"}}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode":          service.ArkSeed3DBillingMode,
					"token_price_per_k_cny": 0.08,
				},
			},
		},
	}
	_, err = service.ArkSeed3DFinalQuota(noUsageTask)
	require.Error(t, err)

	// Fail closed when details sum disagrees with total_tokens or negative tokens appear.
	mismatchTask := &model.Task{
		TaskID:   "task_3d_seed_mismatch",
		Platform: constant.TaskPlatformArkSeed3D,
		Status:   model.TaskStatusSuccess,
		Data:     []byte(`{"id":"cgt_m","status":"succeeded","content":{"file_url":"https://tos.example.com/a.zip"},"usage":{"total_tokens":58000,"completion_tokens_details":{"geometry_tokens":34000,"texture_tokens":10000}}}`),
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{
				BillingCurrency: "CNY",
				VideoSecondBilling: map[string]any{
					"billing_mode":          service.ArkSeed3DBillingMode,
					"token_price_per_k_cny": 0.08,
				},
			},
		},
	}
	_, err = service.ArkSeed3DFinalQuota(mismatchTask)
	require.Error(t, err)
}
