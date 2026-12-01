package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func setupBeefTVWebToolsTest(t *testing.T, initialWalletQuota int, tokenUnlimited bool, tokenRemain int, modelLimits string) (*model.User, *model.Token) {
	t.Helper()
	user := setupEnterpriseCardTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.Log{}, &model.UserWallet{}))
	oldLogDB := model.LOG_DB
	oldBatch := common.BatchUpdateEnabled
	model.LOG_DB = model.DB
	common.BatchUpdateEnabled = false
	t.Cleanup(func() {
		model.LOG_DB = oldLogDB
		common.BatchUpdateEnabled = oldBatch
	})

	require.NoError(t, model.IncreaseUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, initialWalletQuota))
	token := &model.Token{
		UserId:             user.Id,
		Key:                "beeftv-webtools-test-key",
		Name:               "BeefTV WebTools Key",
		Status:             common.TokenStatusEnabled,
		ExpiredTime:        -1,
		UnlimitedQuota:     tokenUnlimited,
		RemainQuota:        tokenRemain,
		ModelLimitsEnabled: modelLimits != "",
		ModelLimits:        modelLimits,
		Group:              service.EnterpriseUserGroup,
		SiteScope:          model.WalletMarketEnterprise,
	}
	require.NoError(t, model.DB.Create(token).Error)
	return user, token
}

