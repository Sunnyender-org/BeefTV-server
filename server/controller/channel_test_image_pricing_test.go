package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelTencentImagePricesPublicModelBeforeMapping(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	db := setupChannelBillingTestDB(t)
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	oldPrices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2":0.04,"gpt-image-2.5-sunburst":0.8,"tencent-og-image2.5-flare/medium/1K":0.2}`))
	t.Cleanup(func() {
		common.RedisEnabled = oldRedis
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "image-price-test", Group: "default"}).Error)
	for _, tc := range []struct {
		public, mapped, version string
		frozen                  bool
	}{
		{"gpt-image-2", "vod/OG/image2", "image2_medium", false},
		{"gpt-image-2.5-sunburst", "vod/OG/image2.5_sunburst", "image2.5_sunburst_medium", false},
		{"tencent-og-image2.5-flare", "vod/OG/image2.5_flare", "image2.5_flare_medium", true},
	} {
		t.Run(tc.public, func(t *testing.T) {
			calls := 0
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, "CreateAigcImageTask", r.Header.Get("X-TC-Action"))
				var body struct {
					ModelName, ModelVersion string
					OutputConfig            struct{ Resolution string }
				}
				assert.NoError(t, common.DecodeJson(r.Body, &body))
				assert.Equal(t, "OG", body.ModelName)
				assert.Equal(t, tc.version, body.ModelVersion)
				assert.Equal(t, "1K", body.OutputConfig.Resolution)
				// Stop before task creation: reaching this handler proves pricing and the
				// adaptor's frozen-contract checks accepted the mapped request.
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"probe_complete","type":"invalid_request_error"}}`))
			}))
			defer upstream.Close()
			baseURL := upstream.URL
			mappingBytes, err := common.Marshal(map[string]string{tc.public: tc.mapped})
			require.NoError(t, err)
			mapping := string(mappingBytes)
			channel := &model.Channel{Id: 455, Type: constant.ChannelTypeTencent, Name: "Tencent image test", Key: "vod|123|test-id|test-secret", BaseURL: &baseURL, ModelMapping: &mapping, Status: common.ChannelStatusManuallyDisabled}
			result := testChannel(channel, tc.public, string(constant.EndpointTypeImageGeneration), false)
			require.ErrorContains(t, result.localErr, "probe_complete")
			require.Equal(t, 1, calls)
			if tc.frozen {
				value, exists := result.context.Get("image_pricing")
				require.True(t, exists)
				pricing, ok := value.(types.ImagePricing)
				require.True(t, ok)
				require.Equal(t, tc.public, pricing.Model)
				require.Equal(t, "medium", pricing.Quality)
				require.Equal(t, "1K", pricing.Resolution)
				require.Equal(t, 0.2, pricing.OutputPrice)
			}
		})
	}
}
