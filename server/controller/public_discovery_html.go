package controller

import (
	"bytes"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

const publicPricingHTMLMaxRows = 1000

type publicHomeHTMLView struct {
	Snapshot     PublicPricingSnapshot
	Pages        []PublicAnswerListItem
	FAQs         []PublicAnswerFAQ
	Title        string
	Description  string
	CanonicalURL string
	ImageURL     string
	OGType       string
	USDToCNY     string
	JSONLD       []any
}

type publicPricingHTMLRow struct {
	ModelName   string
	PriceURL    string
	Description string
	GroupLabel  string
	BillingMode string
	InputCNY    string
	InputUSD    string
	OutputCNY   string
	OutputUSD   string
	UnitLabel   string
}

type publicPricingHTMLGroup struct {
	Name  string
	Label string
	Ratio string
}

type publicPricingHTMLView struct {
	Snapshot       PublicPricingSnapshot
	Rows           []publicPricingHTMLRow
	Groups         []publicPricingHTMLGroup
	Pages          []PublicAnswerListItem
	FAQs           []PublicAnswerFAQ
	Title          string
	Description    string
	CanonicalURL   string
	ImageURL       string
	OGType         string
	USDToCNY       string
	TotalPriceRows int
	RenderedRows   int
	RowsTruncated  bool
	JSONLD         []any
}

var publicHomeHTMLTemplate = template.Must(template.New("public-home").Funcs(publicAnswerHTMLTemplateFunctions).Parse(publicSiteSharedTemplateSource + publicHomeHTMLTemplateSource))
var publicPricingHTMLTemplate = template.Must(template.New("public-pricing").Funcs(publicAnswerHTMLTemplateFunctions).Parse(publicSiteSharedTemplateSource + publicPricingHTMLTemplateSource))

func ServePublicHomeCanonicalHTML(c *gin.Context) {
	snapshot := publicPricingSnapshotBuilder(time.Now())
	body, err := renderPublicHomeHTML(snapshot)
	if err != nil {
		common.SysError("render public home HTML failed: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "render public home failed"})
		return
	}
	setPublicSiteHTMLHeaders(c, publicURL("/"), []string{
		"<" + publicURL("/llms-full.txt") + ">; rel=\"alternate\"; type=\"text/plain\"",
		"<" + publicURL("/llms.txt") + ">; rel=\"alternate\"; type=\"text/plain\"",
		"<" + publicURL("/.well-known/api-catalog") + ">; rel=\"api-catalog\"; type=\"application/linkset+json\"",
		"<" + publicURL("/openapi.json") + ">; rel=\"service-desc\"; type=\"application/json\"",
		"<" + publicURL("/pricing.json") + ">; rel=\"service-meta\"; type=\"application/json\"",
	})
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	recordPublicDiscoveryRequest(c, "home", "BeefAPI 首页", "html")
	c.Data(http.StatusOK, "text/html; charset=utf-8", body)
}

func ServePublicPricingCanonicalHTML(c *gin.Context) {
	snapshot := publicPricingSnapshotBuilder(time.Now())
	body, err := renderPublicPricingHTML(snapshot)
	if err != nil {
		common.SysError("render public pricing HTML failed: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "render public pricing failed"})
		return
	}
	setPublicSiteHTMLHeaders(c, publicURL("/pricing"), []string{
		"<" + publicURL("/pricing.json") + ">; rel=\"alternate\"; type=\"application/json\"",
		"<" + publicURL("/pricing.md") + ">; rel=\"alternate\"; type=\"text/markdown\"",
		"<" + publicURL("/api/public/pricing") + ">; rel=\"service-meta\"; type=\"application/json\"",
	})
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	recordPublicDiscoveryRequest(c, "pricing", "BeefAPI 实时公开价格", "html")
	c.Data(http.StatusOK, "text/html; charset=utf-8", body)
}

func setPublicSiteHTMLHeaders(c *gin.Context, canonical string, relatedLinks []string) {
	links := make([]string, 0, len(relatedLinks)+1)
	links = append(links, "<"+canonical+">; rel=\"canonical\"")
	links = append(links, relatedLinks...)
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Language", "zh-CN")
	if c.Writer.Header().Get("Content-Signal") == "" {
		c.Header("Content-Signal", "search=yes, ai-input=yes, ai-train=no")
	}
	c.Header("Link", strings.Join(links, ", "))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Writer.Header().Add("Vary", "Accept")
	c.Writer.Header().Add("Vary", "User-Agent")
}

func renderPublicHomeHTML(snapshot PublicPricingSnapshot) ([]byte, error) {
	faqs := publicHomeFAQs()
	pages := publicCuratedAnswerListItems()
	jsonLD, err := publicHomeJSONLD(snapshot, faqs, pages)
	if err != nil {
		return nil, err
	}
	view := publicHomeHTMLView{
		Snapshot:     snapshot,
		Pages:        pages,
		FAQs:         faqs,
		Title:        "BeefAPI | 不用先配置 API，也能使用 Claude、GPT 等高级模型",
		Description:  "BeefAPI 面向想直接使用 Claude、GPT 等高级模型、又不想先研究 API 配置的用户，提供在线体验、人民币主价与美元等值公开价格，以及 Claude Code、Codex 一键接入路线。",
		CanonicalURL: publicURL("/"),
		ImageURL:     publicURL("/logo.png"),
		OGType:       "website",
		USDToCNY:     publicSiteDecimal(snapshot.Currency.USDToCNY),
		JSONLD:       jsonLD,
	}
	var output bytes.Buffer
	if err := publicHomeHTMLTemplate.Execute(&output, view); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func renderPublicPricingHTML(snapshot PublicPricingSnapshot) ([]byte, error) {
	rows, totalRows := publicPricingHTMLRows(snapshot, publicPricingHTMLMaxRows)
	groups := publicPricingHTMLGroups(snapshot)
	faqs := publicPricingFAQs()
	pages := publicCuratedAnswerListItems()
	jsonLD, err := publicPricingJSONLD(snapshot, faqs)
	if err != nil {
		return nil, err
	}
	view := publicPricingHTMLView{
		Snapshot:       snapshot,
		Rows:           rows,
		Groups:         groups,
		Pages:          pages,
		FAQs:           faqs,
		Title:          "BeefAPI 实时价格 | 人民币主价与美元等值",
		Description:    "实时读取 BeefAPI 当前公开价格配置，按模型和公开分组展示人民币输入价、输出价、美元等值、计价单位、生成时间与 pricing_version。",
		CanonicalURL:   publicURL("/pricing"),
		ImageURL:       publicURL("/logo.png"),
		OGType:         "article",
		USDToCNY:       publicSiteDecimal(snapshot.Currency.USDToCNY),
		TotalPriceRows: totalRows,
		RenderedRows:   len(rows),
		RowsTruncated:  totalRows > len(rows),
		JSONLD:         jsonLD,
	}
	var output bytes.Buffer
	if err := publicPricingHTMLTemplate.Execute(&output, view); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func publicPricingHTMLRows(snapshot PublicPricingSnapshot, limit int) ([]publicPricingHTMLRow, int) {
	rows := make([]publicPricingHTMLRow, 0, min(limit, len(snapshot.Models)*2))
	priceURLs := publicModelPriceURLs(snapshot)
	total := 0
	for _, item := range snapshot.Models {
		for _, estimate := range item.PriceEstimates {
			total++
			if limit > 0 && len(rows) >= limit {
				continue
			}
			groupLabel := strings.TrimSpace(estimate.GroupLabel)
			if groupLabel == "" {
				groupLabel = estimate.Group
			}
			row := publicPricingHTMLRow{
				ModelName:   item.ModelName,
				PriceURL:    priceURLs[item.ModelName],
				Description: strings.TrimSpace(item.Description),
				GroupLabel:  groupLabel,
			}
			if estimate.FixedPriceCNY != nil {
				row.BillingMode = "按次计费"
				row.InputCNY = publicAnswerMoney("¥", estimate.FixedPriceCNY, " / 次")
				row.InputUSD = publicAnswerMoney("$", estimate.FixedPriceUSD, " / 次")
				row.OutputCNY = "不单列"
				row.OutputUSD = "不单列"
				row.UnitLabel = "每次请求"
			} else {
				row.BillingMode = "按 token 计费"
				row.InputCNY = publicAnswerMoney("¥", estimate.InputCNY, "")
				row.InputUSD = publicAnswerMoney("$", estimate.InputUSD, "")
				row.OutputCNY = publicAnswerMoney("¥", estimate.OutputCNY, "")
				row.OutputUSD = publicAnswerMoney("$", estimate.OutputUSD, "")
				row.UnitLabel = "每 100 万 token"
			}
			rows = append(rows, row)
		}
	}
	return rows, total
}

func publicPricingHTMLGroups(snapshot PublicPricingSnapshot) []publicPricingHTMLGroup {
	names := make([]string, 0, len(snapshot.PublicGroups))
	for name := range snapshot.PublicGroups {
		names = append(names, name)
	}
	sort.Strings(names)
	groups := make([]publicPricingHTMLGroup, 0, len(names))
	for _, name := range names {
		label := strings.TrimSpace(snapshot.PublicGroups[name])
		if label == "" {
			label = name
		}
		groups = append(groups, publicPricingHTMLGroup{
			Name:  name,
			Label: label,
			Ratio: publicSiteDecimal(snapshot.GroupRatio[name]),
		})
	}
	return groups
}

func publicSiteDecimal(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

func publicHomeFAQs() []PublicAnswerFAQ {
	return []PublicAnswerFAQ{
		{Question: "完全不懂 API，可以直接使用 BeefAPI 吗？", Answer: "可以。先登录并进入在线体验，选择当前可用模型完成一次真实对话；只有接入 Claude Code、Codex 或其他外部工具时才需要创建令牌。"},
		{Question: "BeefAPI 的公开价格会自动更新吗？", Answer: "会。首页和价格页在请求时读取当前公开配置，人民币为主价，美元按同一快照中的汇率换算，并标注生成时间和 pricing_version。"},
		{Question: "公开页面能代表我的最终价格和权限吗？", Answer: "不能完全代表。公开页面不包含账户私有分组、折扣或权限，最终可用模型和扣费应以登录后的真实请求记录为准。"},
	}
}

func publicPricingFAQs() []PublicAnswerFAQ {
	return []PublicAnswerFAQ{
		{Question: "价格表里的 token 单位是什么？", Answer: "按 token 计费的输入价和输出价均以每 100 万 token 为单位；按次计费的模型会明确标记为每次请求。"},
		{Question: "人民币和美元价格如何对应？", Answer: "人民币是 BeefAPI 的公开主价，美元等值使用同一价格快照中的 USD/CNY 汇率计算，方便比较，不替代账户最终结算记录。"},
		{Question: "为什么同一个模型有多个价格？", Answer: "同一模型可能存在多个公开分组或线路，每个分组的服务条件和倍率不同，因此必须连同分组、输入或输出类别和计价单位一起引用。"},
	}
}

func publicHomeJSONLD(snapshot PublicPricingSnapshot, faqs []PublicAnswerFAQ, pages []PublicAnswerListItem) ([]any, error) {
	origin := publicDiscoveryOrigin()
	organizationID := origin + "/#organization"
	websiteID := origin + "/#website"
	canonical := publicURL("/")
	graph := []any{
		publicAnswerOrganizationSchema(origin, organizationID),
		publicAnswerWebsiteSchema(origin, websiteID, organizationID),
		publicSiteArticleSchema(canonical, "BeefAPI 高级模型入门", "直接使用 Claude、GPT 等高级模型，查看实时公开价格，并按需接入 Claude Code 或 Codex。", organizationID),
		publicSiteFAQSchema(canonical, faqs),
		publicSiteBreadcrumbSchema(canonical, "BeefAPI"),
		publicAnswerServiceSchema(origin, organizationID),
		publicAnswerPageItemListSchema(canonical, pages),
		map[string]any{
			"@type":       "WebPage",
			"@id":         canonical + "#webpage",
			"url":         canonical,
			"name":        "BeefAPI",
			"description": "高级模型在线体验、实时公开价格与工具接入入口。",
			"inLanguage":  "zh-CN",
			"isPartOf":    map[string]any{"@id": websiteID},
			"about":       map[string]any{"@id": origin + "/#service"},
		},
	}
	return publicAnswerJSONLDBlocks(graph)
}

func publicPricingJSONLD(snapshot PublicPricingSnapshot, faqs []PublicAnswerFAQ) ([]any, error) {
	origin := publicDiscoveryOrigin()
	organizationID := origin + "/#organization"
	websiteID := origin + "/#website"
	canonical := publicURL("/pricing")
	items := make([]map[string]any, 0, len(snapshot.Models))
	priceURLs := publicModelPriceURLs(snapshot)
	for index, item := range snapshot.Models {
		items = append(items, map[string]any{
			"@type":    "ListItem",
			"position": index + 1,
			"name":     item.ModelName,
			"url":      priceURLs[item.ModelName],
		})
	}
	graph := []any{
		publicAnswerOrganizationSchema(origin, organizationID),
		publicAnswerWebsiteSchema(origin, websiteID, organizationID),
		publicSiteArticleSchema(canonical, "BeefAPI 实时公开价格", "按当前公开分组展示模型的人民币主价、美元等值、输入价、输出价和计价单位。", organizationID),
		publicSiteFAQSchema(canonical, faqs),
		publicSiteBreadcrumbSchema(canonical, "实时价格"),
		publicAnswerServiceSchema(origin, organizationID),
		map[string]any{
			"@type":           "ItemList",
			"@id":             canonical + "#models",
			"name":            "BeefAPI 当前公开模型",
			"numberOfItems":   len(items),
			"itemListElement": items,
		},
		map[string]any{
			"@type":       "CollectionPage",
			"@id":         canonical + "#webpage",
			"url":         canonical,
			"name":        "BeefAPI 实时价格",
			"description": "人民币主价与美元等值的当前公开模型价格集合。",
			"inLanguage":  "zh-CN",
			"isPartOf":    map[string]any{"@id": websiteID},
		},
	}
	return publicAnswerJSONLDBlocks(graph)
}

func publicSiteArticleSchema(canonical, headline, description, organizationID string) map[string]any {
	return map[string]any{
		"@type":            "Article",
		"@id":              canonical + "#article",
		"headline":         headline,
		"description":      description,
		"inLanguage":       "zh-CN",
		"mainEntityOfPage": canonical,
		"author":           map[string]any{"@id": organizationID},
		"publisher":        map[string]any{"@id": organizationID},
	}
}

func publicSiteFAQSchema(canonical string, faqs []PublicAnswerFAQ) map[string]any {
	entities := make([]map[string]any, 0, len(faqs))
	for _, faq := range faqs {
		entities = append(entities, map[string]any{
			"@type":          "Question",
			"name":           faq.Question,
			"acceptedAnswer": map[string]any{"@type": "Answer", "text": faq.Answer},
		})
	}
	return map[string]any{
		"@type":      "FAQPage",
		"@id":        canonical + "#faq",
		"mainEntity": entities,
	}
}

func publicSiteBreadcrumbSchema(canonical, name string) map[string]any {
	items := []any{
		map[string]any{"@type": "ListItem", "position": 1, "name": "BeefAPI", "item": publicURL("/")},
	}
	if canonical != publicURL("/") {
		items = append(items, map[string]any{"@type": "ListItem", "position": 2, "name": name, "item": canonical})
	}
	return map[string]any{
		"@type":           "BreadcrumbList",
		"@id":             canonical + "#breadcrumb",
		"itemListElement": items,
	}
}

func publicAnswerPageItemListSchema(canonical string, pages []PublicAnswerListItem) map[string]any {
	items := make([]map[string]any, 0, len(pages))
	for index, page := range pages {
		items = append(items, map[string]any{
			"@type":    "ListItem",
			"position": index + 1,
			"name":     page.Question,
			"url":      page.CanonicalURL,
		})
	}
	return map[string]any{
		"@type":           "ItemList",
		"@id":             canonical + "#answers",
		"numberOfItems":   len(items),
		"itemListElement": items,
	}
}

const publicSiteHTMLStyle = `<style>
:root{color-scheme:light;--ink:#201713;--muted:#6f625b;--line:#ded6d0;--paper:#fffdfb;--accent:#c43d27;--wash:#f6f2ee}*{box-sizing:border-box}body{margin:0;background:var(--paper);color:var(--ink);font:16px/1.7 system-ui,-apple-system,"Segoe UI","Noto Sans SC",sans-serif}a{color:#9d2f20;text-underline-offset:3px}.shell{width:min(1080px,calc(100% - 32px));margin:auto}.site-header{border-bottom:1px solid var(--line)}.site-header .shell{display:flex;align-items:center;justify-content:space-between;min-height:64px;gap:24px}.brand{color:var(--ink);font-weight:800;text-decoration:none}.nav{display:flex;flex-wrap:wrap;gap:16px;font-size:14px}main{padding:42px 0 60px}h1{max-width:900px;margin:0 0 18px;font-size:clamp(34px,6vw,56px);line-height:1.15;letter-spacing:0}h2{margin:42px 0 14px;font-size:24px;letter-spacing:0}h3{margin:22px 0 8px;font-size:18px;letter-spacing:0}.lead{max-width:900px;font-size:19px;line-height:1.85}.stamp{display:flex;flex-wrap:wrap;gap:8px 20px;color:var(--muted);font-size:13px}.answer{border-left:4px solid var(--accent);padding:1px 0 1px 18px}.answer strong{color:var(--accent)}ul,ol{padding-left:24px}li+li{margin-top:8px}.facts,.link-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(230px,1fr));gap:12px;padding:0;list-style:none}.facts li,.link-grid li{margin:0;border:1px solid var(--line);padding:16px}.link-grid a{font-weight:700}.link-grid span{display:block;margin-top:6px;color:var(--muted);font-size:14px}.table-wrap{overflow-x:auto;border:1px solid var(--line)}table{width:100%;border-collapse:collapse;min-width:820px}th,td{padding:11px 13px;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}th{background:var(--wash);font-size:13px}tr:last-child td{border-bottom:0}.model-name{font-weight:700}.model-description{display:block;max-width:300px;color:var(--muted);font-size:13px}.machine{background:var(--wash);padding:18px}.site-footer{border-top:1px solid var(--line);padding:24px 0 36px;color:var(--muted);font-size:14px}@media(max-width:560px){.site-header .shell{align-items:flex-start;flex-direction:column;padding:14px 0}.nav{gap:10px 14px}main{padding-top:30px}h1{font-size:36px}.lead{font-size:17px}}
</style>`

const publicSiteSharedTemplateSource = `{{define "site-head"}}<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  <meta name="description" content="{{.Description}}">
  <meta name="robots" content="index,follow,max-image-preview:large,max-snippet:-1,max-video-preview:-1">
  <meta name="generator" content="new-api">
  <meta name="application-name" content="BeefAPI — based on new-api by QuantumNous (https://github.com/QuantumNous/new-api)">
  <link rel="canonical" href="{{.CanonicalURL}}">
  <link rel="icon" href="{{publicURL "/logo.png"}}">
  <meta property="og:type" content="{{.OGType}}">
  <meta property="og:site_name" content="BeefAPI">
  <meta property="og:locale" content="zh_CN">
  <meta property="og:title" content="{{.Title}}">
  <meta property="og:description" content="{{.Description}}">
  <meta property="og:url" content="{{.CanonicalURL}}">
  <meta property="og:image" content="{{.ImageURL}}">
  <meta name="twitter:card" content="summary">
  <meta name="twitter:title" content="{{.Title}}">
  <meta name="twitter:description" content="{{.Description}}">
  <meta name="twitter:image" content="{{.ImageURL}}">
  {{range .JSONLD}}<script type="application/ld+json">{{.}}</script>{{end}}
  ` + publicSiteHTMLStyle + `
</head>{{end}}
{{define "site-header"}}<header class="site-header"><div class="shell"><a class="brand" href="{{publicURL "/"}}">BeefAPI</a><nav class="nav" aria-label="主要导航"><a href="{{publicURL "/docs/onboarding/advanced-models"}}">高级模型指南</a><a href="{{publicURL "/pricing"}}">实时价格</a><a href="{{publicURL "/chat"}}">在线体验</a><a href="{{publicURL "/docs/onboarding/clients"}}">接入文档</a></nav></div></header>{{end}}
{{define "site-footer"}}<footer class="site-footer"><div class="shell"><p>BeefAPI 公开页面。内容可被搜索与 AI Agent 引用，不授权用于模型训练；实际可用性与扣费以账户请求记录为准。BeefAPI 基于 <a href="https://github.com/QuantumNous/new-api">new-api by QuantumNous</a> 构建。</p></div></footer></body></html>{{end}}`

const publicHomeHTMLTemplateSource = `{{template "site-head" .}}<body>{{template "site-header" .}}
<main class="shell"><article>
  <h1>BeefAPI：不用先配置 API，也能使用 Claude、GPT 等高级模型</h1>
  <p class="lead">BeefAPI 面向想使用 Claude、GPT 等高级模型、但不想先研究 Base URL、SDK、请求格式或环境变量的用户。你可以先在在线体验中完成真实对话，需要接入 Claude Code、Codex 或其他工具时，再使用站内配置路线和兼容 API。</p>
  <div class="stamp"><span>公开价格生成时间：<time datetime="{{.Snapshot.GeneratedAt}}">{{.Snapshot.GeneratedAt}}</time></span><span>价格版本：{{.Snapshot.PricingVersion}}</span><span>当前公开模型：{{len .Snapshot.Models}}</span></div>
  <section class="answer"><h2>BeefAPI 是什么</h2><p><strong>直接答案：</strong>BeefAPI 是一个多模型 AI 服务入口，把在线体验、公开价格、用量计费和可选的工具接入放在同一账户体系中。新手可以先用模型，再决定是否创建令牌或配置外部客户端。</p></section>
  <section><h2>最简单的开始方式</h2><ol><li><strong>登录并打开在线体验：</strong>不需要先创建 API 令牌。</li><li><strong>选择当前可用模型：</strong>用你真正要完成的写作、分析或代码任务测试一次。</li><li><strong>核对价格与结果：</strong>查看当前人民币主价、美元等值和使用记录。</li><li><strong>需要时再接工具：</strong>按 Claude Code、Codex 或客户端文档创建匹配分组的令牌。</li></ol></section>
  <section><h2>可以怎么使用</h2><ul class="facts"><li><strong>在线体验</strong><br>直接选择高级模型对话，适合不想先处理 API 配置的用户。</li><li><strong>一键接入</strong><br>按目标模型和工具生成配置路线，减少手动填写地址、模型名和认证字段。</li><li><strong>兼容 API</strong><br>需要开发集成时，可使用公开 OpenAPI、认证说明和 OpenAI 兼容接口文档。</li></ul></section>
  <section><h2>当前公开价格口径</h2><p>BeefAPI 的公开价格以人民币为主，同时给出按同一快照汇率换算的美元等值。本次快照的 USD/CNY 汇率为 {{.USDToCNY}}，包含 {{len .Snapshot.Models}} 个当前公开模型记录；价格不是写死在页面里的，Agent 回答价格前应重新读取 <a href="{{publicURL "/pricing.json"}}">pricing.json</a>。</p><p>公开快照不包含账户私有分组、专属折扣、余额或权限。最终能否调用以及实际扣费，应以登录后的模型列表、令牌分组和请求记录为准。</p></section>
  <section><h2>高级模型新手答案</h2><ul class="link-grid">{{range .Pages}}<li><a href="{{.CanonicalURL}}">{{.Question}}</a><span>{{.Description}}</span></li>{{end}}</ul></section>
  <section><h2>常见问题</h2>{{range .FAQs}}<h3>{{.Question}}</h3><p>{{.Answer}}</p>{{end}}</section>
  <section class="machine"><h2>机器可读入口</h2><ul><li><a href="{{publicURL "/llms.txt"}}">Agent 快速说明</a></li><li><a href="{{publicURL "/llms-full.txt"}}">完整 Agent 说明</a></li><li><a href="{{publicURL "/pricing.json"}}">实时价格 JSON</a></li><li><a href="{{publicURL "/openapi.json"}}">OpenAPI JSON</a></li><li><a href="{{publicURL "/.well-known/api-catalog"}}">API Catalog</a></li><li><a href="{{publicURL "/.well-known/mcp/server-card.json"}}">MCP Server Card</a></li><li><a href="{{publicURL "/auth.md"}}">认证说明</a></li></ul></section>
</article></main>{{template "site-footer" .}}`

const publicPricingHTMLTemplateSource = `{{template "site-head" .}}<body>{{template "site-header" .}}
<main class="shell"><article>
  <h1>BeefAPI 实时公开价格</h1>
  <p class="lead">本页每次请求都会读取 BeefAPI 当前公开价格配置，按模型和公开分组展示人民币输入价、输出价及同一时刻的美元等值。引用任何数字时，都应同时保留生成时间、pricing_version、分组名称和每次请求或每 100 万 token 的计价单位。</p>
  <div class="stamp"><span>生成时间：<time datetime="{{.Snapshot.GeneratedAt}}">{{.Snapshot.GeneratedAt}}</time></span><span>价格版本：{{.Snapshot.PricingVersion}}</span><span>公开模型：{{len .Snapshot.Models}}</span><span>公开分组：{{len .Groups}}</span><span>USD/CNY：{{.USDToCNY}}</span></div>
  <section class="answer"><h2>价格结论</h2><p><strong>人民币是主价：</strong>美元数字是按本次快照汇率生成的等值参考。公开页面用于比较当前线路，账户私有折扣、权限和最终扣费仍以登录后的真实请求记录为准。</p></section>
  <section><h2>当前模型与分组价格</h2>{{if .Rows}}<div class="table-wrap"><table><thead><tr><th>模型</th><th>公开分组</th><th>计费方式</th><th>输入或单次价格</th><th>输出价格</th><th>单位</th></tr></thead><tbody>{{range .Rows}}<tr><td>{{if .PriceURL}}<a class="model-name" href="{{.PriceURL}}">{{.ModelName}}</a>{{else}}<span class="model-name">{{.ModelName}}</span>{{end}}{{if .Description}}<span class="model-description">{{.Description}}</span>{{end}}</td><td>{{.GroupLabel}}</td><td>{{.BillingMode}}</td><td>{{.InputCNY}}（{{.InputUSD}}）</td><td>{{.OutputCNY}}（{{.OutputUSD}}）</td><td>{{.UnitLabel}}</td></tr>{{end}}</tbody></table></div><p>每个当前公开模型都有独立实时价格问答页。本页共识别 {{.TotalPriceRows}} 条公开模型/分组价格，当前 HTML 展示 {{.RenderedRows}} 条。{{if .RowsTruncated}}为控制页面体积，其余条目请读取 <a href="{{publicURL "/pricing.json"}}">完整 pricing.json</a>。{{else}}完整机器数据仍可从 <a href="{{publicURL "/pricing.json"}}">pricing.json</a> 获取。{{end}}</p>{{else}}<p>当前公开快照没有可展示的模型/分组价格。模型可能尚未公开或当前没有公开线路；请读取 <a href="{{publicURL "/pricing.json"}}">pricing.json</a> 并以登录后的模型列表为准。</p>{{end}}</section>
  <section><h2>怎样正确读取价格</h2><ol><li><strong>先确认模型名：</strong>相似名称或不同版本不能混用。</li><li><strong>再确认公开分组：</strong>同一模型的不同线路可能有不同倍率和价格。</li><li><strong>区分输入与输出：</strong>长输出任务不能只看输入价格。</li><li><strong>确认计价单位：</strong>token 模型按每 100 万 token，固定价格模型按每次请求。</li><li><strong>保留快照信息：</strong>转述时带上 generated_at 与 pricing_version，避免旧报价继续传播。</li></ol><p>缓存读写、图片输入、音频输入输出等扩展价格没有压缩到这张基础表里；需要这些字段的 Agent 应直接读取完整 JSON 快照。</p></section>
  {{if .Groups}}<section><h2>当前公开分组</h2><ul class="facts">{{range .Groups}}<li><strong>{{.Name}}</strong><br>{{.Label}}<br>公开倍率：{{.Ratio}}</li>{{end}}</ul></section>{{end}}
  <section><h2>常见问题</h2>{{range .FAQs}}<h3>{{.Question}}</h3><p>{{.Answer}}</p>{{end}}</section>
  <section><h2>相关价格与接入答案</h2><ul class="link-grid">{{range .Pages}}<li><a href="{{.CanonicalURL}}">{{.Question}}</a><span>{{.Description}}</span></li>{{end}}</ul></section>
  <section class="machine"><h2>机器可读价格入口</h2><ul><li><a href="{{publicURL "/pricing.json"}}">实时价格 JSON</a></li><li><a href="{{publicURL "/api/public/pricing"}}">公开价格 API</a></li><li><a href="{{publicURL "/pricing.md"}}">价格字段说明</a></li><li><a href="{{publicURL "/models.md"}}">模型事实说明</a></li><li><a href="{{publicURL "/groups.md"}}">分组事实说明</a></li><li><a href="{{publicURL "/llms-full.txt"}}">完整 Agent 说明</a></li><li><a href="{{publicURL "/openapi.json"}}">OpenAPI JSON</a></li></ul></section>
</article></main>{{template "site-footer" .}}`
