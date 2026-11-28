// Package service —— web_search.go
//
// BeefAPI 自建 Web Search 服务：SearXNG SERP + Go readability 抓正文。
//
// 架构（per docs/specs/playground-phase-2-input-first.spec.md Phase 2.5）:
//
//   user → V2BottomBar toggle 联网 → 前端 buildApiPayload 注入 web_search
//   function tool → 上游 model 返回 tool_call(web_search, query) → 前端
//   useApiRequest dispatcher 拦截 → POST /pg/web_search → 本 service:
//
//     1. SearXNG (self-host docker, SEARXNG_URL env) → JSON SERP top N
//     2. 并行 http.Get 每个 URL（5s timeout）→ go-shiori/go-readability 提正文
//     3. 拼成 [{title, url, snippet, content}] 返回
//
//   前端拿结果 → 作为 tool message append → re-call chat completions → 模型
//   带最新信息回答。
//
// 设计要点:
//   - SearXNG 自建，零第三方 API key，零月费
//   - 任意模型支持（依赖 function calling，现代 chat 模型基本都支持）
//   - 并行抓全文（每 URL 5s timeout），单次搜索总时延 ~3-8s
//   - SearXNG 不通 → 优雅降级返回空数组 + error，前端会让模型自答
//
// 上线 TODO:
//   - SEARXNG_URL env 必须配（owner 已承诺 VPS docker 自己起）
//   - quota 第一期不加（per owner 决定）
//   - 未来加 Tavily / Brave / 国产 provider 时此 service 加 switch 即可

package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	"github.com/QuantumNous/new-api/common"
)

// SSRF protection: SearXNG result URLs are untrusted (poisoned engine could
// return localhost / metadata service / internal IPs). 拒绝 loopback / private /
// link-local / multicast / unspecified 这些非公网 IP。检查在 DNS 解析后做，
// 避免 DNS-rebinding。
var disallowedCIDRs = []string{
	"127.0.0.0/8",    // loopback IPv4
	"169.254.0.0/16", // link-local (含 cloud metadata 169.254.169.254)
	"10.0.0.0/8",     // RFC1918 private
	"172.16.0.0/12",  // RFC1918 private
	"192.168.0.0/16", // RFC1918 private
	"0.0.0.0/8",      // unspecified
	"100.64.0.0/10",  // CGNAT / shared address space
	"::1/128",        // loopback IPv6
	"fe80::/10",      // link-local IPv6
	"fc00::/7",       // unique local IPv6
	"ff00::/8",       // multicast IPv6
}

var disallowedNets = func() []*net.IPNet {
	out := make([]*net.IPNet, 0, len(disallowedCIDRs))
	for _, c := range disallowedCIDRs {
		_, n, err := net.ParseCIDR(c)
		if err == nil {
			out = append(out, n)
		}
	}
	return out
}()

// testAllowLoopback —— **仅测试代码** override（用于 httptest 站点跑测）。
// prod 永远 false，readability fetch 仍走完整 SSRF check。
var testAllowLoopback = false

// isPublicIP true if IP not in any disallowed range above.
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, n := range disallowedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

// WebSearchResult —— 单条 web search 结果，回传给模型作为 tool_result 的一项。
type WebSearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"` // SearXNG 提供的短描述
	Content string `json:"content,omitempty"` // readability 提取的正文（可能为空）
}

// WebSearchOptions —— 上游 caller 控制单次搜索的参数。
type WebSearchOptions struct {
	Query           string   `json:"query"`
	MaxResults      int      `json:"max_results,omitempty"` // 默认 5，上限 10
	Language        string   `json:"language,omitempty"`    // 默认 zh-CN; SearXNG 支持 en, zh, ...
	FetchBody       *bool    `json:"fetch_body,omitempty"`  // 默认 true。false 时跳过 readability，只返 SERP
	AllowedDomains  []string `json:"allowed_domains,omitempty"`
	ExcludedDomains []string `json:"excluded_domains,omitempty"`
}

// searxngResponse —— SearXNG /search?format=json 返回 schema 的子集（只取需要字段）。
type searxngResponse struct {
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
	} `json:"results"`
}

