package relay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func setupOverseasRelayTestDB(t *testing.T) {
	t.Helper()
	oldDB, oldLog := model.DB, model.LOG_DB
	oldRedis, oldSQLite, oldBatch := common.RedisEnabled, common.UsingSQLite, common.BatchUpdateEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.UsingSQLite, common.BatchUpdateEnabled = false, true, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLog
		common.RedisEnabled, common.UsingSQLite, common.BatchUpdateEnabled = oldRedis, oldSQLite, oldBatch
		_ = sqlDB.Close()
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}, &model.UserWallet{}, &model.Task{}, &model.AnalyticsUserAttribution{}))
}

func TestOverseasSeedreamTimeoutBridgesCOSToR2AndSucceedsInSameAttempt(t *testing.T) {
	setupOverseasRelayTestDB(t)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")

	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	r2URL := "https://images.beefapi.com/o/v1.edgebridgedtoken0123456789abcdef/file.png"

	var bridgeCalls atomic.Int32
	t.Cleanup(service.SetOverseasReferenceBridgeForTest(func(_ context.Context, src string) (string, error) {
		bridgeCalls.Add(1)
		require.Equal(t, cosURL, src)
		return r2URL, nil
	}))

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return true }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	var upstreamCalls atomic.Int32
	var seenURLs []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := upstreamCalls.Add(1)
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		gotImg := gjson.GetBytes(body, "image").String()
		seenURLs = append(seenURLs, gotImg)
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter `+"`image`"+` specified in the request are not valid: Timeout while downloading url=`+cosURL+` Request id: 021794932021673fd2e0ebdb3eb064cbe39fbfe58bf7263343700"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/out.png","size":"2048x2048"}],"usage":{"generated_images":1,"output_tokens":256,"total_tokens":256}}`)
	}))
	defer upstream.Close()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"enhance lighting","size":"2K","image":[%q]}`, cosURL)
	c.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/images/edits", strings.NewReader(reqBody))
	c.Request.Host = "enterprise.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.ManagedMediaDispatchedContextKey, true)

	parsedReq, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)

	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, parsedReq.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: false})

	info := &relaycommon.RelayInfo{
		OriginModelName: parsedReq.Model,
		Request:         parsedReq,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		WalletMarket:    "enterprise",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model:            parsedReq.Model,
				Size:             "2K",
				Quality:          "standard",
				OutputCount:      1,
				ReferenceCount:   1,
				OutputPrice:      0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}

	apiErr := ImageHelper(c, info)
	require.Nil(t, apiErr)
	require.Equal(t, int32(1), bridgeCalls.Load())
	require.Equal(t, int32(2), upstreamCalls.Load())
	require.Equal(t, []string{cosURL, r2URL}, seenURLs)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "out.png")
}

