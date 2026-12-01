package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/tencenttc3"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const (
	// WebSearchModelName and WebFetchModelName are the canonical tool model IDs
	// used across /v1/tools/* billing logs, EnterpriseCNYPricebook overrides,
	// token model allowlists, and the official pricing catalog.
	WebSearchModelName = "beeftv-web-search"
	WebFetchModelName  = "beeftv-web-fetch"

	// Default sell prices in CNY (10x official list prices: Tencent Yuanbao Search
	// Standard ¥0.02/call -> ¥0.20/call; DeepSeek Fetch ¥0.005/call -> ¥0.05/call).
	DefaultWebSearchPriceCNY = 0.20
	DefaultWebFetchPriceCNY  = 0.05

	defaultTencentWSAEndpoint    = "https://api.wsa.cloud.tencent.com/SearchPro"
	defaultTencentWSATC3Endpoint = "https://wsa.tencentcloudapi.com"
	tencentWSATC3Service         = "wsa"
	tencentWSATC3Action          = "SearchPro"
	tencentWSATC3Version         = "2025-05-08"
	defaultDeepSeekToolsBaseURL  = "https://api.deepseek.com/v1"

	webToolMaxQueryRunes         = 400
	deepSeekSearchMaxQueryRunes  = 128
	webToolDefaultCount          = 8
	webToolMaxCount              = 20
	webToolMaxResponseBytes      = 8 * 1024 * 1024
	webToolMaxFetchContentBytes  = 1024 * 1024 // < BeefTV desktop client's 2 MiB response limit
	webToolUpstreamTimeout       = 25 * time.Second
	webToolPrimaryFallbackBudget = 14 * time.Second
)

const (
	WebToolProviderTencentWSA = "tencent_wsa"
	WebToolProviderDeepSeek   = "deepseek"
)

var (
	ErrWebToolNotConfigured = errors.New("web tool upstream is not configured")
	ErrWebToolInvalidURL    = errors.New("invalid or disallowed fetch url")
	ErrWebToolRateLimited   = errors.New("web tool upstream rate limited")
	ErrWebToolUpstream      = errors.New("web tool upstream request failed")
)

// WebToolSearchRequest matches BeefTV desktop client & DeepSeek /v1/tools/search.
type WebToolSearchRequest struct {
	Query       string `json:"query"`
	Count       int    `json:"count,omitempty"`
	MaxResults  int    `json:"max_results,omitempty"`
	NeedContent bool   `json:"need_content,omitempty"`
	Mode        *int   `json:"mode,omitempty"`
	Site        string `json:"site,omitempty"`
	Freshness   string `json:"freshness,omitempty"`
}

// WebToolSearchItem is the normalized result item returned to BeefTV and API callers.
// Content is always emitted (empty string when need_content=false) for DeepSeek schema parity.
type WebToolSearchItem struct {
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Snippet     string  `json:"snippet,omitempty"`
	Summary     string  `json:"summary,omitempty"`
	Content     string  `json:"content"`
	Date        string  `json:"date,omitempty"`
	Site        string  `json:"site,omitempty"`
	RerankScore float64 `json:"rerank_score,omitempty"`
	Score       float64 `json:"score,omitempty"`
}

// WebToolSearchResponse is the HTTP 200 payload of POST /v1/tools/search.
// Provider is operator-only metadata and is intentionally omitted from JSON.
type WebToolSearchResponse struct {
	Results  []WebToolSearchItem `json:"results"`
	Provider string              `json:"-"`
}

// WebToolFetchRequest is the request payload of POST /v1/tools/fetch.
type WebToolFetchRequest struct {
	URL string `json:"url"`
}

// WebToolFetchResponse is the HTTP 200 payload of POST /v1/tools/fetch.
// Title is always emitted for DeepSeek schema parity; Provider is operator-only.
type WebToolFetchResponse struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Content  string `json:"content"`
	Provider string `json:"-"`
}