// 全局 readability 用的 http.Client —— per-request timeout 5s，单次 search 总时
// 长由 caller context 控制。CheckRedirect 拒绝跨 host 重定向，避免恶意 URL
// 用 30x → localhost / 内网 IP 绕过 SSRF 检查。
var readabilityClient = &http.Client{
	Timeout: 5 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// 每跳重定向都重新走 SSRF 检查（同 fetchReadableContent 入口校验）
		if err := assertSafeURL(req.URL); err != nil {
			return fmt.Errorf("redirect blocked: %w", err)
		}
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects (>5)")
		}
		return nil
	},
}

// 全局并发限流：所有进行中的 readability fetch 共享。10 用户同时搜索每人 max
// 5 results = 50 个 goroutine 并发对外抓页面，会打爆 file descriptor + 出网
// 带宽。Codex review finding #2.
//
//	limit 16: VPS 4 core，单页 timeout 5s，并发 16 时单次搜索仍 < 10s 总时延。
var fetchSemaphore = make(chan struct{}, 16)

// assertSafeURL DNS 解析 + IP 检查 + scheme 检查，三步守 SSRF 边界。
// 必须在 fetch 前 + 每跳重定向后调一次。
func assertSafeURL(u *url.URL) error {
	if u == nil {
		return fmt.Errorf("nil url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("missing host")
	}
	// 显式禁字面量 localhost（部分 resolver 可能跳过 /etc/hosts）
	hostLower := strings.ToLower(host)
	if hostLower == "localhost" || strings.HasSuffix(hostLower, ".localhost") {
		return fmt.Errorf("disallowed host: %s", host)
	}
	// DNS resolve + 每条 IP 检查
	ips, err := net.LookupIP(host)
	if err != nil {
		return fmt.Errorf("dns lookup %s: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("no IP for %s", host)
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			if testAllowLoopback && ip.IsLoopback() {
				continue // 测试 httptest 站点专用，prod 永远 false
			}
			return fmt.Errorf("disallowed IP %s for host %s (loopback/private/link-local/metadata)", ip, host)
		}
	}
	return nil
}

// SearXNG client —— 不超时整个 search request（caller ctx 控），单条 SearXNG
// HTTP GET 内 30s 兜底。
var searxngClient = &http.Client{
	Timeout: 30 * time.Second,
}

// SearchWeb —— 公开入口。SearXNG 拿 SERP + 并行抓正文。
//
// 上下游契约:
//   - ctx 用于整体取消（前端 timeout / 用户中断）
//   - opts.Query 必须非空，会被 trim
//   - 返回空数组 + error 时由 caller 决定 graceful（前端可继续 chat 不带搜索）
func SearchWeb(ctx context.Context, opts WebSearchOptions) ([]WebSearchResult, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, fmt.Errorf("query is empty")
	}

	maxResults := opts.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	if maxResults > 10 {
		maxResults = 10
	}

	language := opts.Language
	if language == "" {
		language = "zh-CN"
	}

	fetchBody := true
	if opts.FetchBody != nil {
		fetchBody = *opts.FetchBody
	}

	// 1. SearXNG SERP
	serp, err := fetchSearXNG(ctx, query, language)
	if err != nil {
		return nil, fmt.Errorf("searxng failed: %w", err)
	}

	serp = filterWebSearchResults(serp, opts.AllowedDomains, opts.ExcludedDomains)
	if len(serp) > maxResults {
		serp = serp[:maxResults]
	}

	results := make([]WebSearchResult, len(serp))
	for i, item := range serp {
		results[i] = WebSearchResult{
			Title:   item.Title,
			URL:     item.URL,
			Snippet: item.Content,
		}
	}

	// 2. 并行拉正文（如果开启）。每条 5s 内必返（成功或空），不阻塞整体。
	if fetchBody {
		var wg sync.WaitGroup
		for i := range results {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				content, fetchErr := fetchReadableContent(ctx, results[idx].URL)
				if fetchErr != nil {
					// 不阻断：snippet 仍可用，content 留空
					common.SysLog(fmt.Sprintf("web_search readability fail url=%s err=%v", results[idx].URL, fetchErr))
					return
				}
				// 截断防止单页正文吃光 context（10K 字符约 3K-5K token）
				if len(content) > 10000 {
					content = content[:10000] + "..."
				}
				results[idx].Content = content
			}(i)
		}
		wg.Wait()
	}

	return results, nil
}