func TestOverseasSeedreamUnbridgedTimeoutAttributesSlotAndNeverLeaksCOSURL(t *testing.T) {
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)

	cos1 := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/11111111111111111111111111111111?X-Amz-Signature=sig1"
	cos2 := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig2"

	t.Cleanup(service.SetOverseasReferenceBridgeForTest(func(_ context.Context, _ string) (string, error) {
		return "", fmt.Errorf("R2 unavailable")
	}))

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return true }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter `+"`image`"+` specified in the request are not valid: Timeout while downloading url=`+cos2+` Request id: 021794932021673fd2e0ebdb3eb064cbe39fbfe58bf7263343700"}}`)
	}))
	defer upstream.Close()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"combine","size":"2K","image":[%q,%q]}`, cos1, cos2)
	c.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/images/edits", strings.NewReader(reqBody))
	c.Request.Host = "enterprise.beefapi.com"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(common.RequestIdKey, "req-test-seedream-timeout")

	parsedReq, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)

	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, parsedReq.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: false})

	info := &relaycommon.RelayInfo{
		OriginModelName: parsedReq.Model,
		Request:         parsedReq,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		WalletMarket:    "enterprise",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model:            parsedReq.Model,
				Size:             "2K",
				Quality:          "standard",
				OutputCount:      1,
				ReferenceCount:   2,
				OutputPrice:      0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}

	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	service.PresentRelayErrorForUser(c, apiErr)

	require.Contains(t, apiErr.Error(), "第 2 张参考图（@图片2）上游拉取超时，本次未扣费，请直接重试")
	require.NotContains(t, apiErr.Error(), "example-objects-prod")
	require.NotContains(t, apiErr.Error(), "021794932021673")
}

func TestDomesticAndUnrelatedTimeoutNeverTriggerOverseasR2Bridge(t *testing.T) {
	service.InitHttpClient()

	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Signature=sig1"
	var bridgeCalls atomic.Int32
	t.Cleanup(service.SetOverseasReferenceBridgeForTest(func(_ context.Context, _ string) (string, error) {
		bridgeCalls.Add(1)
		return "https://images.beefapi.com/o/v1.unused/file.png", nil
	}))

	// 1. Domestic endpoint (isOverseasImageEndpoint == false) never bridges or retries.
	var domesticCalls atomic.Int32
	domesticUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		domesticCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"Timeout while downloading url=`+cosURL+`"}}`)
	}))
	defer domesticUpstream.Close()

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return false }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	c1, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"test","size":"2K","image":[%q]}`, cosURL)
	c1.Request = httptest.NewRequest(http.MethodPost, "https://beefapi.com/v1/images/edits", strings.NewReader(body))
	c1.Request.Header.Set("Content-Type", "application/json")
	req1, err := helper.GetAndValidOpenAIImageRequest(c1, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	common.SetContextKey(c1, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c1, constant.ContextKeyChannelBaseUrl, domesticUpstream.URL)
	common.SetContextKey(c1, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c1, constant.ContextKeyOriginalModel, req1.Model)
	info1 := &relaycommon.RelayInfo{
		OriginModelName: req1.Model,
		Request:         req1,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model: req1.Model, Size: "2K", Quality: "standard", OutputCount: 1, ReferenceCount: 1, OutputPrice: 0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}
	require.NotNil(t, ImageHelper(c1, info1))
	require.Equal(t, int32(1), domesticCalls.Load())
	require.Zero(t, bridgeCalls.Load())

	// 2. Overseas endpoint with an unrelated URL in 400 error never bridges or replays generation.
	isOverseasImageEndpoint = func(string) bool { return true }
	var overseasUnrelatedCalls atomic.Int32
	unrelatedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		overseasUnrelatedCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"Timeout while downloading url=https://external-style.example.org/style.png"}}`)
	}))
	defer unrelatedUpstream.Close()

	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, "https://enterprise.beefapi.com/v1/images/edits", strings.NewReader(body))
	c2.Request.Header.Set("Content-Type", "application/json")
	req2, err := helper.GetAndValidOpenAIImageRequest(c2, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	common.SetContextKey(c2, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c2, constant.ContextKeyChannelBaseUrl, unrelatedUpstream.URL)
	common.SetContextKey(c2, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c2, constant.ContextKeyOriginalModel, req2.Model)
	info2 := &relaycommon.RelayInfo{
		OriginModelName: req2.Model,
		Request:         req2,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model: req2.Model, Size: "2K", Quality: "standard", OutputCount: 1, ReferenceCount: 1, OutputPrice: 0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}
	require.NotNil(t, ImageHelper(c2, info2))
	require.Equal(t, int32(1), overseasUnrelatedCalls.Load())
	require.Zero(t, bridgeCalls.Load())
}