type webToolHTTPStatusError struct {
	provider string
	status   int
}

func (e *webToolHTTPStatusError) Error() string {
	return fmt.Sprintf("%s http %d", e.provider, e.status)
}

// Injectable hooks for deterministic unit tests (never mutated in production).
var (
	webToolsHTTPClient = &http.Client{
		Timeout: webToolUpstreamTimeout,
		// Direct JSON POST APIs never require redirect following; refusing 3xx
		// eliminates HTTPS->HTTP Authorization downgrade and SSRF redirect pivots.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	webToolsLookupIP = net.DefaultResolver.LookupIPAddr
)

func resolveWebToolSecret(valueEnv, fileEnv string) (string, error) {
	if strings.TrimSpace(os.Getenv(fileEnv)) != "" {
		return common.ReadRestrictedSingleLineSecretFile(valueEnv, fileEnv)
	}
	return strings.TrimSpace(os.Getenv(valueEnv)), nil
}

type tencentWSAAuth struct {
	mode      string // "tc3", "bearer", or ""
	apiKey    string
	secretID  string
	secretKey string
}

func (a tencentWSAAuth) configured() bool {
	return a.mode != ""
}

func hasAnyEnv(names ...string) bool {
	for _, name := range names {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

// resolveTencentWSAAuth resolves a single active auth mode for Tencent Cloud WSA.
// Least-privilege CAM TC3 AKSK takes precedence over the legacy Service API Key
// when TC3 variables are configured, avoiding loading unused credentials.
func resolveTencentWSAAuth() (tencentWSAAuth, error) {
	if hasAnyEnv("TENCENT_WSA_SECRET_ID", "TENCENT_WSA_SECRET_ID_FILE", "TENCENT_WSA_SECRET_KEY", "TENCENT_WSA_SECRET_KEY_FILE") {
		sid, sidErr := resolveWebToolSecret("TENCENT_WSA_SECRET_ID", "TENCENT_WSA_SECRET_ID_FILE")
		if sidErr != nil {
			return tencentWSAAuth{}, sidErr
		}
		skey, skeyErr := resolveWebToolSecret("TENCENT_WSA_SECRET_KEY", "TENCENT_WSA_SECRET_KEY_FILE")
		if skeyErr != nil {
			return tencentWSAAuth{}, skeyErr
		}
		if sid == "" || skey == "" {
			return tencentWSAAuth{}, errors.New("both TENCENT_WSA_SECRET_ID and TENCENT_WSA_SECRET_KEY must be configured")
		}
		return tencentWSAAuth{mode: "tc3", secretID: sid, secretKey: skey}, nil
	}
	if hasAnyEnv("TENCENT_WSA_API_KEY", "TENCENT_WSA_API_KEY_FILE") {
		key, err := resolveWebToolSecret("TENCENT_WSA_API_KEY", "TENCENT_WSA_API_KEY_FILE")
		if err != nil {
			return tencentWSAAuth{}, err
		}
		if key != "" {
			return tencentWSAAuth{mode: "bearer", apiKey: key}, nil
		}
	}
	return tencentWSAAuth{}, nil
}

func deepSeekToolsAPIKey() (string, error) {
	return resolveWebToolSecret("DEEPSEEK_TOOLS_API_KEY", "DEEPSEEK_TOOLS_API_KEY_FILE")
}

func tencentWSAEndpoint() string {
	if raw := strings.TrimSpace(os.Getenv("TENCENT_WSA_ENDPOINT")); raw != "" {
		return raw
	}
	return defaultTencentWSAEndpoint
}

func tencentWSATC3Endpoint() string {
	if raw := strings.TrimSpace(os.Getenv("TENCENT_WSA_TC3_ENDPOINT")); raw != "" {
		return raw
	}
	return defaultTencentWSATC3Endpoint
}

func deepSeekToolsBaseURL() string {
	if raw := strings.TrimSpace(os.Getenv("DEEPSEEK_TOOLS_BASE_URL")); raw != "" {
		return strings.TrimRight(raw, "/")
	}
	return defaultDeepSeekToolsBaseURL
}

// WebToolsSearchConfigured reports whether at least one search upstream
// (Tencent WSA via TC3 AKSK or Service API Key, or DeepSeek) has a valid configured credential.
func WebToolsSearchConfigured() bool {
	if wsaAuth, err := resolveTencentWSAAuth(); err == nil && wsaAuth.configured() {
		return true
	}
	if key, err := deepSeekToolsAPIKey(); err == nil && key != "" {
		return true
	}
	return false
}

// WebToolsFetchConfigured reports whether the remote fetch upstream (DeepSeek)
// has a valid configured credential.
func WebToolsFetchConfigured() bool {
	key, err := deepSeekToolsAPIKey()
	return err == nil && key != ""
}

func resolveWebToolPriceCNY(modelName, envName string, fallback float64) float64 {
	if price, ok := ratio_setting.EnterpriseCNYModelPriceFor(modelName); ok && price.FixedCNY != nil && !math.IsNaN(*price.FixedCNY) && !math.IsInf(*price.FixedCNY, 0) && *price.FixedCNY >= 0 {
		return *price.FixedCNY
	}
	if raw := strings.TrimSpace(os.Getenv(envName)); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed >= 0 {
			return parsed
		}
	}
	return fallback
}

// WebToolsSearchPriceCNY returns the authoritative per-request CNY sell price for web search.
func WebToolsSearchPriceCNY() float64 {
	return resolveWebToolPriceCNY(WebSearchModelName, "WEB_TOOLS_SEARCH_PRICE_CNY", DefaultWebSearchPriceCNY)
}

// WebToolsFetchPriceCNY returns the authoritative per-request CNY sell price for web fetch.
func WebToolsFetchPriceCNY() float64 {
	return resolveWebToolPriceCNY(WebFetchModelName, "WEB_TOOLS_FETCH_PRICE_CNY", DefaultWebFetchPriceCNY)
}

// WebToolsQuotaForCNY converts a CNY unit price into rounded internal wallet quota units.
func WebToolsQuotaForCNY(cny float64) int {
	if cny <= 0 || math.IsNaN(cny) || math.IsInf(cny, 0) {
		return 0
	}
	quota := math.Round(cny * common.QuotaPerUnit)
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota <= 0 {
		return 0
	}
	if quota > float64(math.MaxInt32) {
		return math.MaxInt32
	}
	return int(quota)
}

// NormalizeWebToolSearchRequest cleans and bounds user input before upstream execution.
func NormalizeWebToolSearchRequest(req WebToolSearchRequest) (WebToolSearchRequest, error) {
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return req, errors.New("query is required")
	}
	if utf8.RuneCountInString(req.Query) > webToolMaxQueryRunes {
		req.Query = truncateWebToolRunes(req.Query, webToolMaxQueryRunes)
	}
	count := req.Count
	if count <= 0 {
		count = req.MaxResults
	}
	if count <= 0 {
		count = webToolDefaultCount
	}
	if count > webToolMaxCount {
		count = webToolMaxCount
	}
	req.Count = count
	req.MaxResults = count
	req.Site = strings.TrimSpace(req.Site)
	req.Freshness = strings.TrimSpace(req.Freshness)
	if req.Mode != nil {
		m := *req.Mode
		if m < 0 || m > 2 {
			return req, errors.New("mode must be 0, 1, or 2")
		}
	}
	return req, nil
}

// ValidateWebToolFetchURL enforces strict public http/https URL and SSRF checks
// before billing or calling the remote fetch upstream.
func ValidateWebToolFetchURL(ctx context.Context, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", fmt.Errorf("%w: url is required", ErrWebToolInvalidURL)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: malformed url", ErrWebToolInvalidURL)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: only http and https urls are supported", ErrWebToolInvalidURL)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("%w: credentialed urls are not allowed", ErrWebToolInvalidURL)
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
	if host == "" {
		return "", fmt.Errorf("%w: url host is required", ErrWebToolInvalidURL)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return "", fmt.Errorf("%w: internal host is not allowed", ErrWebToolInvalidURL)
	}
	if ip := net.ParseIP(host); ip != nil {
		if common.IsSSRFBlockedIP(ip) {
			return "", fmt.Errorf("%w: non-public ip address is not allowed", ErrWebToolInvalidURL)
		}
		return parsed.String(), nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := webToolsLookupIP(resolveCtx, host)
	if err != nil || len(addrs) == 0 {
		return "", fmt.Errorf("%w: unable to resolve host", ErrWebToolInvalidURL)
	}
	for _, addr := range addrs {
		if common.IsSSRFBlockedIP(addr.IP) {
			return "", fmt.Errorf("%w: host resolves to non-public ip", ErrWebToolInvalidURL)
		}
	}
	return parsed.String(), nil
}

// ExecuteWebToolSearch normalizes req and executes primary/fallback web search.
func ExecuteWebToolSearch(ctx context.Context, req WebToolSearchRequest) (WebToolSearchResponse, error) {
	normalized, err := NormalizeWebToolSearchRequest(req)
	if err != nil {
		return WebToolSearchResponse{}, err
	}
	return ExecuteWebToolSearchNormalized(ctx, normalized)
}

// ExecuteWebToolSearchNormalized executes web search on an already-normalized request:
// Tencent Cloud Yuanbao Search (SearchPro via TC3 AKSK or Service API Key) primary -> DeepSeek /v1/tools/search fallback.
func ExecuteWebToolSearchNormalized(ctx context.Context, req WebToolSearchRequest) (WebToolSearchResponse, error) {
	wsaAuth, wsaAuthErr := resolveTencentWSAAuth()
	if wsaAuthErr != nil {
		common.SysError("web tools: invalid Tencent WSA configuration: " + wsaAuthErr.Error())
		wsaAuth = tencentWSAAuth{}
	}
	dsKey, dsKeyErr := deepSeekToolsAPIKey()
	if dsKeyErr != nil {
		common.SysError("web tools: invalid DEEPSEEK_TOOLS_API_KEY configuration: " + dsKeyErr.Error())
		dsKey = ""
	}
	if !wsaAuth.configured() && dsKey == "" {
		return WebToolSearchResponse{}, ErrWebToolNotConfigured
	}

	var lastErr error
	if wsaAuth.configured() {
		primaryCtx := ctx
		var cancel context.CancelFunc
		if dsKey != "" {
			// Reserve headroom for DeepSeek fallback inside the caller's deadline.
			primaryCtx, cancel = context.WithTimeout(ctx, webToolPrimaryFallbackBudget)
		}
		items, callErr := callTencentWSASearch(primaryCtx, wsaAuth, req)
		if cancel != nil {
			cancel()
		}
		if callErr == nil && len(items) > 0 {
			return WebToolSearchResponse{
				Results:  items,
				Provider: WebToolProviderTencentWSA,
			}, nil
		}
		if callErr != nil {
			lastErr = callErr
			common.SysLog(fmt.Sprintf("web tools: tencent_wsa (%s) search failed, fallback=%v: %s", wsaAuth.mode, dsKey != "", callErr.Error()))
		} else if dsKey == "" {
			return WebToolSearchResponse{
				Results:  []WebToolSearchItem{},
				Provider: WebToolProviderTencentWSA,
			}, nil
		}
	}

	if dsKey != "" {
		items, callErr := callDeepSeekToolSearch(ctx, deepSeekToolsBaseURL(), dsKey, req)
		if callErr == nil {
			return WebToolSearchResponse{
				Results:  items,
				Provider: WebToolProviderDeepSeek,
			}, nil
		}
		lastErr = callErr
		common.SysLog("web tools: deepseek search failed: " + callErr.Error())
	}

	return WebToolSearchResponse{}, wrapWebToolUpstreamError(lastErr)
}

// ExecuteWebToolFetch validates req.URL and extracts clean page content using DeepSeek /v1/tools/fetch.
func ExecuteWebToolFetch(ctx context.Context, req WebToolFetchRequest) (WebToolFetchResponse, error) {
	normalizedURL, err := ValidateWebToolFetchURL(ctx, req.URL)
	if err != nil {
		return WebToolFetchResponse{}, err
	}
	return ExecuteWebToolFetchValidated(ctx, normalizedURL)
}

// ExecuteWebToolFetchValidated extracts clean page content for an already-validated public URL.
func ExecuteWebToolFetchValidated(ctx context.Context, normalizedURL string) (WebToolFetchResponse, error) {
	dsKey, keyErr := deepSeekToolsAPIKey()
	if keyErr != nil {
		common.SysError("web tools: invalid DEEPSEEK_TOOLS_API_KEY configuration: " + keyErr.Error())
		return WebToolFetchResponse{}, ErrWebToolNotConfigured
	}
	if dsKey == "" {
		return WebToolFetchResponse{}, ErrWebToolNotConfigured
	}

	title, content, err := callDeepSeekToolFetch(ctx, deepSeekToolsBaseURL(), dsKey, normalizedURL)
	if err != nil {
		return WebToolFetchResponse{}, wrapWebToolUpstreamError(err)
	}
	return WebToolFetchResponse{
		URL:      normalizedURL,
		Title:    title,
		Content:  truncateWebToolUTF8Bytes(content, webToolMaxFetchContentBytes),
		Provider: WebToolProviderDeepSeek,
	}, nil
}

func wrapWebToolUpstreamError(err error) error {
	if err == nil {
		return ErrWebToolUpstream
	}
	var statusErr *webToolHTTPStatusError
	if errors.As(err, &statusErr) && statusErr.status == http.StatusTooManyRequests {
		return fmt.Errorf("%w: %v", ErrWebToolRateLimited, err)
	}
	return fmt.Errorf("%w: %v", ErrWebToolUpstream, err)
}

func tencentWSACount(requested int) int {
	// Tencent SearchPro standard edition accepts discrete Cnt values: 10, 20, 30, 40, 50.
	if requested <= 10 {
		return 10
	}
	return 20
}

func callTencentWSASearch(ctx context.Context, auth tencentWSAAuth, req WebToolSearchRequest) ([]WebToolSearchItem, error) {
	mode := 2
	if req.Mode != nil {
		mode = *req.Mode
	}
	payload := map[string]any{
		"Query": req.Query,
		"Mode":  mode,
		"Cnt":   tencentWSACount(req.Count),
	}
	if req.Site != "" {
		payload["Site"] = req.Site
	}
	if req.Freshness != "" {
		payload["Freshness"] = req.Freshness
	}

	var status int
	var raw []byte
	var err error
	if auth.mode == "tc3" {
		status, raw, err = postTencentWSATC3JSON(ctx, tencentWSATC3Endpoint(), auth.secretID, auth.secretKey, payload)
	} else {
		status, raw, err = postWebToolJSON(ctx, tencentWSAEndpoint(), auth.apiKey, payload)
	}
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &webToolHTTPStatusError{provider: WebToolProviderTencentWSA, status: status}
	}

	var envelope struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
			Pages []json.RawMessage `json:"Pages"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("tencent_wsa invalid json: %w", err)
	}
	if envelope.Response.Error != nil && envelope.Response.Error.Code != "" {
		return nil, fmt.Errorf("tencent_wsa api error %s", envelope.Response.Error.Code)
	}

	items := make([]WebToolSearchItem, 0, len(envelope.Response.Pages))
	for _, rawPage := range envelope.Response.Pages {
		var pageJSON string
		var pageBytes []byte
		if err := json.Unmarshal(rawPage, &pageJSON); err == nil {
			pageBytes = []byte(pageJSON)
		} else {
			pageBytes = rawPage
		}
		var page struct {
			Title   string  `json:"title"`
			URL     string  `json:"url"`
			Passage string  `json:"passage"`
			Content string  `json:"content"`
			Date    string  `json:"date"`
			Site    string  `json:"site"`
			Score   float64 `json:"score"`
		}
		if err := json.Unmarshal(pageBytes, &page); err != nil {
			continue
		}
		u := strings.TrimSpace(page.URL)
		if u == "" {
			continue
		}
		title := strings.TrimSpace(page.Title)
		passage := strings.TrimSpace(page.Passage)
		body := strings.TrimSpace(page.Content)
		summarySource := body
		if summarySource == "" {
			summarySource = passage
		}
		snippetSource := passage
		if snippetSource == "" {
			snippetSource = body
		}
		item := WebToolSearchItem{
			Title:       title,
			URL:         u,
			Snippet:     truncateWebToolRunes(snippetSource, 500),
			Summary:     truncateWebToolRunes(summarySource, 1500),
			Content:     "",
			Date:        strings.TrimSpace(page.Date),
			Site:        strings.TrimSpace(page.Site),
			RerankScore: page.Score,
			Score:       page.Score,
		}
		if req.NeedContent && summarySource != "" {
			item.Content = truncateWebToolRunes(summarySource, 4000)
		}
		items = append(items, item)
		if len(items) >= req.Count {
			break
		}
	}
	return items, nil
}

func buildDeepSeekFallbackQuery(req WebToolSearchRequest) string {
	var operators []string
	if site := strings.TrimSpace(req.Site); site != "" {
		if strings.HasPrefix(strings.ToLower(site), "exclude:") {
			rest := strings.TrimSpace(site[len("exclude:"):])
			for _, host := range strings.Split(rest, "|") {
				h := strings.TrimSpace(host)
				if h != "" && !strings.ContainsAny(h, " \t\r\n") {
					operators = append(operators, "-site:"+h)
				}
			}
		} else if !strings.ContainsAny(site, " \t\r\n") {
			operators = append(operators, "site:"+site)
		}
	}
	opSuffix := strings.Join(operators, " ")
	baseQuery := strings.TrimSpace(req.Query)
	if opSuffix == "" {
		return truncateWebToolRunes(baseQuery, deepSeekSearchMaxQueryRunes)
	}
	opRunes := utf8.RuneCountInString(opSuffix)
	if opRunes+1 >= deepSeekSearchMaxQueryRunes {
		return truncateWebToolRunes(baseQuery, deepSeekSearchMaxQueryRunes)
	}
	avail := deepSeekSearchMaxQueryRunes - opRunes - 1
	return strings.TrimSpace(truncateWebToolRunes(baseQuery, avail)) + " " + opSuffix
}

func callDeepSeekToolSearch(ctx context.Context, baseURL, apiKey string, req WebToolSearchRequest) ([]WebToolSearchItem, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/tools/search"
	payload := map[string]any{
		"query":        buildDeepSeekFallbackQuery(req),
		"count":        req.Count,
		"need_content": req.NeedContent,
	}
	status, raw, err := postWebToolJSON(ctx, endpoint, apiKey, payload)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, &webToolHTTPStatusError{provider: WebToolProviderDeepSeek, status: status}
	}

	var decoded struct {
		Results []struct {
			Title       string  `json:"title"`
			URL         string  `json:"url"`
			Snippet     string  `json:"snippet"`
			Summary     string  `json:"summary"`
			Content     string  `json:"content"`
			Date        string  `json:"date"`
			PublishTime string  `json:"publish_time"`
			Site        string  `json:"site"`
			RerankScore float64 `json:"rerank_score"`
			Score       float64 `json:"score"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("deepseek search invalid json: %w", err)
	}

	items := make([]WebToolSearchItem, 0, len(decoded.Results))
	for _, r := range decoded.Results {
		u := strings.TrimSpace(r.URL)
		if u == "" {
			continue
		}
		title := strings.TrimSpace(r.Title)
		score := r.RerankScore
		if score == 0 {
			score = r.Score
		}
		date := strings.TrimSpace(r.Date)
		if date == "" {
			date = strings.TrimSpace(r.PublishTime)
		}
		snippet := strings.TrimSpace(r.Snippet)
		summary := strings.TrimSpace(r.Summary)
		if snippet == "" {
			snippet = summary
		}
		item := WebToolSearchItem{
			Title:       title,
			URL:         u,
			Snippet:     truncateWebToolRunes(snippet, 500),
			Summary:     truncateWebToolRunes(summary, 1500),
			Content:     "",
			Date:        date,
			Site:        strings.TrimSpace(r.Site),
			RerankScore: score,
			Score:       score,
		}
		if req.NeedContent && strings.TrimSpace(r.Content) != "" {
			item.Content = truncateWebToolRunes(strings.TrimSpace(r.Content), 4000)
		}
		items = append(items, item)
		if len(items) >= req.Count {
			break
		}
	}
	return items, nil
}

