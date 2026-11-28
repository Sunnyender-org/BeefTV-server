package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelImagePoolSendsUniqueServerRequestID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	db := setupChannelBillingTestDB(t)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	previousPrices := ratio_setting.ModelPrice2JSONString()
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-image-2":0.04,"gpt-image-2.5-sunburst":0.8,"gpt-image-2.5-flare":0.7,"nano-banana-2":0.03}`))
	t.Cleanup(func() {
		common.RedisEnabled = previousRedis
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices))
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserIdentityClaim{}, &model.UserIdentityBackfillState{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "image-pool-test", Group: "default"}).Error)
	requestIDs := make(chan string, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/providers/leonardo/v1/images/generations", r.URL.Path)
		assert.Equal(t, "beefapi", r.Header.Get("X-Client-Id"))
		requestIDs <- r.Header.Get("Idempotency-Key")
		var body dto.ImageRequest
		assert.NoError(t, common.DecodeJson(r.Body, &body))
		assert.NotEmpty(t, body.Prompt)
		assert.Equal(t, "1024x1024", body.Size)
		// Stop after inspecting the complete outbound request: no image generation
		// or billing/storage side effects are needed to exercise this regression.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"probe_complete","type":"invalid_request_error"}}`))
	}))
	defer upstream.Close()
	baseURL := upstream.URL + "/providers/leonardo"
	headerOverride := `{"Idempotency-Key":"{request_id}","X-Client-Id":"beefapi"}`
	channel := &model.Channel{
		Id: 287, Type: constant.ChannelTypeOpenAI, Name: "image pool",
		Key: "test-service-token", BaseURL: &baseURL,
		Status: common.ChannelStatusManuallyDisabled, HeaderOverride: &headerOverride,
	}
	seen := make(map[string]bool)
	for _, modelName := range []string{"gpt-image-2", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "nano-banana-2"} {
		t.Run(modelName, func(t *testing.T) {
			result := testChannel(channel, modelName, "", false)
			require.ErrorContains(t, result.localErr, "probe_complete")
			requestID := <-requestIDs
			require.NotEmpty(t, requestID)
			require.NotEqual(t, "{request_id}", requestID)
			require.False(t, seen[requestID], "each test must represent a distinct generation")
			seen[requestID] = true
			require.Equal(t, requestID, result.context.GetString(common.RequestIdKey))
			require.Equal(t, requestID, result.context.Request.Context().Value(common.RequestIdKey))
		})
	}
}

func TestNormalizeChannelTestEndpointPreservesExplicitChoice(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeOpenAI}
	require.Equal(t, string(constant.EndpointTypeOpenAI), normalizeChannelTestEndpoint(channel, "gpt-image-2", string(constant.EndpointTypeOpenAI)))
	require.Empty(t, normalizeChannelTestEndpoint(channel, "gpt-5.5", ""))
}
