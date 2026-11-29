package service

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestWebToolsPricingDefaultsAndOverrides(t *testing.T) {
	oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook)) })

	t.Setenv("WEB_TOOLS_SEARCH_PRICE_CNY", "")
	t.Setenv("WEB_TOOLS_FETCH_PRICE_CNY", "")
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))

	require.InDelta(t, 0.20, WebToolsSearchPriceCNY(), 1e-9)
	require.InDelta(t, 0.05, WebToolsFetchPriceCNY(), 1e-9)
	require.Equal(t, 100000, WebToolsQuotaForCNY(WebToolsSearchPriceCNY()))
	require.Equal(t, 25000, WebToolsQuotaForCNY(WebToolsFetchPriceCNY()))
	// IEEE-754 rounding: 0.29 * 500000 = 144999.99999999997 must round to 145000, not truncate.
	require.Equal(t, 145000, WebToolsQuotaForCNY(0.29))

	t.Setenv("WEB_TOOLS_SEARCH_PRICE_CNY", "0.15")
	t.Setenv("WEB_TOOLS_FETCH_PRICE_CNY", "0.03")
	require.InDelta(t, 0.15, WebToolsSearchPriceCNY(), 1e-9)
	require.InDelta(t, 0.03, WebToolsFetchPriceCNY(), 1e-9)

	// EnterpriseCNYPricebook takes precedence over env override.
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
		"beeftv-web-search":{"fixed_cny":0.12},
		"beeftv-web-fetch":{"fixed_cny":0.02}
	}`))
	require.InDelta(t, 0.12, WebToolsSearchPriceCNY(), 1e-9)
	require.InDelta(t, 0.02, WebToolsFetchPriceCNY(), 1e-9)
}

func TestWebToolsSearchTencentPrimaryDeepSeekFallbackAndSchema(t *testing.T) {
	var tencentCalls int
	var deepseekCalls int
	var tencentModeFail bool
	var tencentEmpty bool
	var deepseekRateLimit bool
	var lastTencentPayload map[string]any
	var lastDeepSeekPayload map[string]any

	tencentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tencentCalls++
		require.Equal(t, "Bearer wsa-secret-test-key", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&lastTencentPayload))
		if tencentModeFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"InternalError","Message":"boom"}}}`))
			return
		}
		if tencentEmpty {
			_, _ = w.Write([]byte(`{"Response":{"Version":"standard","Pages":[]}}`))
			return
		}
		// Include a URL-less item to verify it is dropped.
		pBad, _ := json.Marshal(map[string]any{"title": "No URL item", "url": ""})
		p1, _ := json.Marshal(map[string]any{
			"title":   "2026 圣诞广告精选",
			"url":     "https://example.com/xmas-2026",
			"passage": "简短摘要内容",
			"content": "完整正文内容，包含详细案例拆解与画面风格描述。",
			"date":    "2026/11/25 11:00:00",
			"site":    "数英网",
			"score":   0.78,
		})
		p2, _ := json.Marshal(map[string]any{
			"title":   "第二条结果",
			"url":     "https://example.com/second",
			"passage": "第二条摘要",
			"score":   0.71,
		})
		p3, _ := json.Marshal(map[string]any{
			"title":   "第三条结果",
			"url":     "https://example.com/third",
			"passage": "第三条摘要",
			"score":   0.65,
		})
		resp := map[string]any{
			"Response": map[string]any{
				"Version": "standard",
				"Pages":   []string{string(pBad), string(p1), string(p2), string(p3)},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer tencentSrv.Close()

	deepseekSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deepseekCalls++
		require.Equal(t, "/tools/search", r.URL.Path)
		require.Equal(t, "Bearer ds-secret-test-key", r.Header.Get("Authorization"))
		require.NoError(t, json.NewDecoder(r.Body).Decode(&lastDeepSeekPayload))
		if deepseekRateLimit {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{
					"title": "URL-less entry should be dropped",
					"url":   "",
				},
				{
					"title":        "DeepSeek Fallback Result",
					"url":          "https://api-docs.deepseek.com/",
					"summary":      "Fallback summary text",
					"content":      "Fallback full content",
					"date":         "2026-11-28",
					"rerank_score": 0.91,
				},
			},
		})
	}))
	defer deepseekSrv.Close()

	t.Setenv("TENCENT_WSA_API_KEY_FILE", "")
	t.Setenv("DEEPSEEK_TOOLS_API_KEY_FILE", "")
	t.Setenv("TENCENT_WSA_API_KEY", "wsa-secret-test-key")
	t.Setenv("TENCENT_WSA_ENDPOINT", tencentSrv.URL)
	t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-secret-test-key")
	t.Setenv("DEEPSEEK_TOOLS_BASE_URL", deepseekSrv.URL)

	// 1. Primary Tencent WSA succeeds, drops URL-less entry, slices to Count, hides Provider from JSON.
	res, err := ExecuteWebToolSearch(context.Background(), WebToolSearchRequest{
		Query:       "2026 圣诞营销短片",
		Count:       2,
		NeedContent: false,
	})
	require.NoError(t, err)
	require.Equal(t, WebToolProviderTencentWSA, res.Provider)
	require.Len(t, res.Results, 2)
	require.Equal(t, float64(10), lastTencentPayload["Cnt"])
	require.Equal(t, float64(2), lastTencentPayload["Mode"])
	require.Equal(t, "2026 圣诞广告精选", res.Results[0].Title)
	require.Equal(t, "数英网", res.Results[0].Site)
	rawJSON, err := json.Marshal(res)
	require.NoError(t, err)
	require.NotContains(t, string(rawJSON), `"provider"`)
	require.NotContains(t, string(rawJSON), "tencent_wsa")
	require.Contains(t, string(rawJSON), `"content":""`)
	require.Equal(t, 1, tencentCalls)
	require.Equal(t, 0, deepseekCalls)

	// 2. Tencent failure falls back to DeepSeek, translating site filter & clamping query to 128 runes.
	tencentModeFail = true
	longQuery := strings.Repeat("创", 180)
	res, err = ExecuteWebToolSearch(context.Background(), WebToolSearchRequest{
		Query:       longQuery,
		Count:       5,
		Site:        "docs.byteplus.com",
		NeedContent: false,
	})
	require.NoError(t, err)
	require.Equal(t, WebToolProviderDeepSeek, res.Provider)
	require.Len(t, res.Results, 1)
	dsQuery, _ := lastDeepSeekPayload["query"].(string)
	require.LessOrEqual(t, utf8.RuneCountInString(dsQuery), 128)
	require.True(t, strings.HasSuffix(dsQuery, "site:docs.byteplus.com"))
	require.Equal(t, 1, deepseekCalls)

	// 3. Tencent empty results also fall back to DeepSeek with exclude: translation.
	tencentModeFail = false
	tencentEmpty = true
	res, err = ExecuteWebToolSearch(context.Background(), WebToolSearchRequest{
		Query: "ai video",
		Site:  "exclude:spam.com|ads.net",
		Count: 5,
	})
	require.NoError(t, err)
	require.Equal(t, WebToolProviderDeepSeek, res.Provider)
	dsQuery, _ = lastDeepSeekPayload["query"].(string)
	require.Contains(t, dsQuery, "-site:spam.com -site:ads.net")

	// 4. DeepSeek 429 returns typed ErrWebToolRateLimited.
	deepseekRateLimit = true
	_, err = ExecuteWebToolSearch(context.Background(), WebToolSearchRequest{Query: "rate limited"})
	require.ErrorIs(t, err, ErrWebToolRateLimited)
}