func TestOverseasSeedreamCachedR2Bridge502EvictsCacheAndFallsBackToCOS(t *testing.T) {
	setupOverseasRelayTestDB(t)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")

	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	r2URL := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.deadbeef/file.png"

	var evicted []string
	cached := true
	t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(
		func(_ context.Context, raw string) (string, bool) {
			if cached && raw == cosURL {
				return r2URL, true
			}
			return "", false
		},
		func(raw string) {
			evicted = append(evicted, raw)
			if raw == cosURL {
				cached = false
			}
		},
	))

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return true }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	var upstreamCalls atomic.Int32
	var seenURLs []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := upstreamCalls.Add(1)
		body, readErr := io.ReadAll(r.Body)
		require.NoError(t, readErr)
		gotImg := gjson.GetBytes(body, "image").String()
		seenURLs = append(seenURLs, gotImg)
		w.Header().Set("Content-Type", "application/json")
		if call == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter `+"`image`"+` specified in the request are not valid: Error while downloading: `+gotImg+`, status code: 502. Request id: 021795874923107"}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"data":[{"url":"https://ark-acg-ap-southeast-1.tos-ap-southeast-1.volces.com/result/recovered.png","size":"2048x2048"}],"usage":{"generated_images":1,"output_tokens":256,"total_tokens":256}}`)
	}))
	defer upstream.Close()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"enhance lighting","size":"2K","image":[%q]}`, cosURL)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/edits", strings.NewReader(reqBody))
	c.Request.Host = "beeftv.cn"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.ManagedMediaDispatchedContextKey, true)

	parsedReq, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)

	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, parsedReq.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: false})

	info := &relaycommon.RelayInfo{
		OriginModelName: parsedReq.Model,
		Request:         parsedReq,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		WalletMarket:    "enterprise",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model:            parsedReq.Model,
				Size:             "2K",
				Quality:          "standard",
				OutputCount:      1,
				ReferenceCount:   1,
				OutputPrice:      0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}

	apiErr := ImageHelper(c, info)
	require.Nil(t, apiErr)
	require.Equal(t, int32(2), upstreamCalls.Load())
	require.Equal(t, []string{r2URL, cosURL}, seenURLs)
	require.Equal(t, []string{cosURL}, evicted)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "recovered.png")
}

func TestOverseasSeedreamFreshBridge502EvictsCache(t *testing.T) {
	setupOverseasRelayTestDB(t)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")

	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	r2URL := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.deadbeef/file.png"

	var evicted []string
	t.Cleanup(service.SetOverseasReferenceBridgeForTest(func(_ context.Context, _ string) (string, error) {
		return r2URL, nil
	}))
	t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(
		func(_ context.Context, _ string) (string, bool) { return "", false },
		func(raw string) { evicted = append(evicted, raw) },
	))

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return true }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		if call == 1 {
			_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter `+"`image`"+` specified in the request are not valid: Timeout while downloading url=`+cosURL+`"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"error":{"code":"InvalidParameter","message":"The parameter `+"`image`"+` specified in the request are not valid: Error while downloading: `+r2URL+`, status code: 502"}}`)
	}))
	defer upstream.Close()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"enhance","size":"2K","image":[%q]}`, cosURL)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/edits", strings.NewReader(reqBody))
	c.Request.Host = "beeftv.cn"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.ManagedMediaDispatchedContextKey, true)

	parsedReq, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, parsedReq.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: false})

	info := &relaycommon.RelayInfo{
		OriginModelName: parsedReq.Model,
		Request:         parsedReq,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		WalletMarket:    "enterprise",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model:            parsedReq.Model,
				Size:             "2K",
				Quality:          "standard",
				OutputCount:      1,
				ReferenceCount:   1,
				OutputPrice:      0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}

	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, int32(2), upstreamCalls.Load())
	require.Equal(t, []string{cosURL}, evicted)
}

func TestOverseasSeedreamCachedR2Bridge5xxEvictsWithoutReplay(t *testing.T) {
	setupOverseasRelayTestDB(t)
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	i18n.SetSiteLangResolver(service.SiteLocaleForHost)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")

	cosURL := "https://example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com/transient/image/v1/cos-object/dc15d4e6e6b2e93d92bda848f9ff0cb2?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=sig1"
	r2URL := "https://media.beeftv.app/o/AQHtg8EdF4vIAaGkKzCyFlbhAAAAAGsO7wAB.k1.deadbeef/file.png"

	var evicted []string
	t.Cleanup(service.SetOverseasReferenceCacheHooksForTest(
		func(_ context.Context, raw string) (string, bool) {
			if raw == cosURL {
				return r2URL, true
			}
			return "", false
		},
		func(raw string) { evicted = append(evicted, raw) },
	))

	prevEndpointCheck := isOverseasImageEndpoint
	isOverseasImageEndpoint = func(string) bool { return true }
	t.Cleanup(func() { isOverseasImageEndpoint = prevEndpointCheck })

	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"error":{"code":"UpstreamError","message":"Error while downloading: `+r2URL+`, status code: 502"}}`)
	}))
	defer upstream.Close()

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	reqBody := fmt.Sprintf(`{"model":"dola-seedream-5-5-261028","prompt":"enhance","size":"2K","image":[%q]}`, cosURL)
	c.Request = httptest.NewRequest(http.MethodPost, "https://beeftv.cn/v1/images/edits", strings.NewReader(reqBody))
	c.Request.Host = "beeftv.cn"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.ManagedMediaDispatchedContextKey, true)

	parsedReq, err := helper.GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.NoError(t, err)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVolcEngine)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, parsedReq.Model)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: false})

	info := &relaycommon.RelayInfo{
		OriginModelName: parsedReq.Model,
		Request:         parsedReq,
		RelayMode:       relayconstant.RelayModeImagesEdits,
		RequestURLPath:  "/v1/images/edits",
		WalletMarket:    "enterprise",
		PriceData: types.PriceData{
			UsePrice: true,
			ImagePricing: &types.ImagePricing{
				Model:            parsedReq.Model,
				Size:             "2K",
				Quality:          "standard",
				OutputCount:      1,
				ReferenceCount:   1,
				OutputPrice:      0.035,
				OutputTierPrices: map[string]float64{"1K": 0.025, "2K": 0.035},
			},
		},
	}

	apiErr := ImageHelper(c, info)
	require.NotNil(t, apiErr)
	require.Equal(t, int32(1), upstreamCalls.Load(), "5xx must evict cache without replaying non-idempotent DoRequest")
	require.Equal(t, []string{cosURL}, evicted)
}