func invokeWebToolHandlerForHost(t *testing.T, host string, user *model.User, token *model.Token, path, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(middleware.SiteContext())
	engine.POST(path, func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("token_id", token.Id)
		c.Set("token_key", token.Key)
		c.Set("token_name", token.Name)
		c.Set("token_unlimited_quota", token.UnlimitedQuota)
		c.Set("token_site_scope", token.EffectiveSiteScope())
		c.Set("token_model_limit_enabled", token.ModelLimitsEnabled)
		if token.ModelLimitsEnabled {
			c.Set("token_model_limit", token.GetModelLimitsMap())
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, token.Group)
		handler(c)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "https://"+host+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	return rec
}

func invokeWebToolHandler(t *testing.T, user *model.User, token *model.Token, path, body string, handler gin.HandlerFunc) *httptest.ResponseRecorder {
	return invokeWebToolHandlerForHost(t, "beeftv.cn", user, token, path, body, handler)
}

func TestBeefTVWebToolsSearchAndFetchBillingLogsAndRedaction(t *testing.T) {
	// ¥1.00 = 500,000 quota
	user, token := setupBeefTVWebToolsTest(t, 500000, false, 200000, "")

	wsaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p1, _ := json.Marshal(map[string]any{
			"title":   "腾讯元宝实测结果",
			"url":     "https://news.qq.com/rain/a/20261129",
			"passage": "摘要内容",
			"content": "完整正文内容",
			"date":    "2026/11/29 22:00:00",
			"site":    "腾讯新闻",
			"score":   0.85,
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Response": map[string]any{"Version": "standard", "Pages": []string{string(p1)}},
		})
	}))
	defer wsaSrv.Close()

	dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title":   "DeepSeek Fetched Page",
			"content": "# Markdown body\nLine 1",
		})
	}))
	defer dsSrv.Close()

	t.Setenv("TENCENT_WSA_API_KEY_FILE", "")
	t.Setenv("TENCENT_WSA_SECRET_ID", "")
	t.Setenv("TENCENT_WSA_SECRET_ID_FILE", "")
	t.Setenv("TENCENT_WSA_SECRET_KEY", "")
	t.Setenv("TENCENT_WSA_SECRET_KEY_FILE", "")
	t.Setenv("DEEPSEEK_TOOLS_API_KEY_FILE", "")
	t.Setenv("TENCENT_WSA_API_KEY", "wsa-test-key")
	t.Setenv("TENCENT_WSA_ENDPOINT", wsaSrv.URL)
	t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-test-key")
	t.Setenv("DEEPSEEK_TOOLS_BASE_URL", dsSrv.URL)
	t.Setenv("WEB_TOOLS_SEARCH_PRICE_CNY", "")
	t.Setenv("WEB_TOOLS_FETCH_PRICE_CNY", "")

	// 1. Search charges ¥0.20 (100,000 quota), omits supplier from response, records enterprise log.
	rec := invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"圣诞营销","count":5}`, ToolWebSearch)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "tencent_wsa")
	require.NotContains(t, rec.Body.String(), `"provider"`)
	require.Contains(t, rec.Body.String(), `"content":""`)

	walletAfterSearch, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, false)
	require.NoError(t, err)
	require.Equal(t, 400000, walletAfterSearch)

	var tok model.Token
	require.NoError(t, model.DB.First(&tok, token.Id).Error)
	require.Equal(t, 100000, tok.RemainQuota)
	require.Equal(t, 100000, tok.UsedQuota)

	// 2. Fetch charges ¥0.05 (25,000 quota), omits supplier from response.
	rec = invokeWebToolHandler(t, user, token, "/v1/tools/fetch", `{"url":"https://93.184.216.34/docs"}`, ToolWebFetch)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotContains(t, rec.Body.String(), "deepseek")
	require.NotContains(t, rec.Body.String(), `"provider"`)

	walletAfterFetch, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, false)
	require.NoError(t, err)
	require.Equal(t, 375000, walletAfterFetch)
	require.NoError(t, model.DB.First(&tok, token.Id).Error)
	require.Equal(t, 75000, tok.RemainQuota)
	require.Equal(t, 125000, tok.UsedQuota)

	// 3. Raw DB logs keep admin_info.upstream_provider + market=enterprise; customer logs strip it.
	var logs []model.Log
	require.NoError(t, model.DB.Order("id asc").Find(&logs).Error)
	require.Len(t, logs, 2)
	require.Equal(t, model.WalletMarketEnterprise, logs[0].Market)
	require.Equal(t, service.WebSearchModelName, logs[0].ModelName)
	require.Equal(t, 100000, logs[0].Quota)
	require.Contains(t, logs[0].Other, `"model_price":0.2`)
	require.Contains(t, logs[0].Other, `"admin_info"`)
	require.Contains(t, logs[0].Other, `"upstream_provider":"tencent_wsa"`)

	require.Equal(t, model.WalletMarketEnterprise, logs[1].Market)
	require.Equal(t, service.WebFetchModelName, logs[1].ModelName)
	require.Equal(t, 25000, logs[1].Quota)
	require.Contains(t, logs[1].Other, `"model_price":0.05`)

	userLogs, err := model.GetLogByTokenId(token.Id)
	require.NoError(t, err)
	require.Len(t, userLogs, 2)
	for _, ulog := range userLogs {
		require.NotContains(t, ulog.Other, "tencent_wsa")
		require.NotContains(t, ulog.Other, "deepseek")
		require.NotContains(t, ulog.Other, "admin_info")
	}

	// 4. Enterprise pricing catalog exposes both tools at ¥0.20 and ¥0.05.
	priceRows := enterprisePriceRows(nil)
	require.Len(t, priceRows, 2)
	require.Equal(t, service.WebSearchModelName, priceRows[0].ModelName)
	require.Equal(t, "web_tools", priceRows[0].DisplayKind)
	require.Equal(t, "request", priceRows[0].Unit)
	require.InDelta(t, 0.20, *priceRows[0].PerRequest, 1e-9)
	require.Equal(t, service.WebFetchModelName, priceRows[1].ModelName)
	require.InDelta(t, 0.05, *priceRows[1].PerRequest, 1e-9)
}

func TestBeefTVWebToolsBatchUpdateSafetyMarketGateAndRefunds(t *testing.T) {
	// Test non-enterprise hosts are rejected fail-closed (never charge CNY on USD global wallets).
	t.Run("rejects global and domestic hosts fail closed", func(t *testing.T) {
		user, token := setupBeefTVWebToolsTest(t, 500000, true, 0, "")
		t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-only-key")
		for _, host := range []string{"global.beefapi.com", "beefapi.com"} {
			rec := invokeWebToolHandlerForHost(t, host, user, token, "/v1/tools/search", `{"query":"should fail"}`, ToolWebSearch)
			require.Equal(t, http.StatusNotFound, rec.Code, "host=%s", host)
			rec = invokeWebToolHandlerForHost(t, host, user, token, "/v1/tools/fetch", `{"url":"https://93.184.216.34/doc"}`, ToolWebFetch)
			require.Equal(t, http.StatusNotFound, rec.Code, "host=%s", host)
		}
	})

	// Test BATCH_UPDATE_ENABLED=true: pending negative token delta blocks overspend,
	// and refund on failure restores SQL immediately so retry succeeds.
	t.Run("batch update enabled enforces pending delta and immediate refund retry", func(t *testing.T) {
		// Wallet ¥1.00 (500k), finite token 100k (exact price of 1 search).
		user, token := setupBeefTVWebToolsTest(t, 500000, false, 100000, "")
		common.BatchUpdateEnabled = true

		var failUpstream bool
		var returnEmpty bool
		dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if failUpstream {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if returnEmpty {
				_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{{"title": "OK", "url": "https://example.com/ok", "summary": "ok"}},
			})
		}))
		defer dsSrv.Close()

		t.Setenv("TENCENT_WSA_API_KEY_FILE", "")
		t.Setenv("TENCENT_WSA_SECRET_ID", "")
		t.Setenv("TENCENT_WSA_SECRET_ID_FILE", "")
		t.Setenv("TENCENT_WSA_SECRET_KEY", "")
		t.Setenv("TENCENT_WSA_SECRET_KEY_FILE", "")
		t.Setenv("DEEPSEEK_TOOLS_API_KEY_FILE", "")
		t.Setenv("TENCENT_WSA_API_KEY", "")
		t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-only-key")
		t.Setenv("DEEPSEEK_TOOLS_BASE_URL", dsSrv.URL)

		// 1. Upstream failure refunds SQL directly -> immediate retry succeeds with same 100k token.
		failUpstream = true
		rec := invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"fail first"}`, ToolWebSearch)
		require.Equal(t, http.StatusBadGateway, rec.Code)

		// 2. Empty result refunds SQL directly -> immediate retry still succeeds.
		failUpstream = false
		returnEmpty = true
		rec = invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"empty second"}`, ToolWebSearch)
		require.Equal(t, http.StatusOK, rec.Code)

		// 3. Simulate unflushed pending relay debit (-50k) in BatchUpdateTypeTokenQuota:
		// effective remain is 100k - 50k = 50k < 100k, so search must be rejected with 402!
		require.NoError(t, model.DecreaseTokenQuota(token.Id, token.Key, 50000))
		returnEmpty = false
		rec = invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"should not overspend"}`, ToolWebSearch)
		require.Equal(t, http.StatusPaymentRequired, rec.Code)
		// Cancel out the simulated pending delta and confirm normal call succeeds.
		require.NoError(t, model.IncreaseTokenQuota(token.Id, token.Key, 50000))
		rec = invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"now succeeds"}`, ToolWebSearch)
		require.Equal(t, http.StatusOK, rec.Code)

		walletQ, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, false)
		require.NoError(t, err)
		require.Equal(t, 400000, walletQ)
		var tok model.Token
		require.NoError(t, model.DB.First(&tok, token.Id).Error)
		require.Equal(t, 0, tok.RemainQuota)
		require.Equal(t, 100000, tok.UsedQuota)
	})

	t.Run("ssrf model allowlist and insufficient wallet guards", func(t *testing.T) {
		var upstreamHits int
		dsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamHits++
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer dsSrv.Close()
		t.Setenv("TENCENT_WSA_API_KEY", "")
		t.Setenv("TENCENT_WSA_API_KEY_FILE", "")
		t.Setenv("TENCENT_WSA_SECRET_ID", "")
		t.Setenv("TENCENT_WSA_SECRET_ID_FILE", "")
		t.Setenv("TENCENT_WSA_SECRET_KEY", "")
		t.Setenv("TENCENT_WSA_SECRET_KEY_FILE", "")
		t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-only-key")
		t.Setenv("DEEPSEEK_TOOLS_BASE_URL", dsSrv.URL)

		user, token := setupBeefTVWebToolsTest(t, 500000, false, 200000, "")
		// SSRF internal URL rejected before upstream or billing.
		rec := invokeWebToolHandler(t, user, token, "/v1/tools/fetch", `{"url":"http://127.0.0.1:18300/api/status"}`, ToolWebFetch)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, 0, upstreamHits)

		// Upstream 429 propagates HTTP 429 and refunds completely.
		rec = invokeWebToolHandler(t, user, token, "/v1/tools/search", `{"query":"429 test"}`, ToolWebSearch)
		require.Equal(t, http.StatusTooManyRequests, rec.Code)
		walletQ, err := model.GetUserQuotaForMarket(user.Id, model.WalletMarketEnterprise, false)
		require.NoError(t, err)
		require.Equal(t, 500000, walletQ)
	})

	t.Run("model allowlist rejects excluded tool", func(t *testing.T) {
		t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-only-key")
		restrictedUser, restrictedToken := setupBeefTVWebToolsTest(t, 500000, true, 0, "deepseek-v4.1-flash")
		rec := invokeWebToolHandler(t, restrictedUser, restrictedToken, "/v1/tools/search", `{"query":"blocked"}`, ToolWebSearch)
		require.Equal(t, http.StatusForbidden, rec.Code)
	})

	t.Run("insufficient wallet quota rolls back atomically", func(t *testing.T) {
		t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-only-key")
		poorUser, poorToken := setupBeefTVWebToolsTest(t, 10000, false, 500000, "")
		rec := invokeWebToolHandler(t, poorUser, poorToken, "/v1/tools/search", `{"query":"too poor"}`, ToolWebSearch)
		require.Equal(t, http.StatusPaymentRequired, rec.Code)
		var poorTok model.Token
		require.NoError(t, model.DB.First(&poorTok, poorToken.Id).Error)
		require.Equal(t, 500000, poorTok.RemainQuota)
	})
}