type webSearchSERPItem struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Content string `json:"content"`
}

func webSearchHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(parsed.Hostname()), "www.")
}

func webSearchDomainAllowed(host, domain string) bool {
	host = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "www.")
	domain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(domain)), "www.")
	if host == "" || domain == "" {
		return false
	}
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func filterWebSearchResults(results []webSearchSERPItem, allowed, excluded []string) []webSearchSERPItem {
	if len(allowed) == 0 && len(excluded) == 0 {
		return results
	}
	filtered := make([]webSearchSERPItem, 0, len(results))
	for _, item := range results {
		host := webSearchHost(item.URL)
		if host == "" {
			continue
		}
		if len(allowed) > 0 {
			matched := false
			for _, domain := range allowed {
				if webSearchDomainAllowed(host, domain) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		excludedHost := false
		for _, domain := range excluded {
			if webSearchDomainAllowed(host, domain) {
				excludedHost = true
				break
			}
		}
		if excludedHost {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

// fetchSearXNG —— 调 SEARXNG_URL 拿 JSON SERP。
//
// SEARXNG_URL 形如 "http://searxng:8080"（容器名）或 "http://localhost:8888"。
// SearXNG 默认 /search 接受 q + format=json + language。
func fetchSearXNG(ctx context.Context, query, language string) ([]webSearchSERPItem, error) {
	base := common.GetEnvOrDefaultString("SEARXNG_URL", "")
	if base == "" {
		return nil, fmt.Errorf("SEARXNG_URL env not configured")
	}
	base = strings.TrimRight(base, "/")

	endpoint := base + "/search"
	params := url.Values{}
	params.Set("q", query)
	params.Set("format", "json")
	params.Set("language", language)
	// engines: 默认 SearXNG enabled engines；可通过 SearXNG settings.yml 限制
	// safesearch: 0 关闭过滤，避免被 family-friendly 拒重要话题
	params.Set("safesearch", "0")

	fullURL := endpoint + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	// SearXNG 默认拒绝 missing user-agent
	req.Header.Set("User-Agent", "BeefAPI-WebSearch/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := searxngClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("searxng status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}

	var parsed searxngResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}

	out := make([]webSearchSERPItem, len(parsed.Results))
	for i, r := range parsed.Results {
		out[i] = webSearchSERPItem{Title: r.Title, URL: r.URL, Content: r.Content}
	}
	return out, nil
}

// fetchReadableContent —— 抓 HTML + readability 提正文。失败返空 + error，
// 由调用方决定降级。
//
// 安全边界 (Codex review BLOCK fix):
//   - assertSafeURL: scheme + DNS-resolved IP 检查，拒 loopback / 私网 / 元数据
//   - readabilityClient.CheckRedirect: 每跳重定向重做 assertSafeURL
//   - fetchSemaphore: 全局并发限 16，防 goroutine 失控 → 出网带宽 / FD 打爆
func fetchReadableContent(ctx context.Context, rawURL string) (string, error) {
	if rawURL == "" {
		return "", fmt.Errorf("empty url")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}

	// SSRF guard：scheme + DNS + IP 三步守
	if err := assertSafeURL(parsed); err != nil {
		return "", err
	}

	// 全局并发限流
	select {
	case fetchSemaphore <- struct{}{}:
		defer func() { <-fetchSemaphore }()
	case <-ctx.Done():
		return "", ctx.Err()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	// 伪装 desktop browser，提高反爬通过率
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := readabilityClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("http get: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d", resp.StatusCode)
	}

	// readability.FromReader 需要 *url.URL 用于解析相对链接
	article, err := readability.FromReader(resp.Body, parsed)
	if err != nil {
		return "", fmt.Errorf("readability: %w", err)
	}

	// 没 Node 说明正文为空或解析失败
	if article.Node == nil {
		return "", fmt.Errorf("readability extracted empty article")
	}

	// readeck v2 用 RenderText(io.Writer) 输出纯文本，已剔 nav/footer 等噪音
	var buf bytes.Buffer
	if err := article.RenderText(&buf); err != nil {
		return "", fmt.Errorf("render text: %w", err)
	}
	text := strings.TrimSpace(buf.String())
	if text == "" {
		return "", fmt.Errorf("readability extracted empty text")
	}
	return text, nil
}