func TestWebToolsFetchSSRFRedirectRefusalAndSchema(t *testing.T) {
	oldLookup := webToolsLookupIP
	t.Cleanup(func() { webToolsLookupIP = oldLookup })
	webToolsLookupIP = func(_ context.Context, host string) ([]net.IPAddr, error) {
		switch host {
		case "public.example.com":
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		case "private.example.com":
			return []net.IPAddr{{IP: net.ParseIP("10.0.0.8")}}, nil
		case "metadata.example.com":
			return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
		default:
			return nil, &net.DNSError{Err: "no such host", Name: host}
		}
	}

	blocked := []string{
		"",
		"ftp://public.example.com/file",
		"file:///etc/passwd",
		"http://user:pass@public.example.com/",
		"http://localhost/admin",
		"http://127.0.0.1:18300/api/status",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/",
		"http://192.168.1.1/",
		"http://[::1]/",
		"https://private.example.com/secret",
		"https://metadata.example.com/",
	}
	for _, raw := range blocked {
		_, err := ValidateWebToolFetchURL(context.Background(), raw)
		require.ErrorIs(t, err, ErrWebToolInvalidURL, "expected SSRF rejection for %q", raw)
	}

	valid, err := ValidateWebToolFetchURL(context.Background(), "https://public.example.com/docs")
	require.NoError(t, err)
	require.Equal(t, "https://public.example.com/docs", valid)

	// Upstream 302 redirect must be refused (never followed).
	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:18300/api/status", http.StatusFound)
	}))
	defer redirectSrv.Close()

	t.Setenv("DEEPSEEK_TOOLS_API_KEY_FILE", "")
	t.Setenv("DEEPSEEK_TOOLS_API_KEY", "ds-fetch-key")
	t.Setenv("DEEPSEEK_TOOLS_BASE_URL", redirectSrv.URL)
	_, err = ExecuteWebToolFetch(context.Background(), WebToolFetchRequest{URL: "https://public.example.com/docs"})
	require.ErrorIs(t, err, ErrWebToolUpstream)

	// Happy path emits required "title" even when empty, omits "provider", and caps huge bodies < 2 MiB.
	fetchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/tools/fetch", r.URL.Path)
		require.Equal(t, "Bearer ds-fetch-key", r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title":   "",
			"content": strings.Repeat("a", webToolMaxFetchContentBytes+5000),
		})
	}))
	defer fetchSrv.Close()
	t.Setenv("DEEPSEEK_TOOLS_BASE_URL", fetchSrv.URL)

	got, err := ExecuteWebToolFetch(context.Background(), WebToolFetchRequest{URL: "https://public.example.com/docs"})
	require.NoError(t, err)
	require.Equal(t, WebToolProviderDeepSeek, got.Provider)
	require.LessOrEqual(t, len(got.Content), webToolMaxFetchContentBytes)
	rawJSON, err := json.Marshal(got)
	require.NoError(t, err)
	require.Contains(t, string(rawJSON), `"title":""`)
	require.NotContains(t, string(rawJSON), `"provider"`)
	require.NotContains(t, string(rawJSON), "deepseek")
}

func TestWebToolsRestrictedSecretFileLoading(t *testing.T) {
	dir := t.TempDir()
	goodFile := filepath.Join(dir, "wsa.key")
	require.NoError(t, os.WriteFile(goodFile, []byte("sk-valid-secret-file-1234567890123456\n"), 0o600))

	t.Setenv("TENCENT_WSA_API_KEY", "")
	t.Setenv("TENCENT_WSA_API_KEY_FILE", goodFile)
	t.Setenv("DEEPSEEK_TOOLS_API_KEY", "")
	t.Setenv("DEEPSEEK_TOOLS_API_KEY_FILE", "")
	require.True(t, WebToolsSearchConfigured())
	require.False(t, WebToolsFetchConfigured())

	// World-readable secret file must be rejected.
	badFile := filepath.Join(dir, "bad.key")
	require.NoError(t, os.WriteFile(badFile, []byte("sk-valid-secret-file-1234567890123456\n"), 0o644))
	t.Setenv("TENCENT_WSA_API_KEY_FILE", badFile)
	require.False(t, WebToolsSearchConfigured())
}