func callDeepSeekToolFetch(ctx context.Context, baseURL, apiKey, targetURL string) (string, string, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/tools/fetch"
	status, raw, err := postWebToolJSON(ctx, endpoint, apiKey, map[string]any{"url": targetURL})
	if err != nil {
		return "", "", err
	}
	if status < 200 || status >= 300 {
		return "", "", &webToolHTTPStatusError{provider: WebToolProviderDeepSeek, status: status}
	}
	var decoded struct {
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return "", "", fmt.Errorf("deepseek fetch invalid json: %w", err)
	}
	content := strings.TrimSpace(decoded.Content)
	if content == "" {
		return "", "", errors.New("deepseek fetch returned empty content")
	}
	return strings.TrimSpace(decoded.Title), content, nil
}

func doWebToolJSONPost(ctx context.Context, endpoint string, payload any, prepare func(req *http.Request, encoded []byte) error) (int, []byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if prepare != nil {
		if err := prepare(req, encoded); err != nil {
			return 0, nil, err
		}
	}
	resp, err := webToolsHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, webToolMaxResponseBytes+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > webToolMaxResponseBytes {
		return resp.StatusCode, nil, errors.New("upstream response exceeds size limit")
	}
	return resp.StatusCode, body, nil
}

func postTencentWSATC3JSON(ctx context.Context, endpoint, secretID, secretKey string, payload any) (int, []byte, error) {
	parsed, err := tencenttc3.ValidateOrigin(endpoint)
	if err != nil {
		return 0, nil, fmt.Errorf("invalid tencent_wsa tc3 endpoint: %w", err)
	}
	canonicalURL := parsed.Scheme + "://" + parsed.Host + "/"
	return doWebToolJSONPost(ctx, canonicalURL, payload, func(req *http.Request, encoded []byte) error {
		auth, ts := tencenttc3.Sign(
			strings.TrimSpace(secretID),
			strings.TrimSpace(secretKey),
			tencentWSATC3Service,
			tencentWSATC3Action,
			req.Host,
			encoded,
			time.Now(),
		)
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", tencenttc3.ContentTypeJSON)
		req.Header.Set("X-TC-Action", tencentWSATC3Action)
		req.Header.Set("X-TC-Version", tencentWSATC3Version)
		req.Header.Set("X-TC-Timestamp", ts)
		return nil
	})
}

func postWebToolJSON(ctx context.Context, endpoint, apiKey string, payload any) (int, []byte, error) {
	return doWebToolJSONPost(ctx, endpoint, payload, func(req *http.Request, _ []byte) error {
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
		if strings.TrimSpace(apiKey) != "" {
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
		}
		return nil
	})
}

func truncateWebToolRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func truncateWebToolUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
