// service/web_search_test.go
//
// 用 httptest mock SearXNG 验证 SearchWeb 解析 + 并发 + 错误处理。
// 不依赖外网或真 SearXNG（CI 友好）。
//
// 跑: go test ./service/... -run TestSearchWeb -v

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// 完整流程：mock SearXNG 返 2 条 result + 2 个 mock target 站点 → 验
// SearchWeb 拼装结果 + 抓全文成功。
func TestSearchWeb_HappyPath(t *testing.T) {
	// httptest 127.0.0.1 SSRF bypass —— prod 永远 false，只 test 临时开
	testAllowLoopback = true
	defer func() { testAllowLoopback = false }()
	// mock target 站点 1: 返一段简单 HTML，readability 应能提正文
	target1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><body><article><h1>Article Title One</h1>
			<p>This is the main content of article one with enough text to be considered a real article body by readability heuristics.
			It should extract this paragraph properly without including navigation or footer junk.</p>
			<p>Second paragraph providing additional context.</p></article></body></html>`))
	}))
	defer target1.Close()

	target2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<html><body><main><h1>Second Article</h1>
			<p>Different content for the second article, also long enough to pass readability heuristic thresholds.
			Adding more text to make sure readability picks this up as the main content body.</p></main></body></html>`))
	}))
	defer target2.Close()

	// mock SearXNG: 返 2 个 result 指向上面两个 target
	searxng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("format") != "json" {
			t.Errorf("expected format=json, got %s", r.URL.Query().Get("format"))
		}
		if r.URL.Query().Get("q") != "test query" {
			t.Errorf("expected q='test query', got %s", r.URL.Query().Get("q"))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"query": "test query",
			"number_of_results": 2,
			"results": [
				{"title": "First Result", "url": "` + target1.URL + `", "content": "Snippet one from SearXNG"},
				{"title": "Second Result", "url": "` + target2.URL + `", "content": "Snippet two"}
			]
		}`))
	}))
	defer searxng.Close()

	os.Setenv("SEARXNG_URL", searxng.URL)
	defer os.Unsetenv("SEARXNG_URL")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	results, err := SearchWeb(ctx, WebSearchOptions{
		Query:      "test query",
		MaxResults: 5,
	})
	if err != nil {
		t.Fatalf("SearchWeb failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	// 校验第一条
	if results[0].Title != "First Result" {
		t.Errorf("expected title 'First Result', got %q", results[0].Title)
	}
	if results[0].URL != target1.URL {
		t.Errorf("expected url %s, got %s", target1.URL, results[0].URL)
	}
	if results[0].Snippet != "Snippet one from SearXNG" {
		t.Errorf("expected snippet from SearXNG, got %q", results[0].Snippet)
	}
	// readability 抓的正文应包含 "main content of article one"
	if !strings.Contains(results[0].Content, "main content of article one") {
		t.Errorf("expected readability content to include 'main content of article one', got %q (len=%d)", results[0].Content, len(results[0].Content))
	}
	// 校验第二条
	if !strings.Contains(results[1].Content, "Different content for the second article") {
		t.Errorf("expected readability content second result, got %q", results[1].Content)
	}
}

// SearXNG 返非 200 → SearchWeb 整体返 error。
func TestSearchWeb_SearXNGFails(t *testing.T) {
	searxng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	defer searxng.Close()

	os.Setenv("SEARXNG_URL", searxng.URL)
	defer os.Unsetenv("SEARXNG_URL")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := SearchWeb(ctx, WebSearchOptions{Query: "test"})
	if err == nil {
		t.Fatal("expected error when SearXNG returns 500, got nil")
	}
	if !strings.Contains(err.Error(), "searxng") {
		t.Errorf("expected error to mention searxng, got %v", err)
	}
}

// SEARXNG_URL 未配 → SearchWeb 返带提示的 error，不 panic。
func TestSearchWeb_NoEnv(t *testing.T) {
	os.Unsetenv("SEARXNG_URL")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := SearchWeb(ctx, WebSearchOptions{Query: "test"})
	if err == nil {
		t.Fatal("expected error when SEARXNG_URL not set")
	}
}

// query 为空 → 立即返错。
func TestSearchWeb_EmptyQuery(t *testing.T) {
	os.Setenv("SEARXNG_URL", "http://placeholder")
	defer os.Unsetenv("SEARXNG_URL")
	ctx := context.Background()
	_, err := SearchWeb(ctx, WebSearchOptions{Query: "   "})
	if err == nil {
		t.Fatal("expected error for empty query")
	}
}

// max_results 上限 10 + 默认 5 + 截断。
func TestFilterWebSearchResultsHonorsAllowedAndExcludedDomains(t *testing.T) {
	results := []webSearchSERPItem{
		{Title: "ok", URL: "https://docs.cursor.com/sdk", Content: "a"},
		{Title: "sub", URL: "https://www.cursor.com/blog", Content: "b"},
		{Title: "spam", URL: "https://spam.example/x", Content: "c"},
		{Title: "other", URL: "https://example.org", Content: "d"},
	}
	filtered := filterWebSearchResults(results, []string{"cursor.com"}, []string{"spam.example"})
	if len(filtered) != 2 {
		t.Fatalf("allowed filter = %#v", filtered)
	}
	excluded := filterWebSearchResults(results, nil, []string{"spam.example"})
	if len(excluded) != 3 {
		t.Fatalf("excluded filter = %#v", excluded)
	}
}

func TestSearchWeb_MaxResultsCapping(t *testing.T) {
	searxng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 返 15 条 result 测截断
		w.Header().Set("Content-Type", "application/json")
		var sb strings.Builder
		sb.WriteString(`{"results":[`)
		for i := 0; i < 15; i++ {
			if i > 0 {
				sb.WriteString(",")
			}
			sb.WriteString(`{"title":"R","url":"http://invalid.test/","content":"S"}`)
		}
		sb.WriteString(`]}`)
		w.Write([]byte(sb.String()))
	}))
	defer searxng.Close()

	os.Setenv("SEARXNG_URL", searxng.URL)
	defer os.Unsetenv("SEARXNG_URL")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 跳过 fetch_body 避免 fetch invalid.test 浪费时间
	fb := false
	results, err := SearchWeb(ctx, WebSearchOptions{
		Query:      "test",
		MaxResults: 100, // 应该被 cap 到 10
		FetchBody:  &fb,
	})
	if err != nil {
		t.Fatalf("expected ok, got %v", err)
	}
	if len(results) != 10 {
		t.Errorf("expected 10 results (capped), got %d", len(results))
	}

	// 默认 0 → 应该 5
	results, err = SearchWeb(ctx, WebSearchOptions{
		Query:     "test",
		FetchBody: &fb,
	})
	if err != nil {
		t.Fatalf("expected ok, got %v", err)
	}
	if len(results) != 5 {
		t.Errorf("expected 5 results (default), got %d", len(results))
	}
}

// SSRF guard: assertSafeURL 直接调测 + IP 类别覆盖。Codex review BLOCK fix.
func TestAssertSafeURL_SSRFBlocked(t *testing.T) {
	cases := []struct {
		name    string
		rawURL  string
		wantErr bool
	}{
		{"loopback literal", "http://127.0.0.1/", true},
		{"loopback localhost", "http://localhost/", true},
		{"loopback subdomain", "http://api.localhost/", true},
		{"ipv6 loopback", "http://[::1]/", true},
		{"private 10/8", "http://10.0.0.1/", true},
		{"private 172.16/12", "http://172.16.5.5/", true},
		{"private 192.168", "http://192.168.1.1/", true},
		{"link-local metadata", "http://169.254.169.254/", true},
		{"cgnat 100.64/10", "http://100.64.0.1/", true},
		{"unspecified", "http://0.0.0.0/", true},
		{"unsupported scheme file://", "file:///etc/passwd", true},
		{"unsupported scheme gopher://", "gopher://host/x", true},
		{"empty host", "http:///path", true},
		// 公网 IP/domain 应通过 (这些会真做 DNS, 跳过避免 CI 无网时假阴)
		// {"public github", "https://github.com/", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.rawURL)
			if err != nil && tc.wantErr {
				return // url.Parse 拒了也算 block
			}
			err = assertSafeURL(u)
			gotErr := err != nil
			if gotErr != tc.wantErr {
				t.Errorf("url=%s want_err=%v got_err=%v (%v)", tc.rawURL, tc.wantErr, gotErr, err)
			}
		})
	}
}

// readability 抓 invalid URL 应静默失败，不阻断整体返回。
func TestSearchWeb_PartialFetchFailure(t *testing.T) {
	testAllowLoopback = true
	defer func() { testAllowLoopback = false }()

	// SearXNG mock 返 1 个无效 URL（不通） + 1 个有效 mock 站
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<html><body><article><h1>OK</h1><p>` + strings.Repeat("Valid article body content. ", 30) + `</p></article></body></html>`))
	}))
	defer target.Close()

	searxng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"results":[
			{"title":"Bad URL","url":"http://127.0.0.1:1/","content":"snippet1"},
			{"title":"Good URL","url":"` + target.URL + `","content":"snippet2"}
		]}`))
	}))
	defer searxng.Close()

	os.Setenv("SEARXNG_URL", searxng.URL)
	defer os.Unsetenv("SEARXNG_URL")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	results, err := SearchWeb(ctx, WebSearchOptions{Query: "test"})
	if err != nil {
		t.Fatalf("expected ok despite partial fetch failure, got %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
	// bad URL 的 content 应该是空，但 snippet + title + url 仍在
	if results[0].Content != "" {
		t.Errorf("expected empty content for bad url, got %q", results[0].Content)
	}
	if results[0].Snippet != "snippet1" {
		t.Errorf("expected snippet1, got %q", results[0].Snippet)
	}
	// good URL 应抓到内容
	if !strings.Contains(results[1].Content, "Valid article body content") {
		t.Errorf("expected good URL content extracted, got %q", results[1].Content)
	}
}
