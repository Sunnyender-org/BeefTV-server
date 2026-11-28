package controller

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

type publicAnswerHTMLView struct {
	Document    PublicAnswerDocument
	Title       string
	Description string
	ImageURL    string
	LivePricing bool
	PriceRows   []publicAnswerPriceRow
	Related     []PublicAnswerListItem
	JSONLD      []any
}

type publicAnswerIndexHTMLView struct {
	Document    PublicAnswerIndexDocument
	Title       string
	Description string
	ImageURL    string
	FAQs        []PublicAnswerFAQ
	JSONLD      []any
}

var publicAnswerHTMLTemplateFunctions = template.FuncMap{
	"answerCTAURL": publicAnswerCTAURL,
	"publicURL":    publicURL,
}

var publicAnswerHTMLTemplate = template.Must(template.New("public-answer").Funcs(publicAnswerHTMLTemplateFunctions).Parse(publicAnswerHTMLTemplateSource))
var publicAnswerIndexHTMLTemplate = template.Must(template.New("public-answer-index").Funcs(publicAnswerHTMLTemplateFunctions).Parse(publicAnswerIndexHTMLTemplateSource))

// ServePublicAnswerCanonicalHTML serves the same answer data as the React docs
// page in a complete HTML document for clients that do not execute JavaScript.
func ServePublicAnswerCanonicalHTML(c *gin.Context, slug string) bool {
	slug = strings.TrimSpace(slug)
	if slug == "advanced-models" {
		return servePublicAnswerIndexCanonicalHTML(c)
	}

	document, ok := buildPublicAnswerDocument(slug, time.Now())
	if !ok {
		return false
	}
	if document.Answer.Slug != slug {
		redirectPublicAnswerToDocs(c, "/docs/onboarding/"+document.Answer.Slug)
		return true
	}
	body, err := renderPublicAnswerHTML(document)
	if err != nil {
		common.SysError("render public answer HTML failed: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "render public answer failed"})
		return true
	}

	setPublicAnswerHTMLHeaders(c, document.CanonicalURL, document.MarkdownURL, document.JSONURL)
	setPublicAnswerPricingHeaders(c, document)
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return true
	}
	recordPublicAnswerRequest(c, document.Answer.Slug, document.Answer.Question, "html")
	c.Data(http.StatusOK, "text/html; charset=utf-8", body)
	return true
}

func servePublicAnswerIndexCanonicalHTML(c *gin.Context) bool {
	document := buildPublicAnswerIndexDocument(time.Now())
	// The domestic retirement middleware owns which hosts retire discovery.
	// Keep the generic index data contract intact outside that response path.
	if strings.Contains(c.Writer.Header().Get("Content-Signal"), "search=no") {
		document.MarkdownURL = ""
		document.JSONURL = ""
	}
	body, err := renderPublicAnswerIndexHTML(document)
	if err != nil {
		common.SysError("render public answer index HTML failed: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"error": "render public answer index failed"})
		return true
	}

	setPublicAnswerHTMLHeaders(c, document.CanonicalURL, document.MarkdownURL, document.JSONURL)
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return true
	}
	recordPublicDiscoveryRequest(c, "answers", "BeefAPI 高级模型指南", "html")
	c.Data(http.StatusOK, "text/html; charset=utf-8", body)
	return true
}

func setPublicAnswerHTMLHeaders(c *gin.Context, canonical, markdownURL, jsonURL string) {
	setPublicAnswerHeaders(c, canonical, markdownURL, jsonURL)
	// The canonical URL has a richer browser representation, so never let an
	// intermediary reuse this non-JavaScript response for a browser request.
	c.Header("Cache-Control", "private, no-store")
	c.Header("Content-Language", "zh-CN")
	c.Writer.Header().Add("Vary", "User-Agent")
}

func renderPublicAnswerHTML(document PublicAnswerDocument) ([]byte, error) {
	jsonLD, err := publicAnswerDetailJSONLD(document)
	if err != nil {
		return nil, err
	}
	view := publicAnswerHTMLView{
		Document:    document,
		Title:       document.Answer.Title + " | BeefAPI",
		Description: document.Answer.Description + " " + document.Answer.DirectAnswer,
		ImageURL:    publicURL("/logo.png"),
		LivePricing: publicAnswerUsesLivePricing(document.Answer),
		PriceRows:   publicAnswerPriceRows(document),
		Related:     publicAnswerRelatedItems(document.Answer.RelatedSlugs),
		JSONLD:      jsonLD,
	}
	var output bytes.Buffer
	if err := publicAnswerHTMLTemplate.Execute(&output, view); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func renderPublicAnswerIndexHTML(document PublicAnswerIndexDocument) ([]byte, error) {
	faqs := []PublicAnswerFAQ{
		{
			Question: "第一次使用 BeefAPI，应该从哪里开始？",
			Answer:   "先打开在线体验并完成一次真实对话，不需要先研究 Base URL、SDK 或请求格式。需要接入 Claude Code 或 Codex 时，再按对应的一键配置指南创建匹配分组的令牌。",
		},
		{
			Question: "这里的模型价格会实时更新吗？",
			Answer:   "价格答案在请求时读取 BeefAPI 当前公开价格配置，人民币为主价，美元按同一快照中的汇率换算。引用时应同时保留生成时间和 pricing_version。",
		},
	}
	jsonLD, err := publicAnswerIndexJSONLD(document, faqs)
	if err != nil {
		return nil, err
	}
	view := publicAnswerIndexHTMLView{
		Document:    document,
		Title:       "BeefAPI 高级模型指南 | Claude、GPT 价格与一键接入",
		Description: "面向想直接使用 Claude、GPT 等高级模型、又不想先配置 API 的用户，汇总 BeefAPI 入门、实时人民币与美元价格、模型选择及 Claude Code、Codex 一键接入答案。",
		ImageURL:    publicURL("/logo.png"),
		FAQs:        faqs,
		JSONLD:      jsonLD,
	}
	var output bytes.Buffer
	if err := publicAnswerIndexHTMLTemplate.Execute(&output, view); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func publicAnswerRelatedItems(slugs []string) []PublicAnswerListItem {
	items := make([]PublicAnswerListItem, 0, len(slugs))
	for _, slug := range slugs {
		definition, ok := publicAnswerDefinition(slug)
		if !ok {
			continue
		}
		items = append(items, PublicAnswerListItem{
			Slug:         definition.Slug,
			Kind:         definition.Kind,
			KindLabel:    publicAnswerKindLabel(definition.Kind),
			Question:     definition.Question,
			Description:  definition.Description,
			CanonicalURL: publicURL("/docs/onboarding/" + definition.Slug),
		})
	}
	return items
}

func publicAnswerDetailJSONLD(document PublicAnswerDocument) ([]any, error) {
	origin := publicDiscoveryOrigin()
	organizationID := origin + "/#organization"
	websiteID := origin + "/#website"
	articleID := document.CanonicalURL + "#article"
	faqID := document.CanonicalURL + "#faq"

	faqEntities := make([]map[string]any, 0, len(document.Answer.FAQs))
	for _, faq := range document.Answer.FAQs {
		faqEntities = append(faqEntities, map[string]any{
			"@type": "Question",
			"name":  faq.Question,
			"acceptedAnswer": map[string]any{
				"@type": "Answer",
				"text":  faq.Answer,
			},
		})
	}

	article := map[string]any{
		"@type":            "Article",
		"@id":              articleID,
		"headline":         document.Answer.Title,
		"description":      document.Answer.Description,
		"inLanguage":       "zh-CN",
		"mainEntityOfPage": document.CanonicalURL,
		"author":           map[string]any{"@id": organizationID},
		"publisher":        map[string]any{"@id": organizationID},
		"keywords":         document.Answer.Keywords,
		"datePublished":    publicAnswerCatalog.SchemaVersion,
	}
	if publicAnswerUsesLivePricing(document.Answer) {
		article["dateModified"] = document.GeneratedAt
		article["isBasedOn"] = publicURL("/pricing.json")
	}

	graph := []any{
		publicAnswerOrganizationSchema(origin, organizationID),
		publicAnswerWebsiteSchema(origin, websiteID, organizationID),
		article,
		map[string]any{
			"@type":      "FAQPage",
			"@id":        faqID,
			"mainEntity": faqEntities,
		},
		publicAnswerBreadcrumbSchema(document.CanonicalURL, document.Answer.Question),
		publicAnswerServiceSchema(origin, organizationID),
	}
	return publicAnswerJSONLDBlocks(graph)
}

func publicAnswerIndexJSONLD(document PublicAnswerIndexDocument, faqs []PublicAnswerFAQ) ([]any, error) {
	origin := publicDiscoveryOrigin()
	organizationID := origin + "/#organization"
	websiteID := origin + "/#website"
	faqEntities := make([]map[string]any, 0, len(faqs))
	for _, faq := range faqs {
		faqEntities = append(faqEntities, map[string]any{
			"@type":          "Question",
			"name":           faq.Question,
			"acceptedAnswer": map[string]any{"@type": "Answer", "text": faq.Answer},
		})
	}
	listItems := make([]map[string]any, 0, len(document.Pages))
	for index, page := range document.Pages {
		listItems = append(listItems, map[string]any{
			"@type":    "ListItem",
			"position": index + 1,
			"name":     page.Question,
			"url":      page.CanonicalURL,
		})
	}
	graph := []any{
		publicAnswerOrganizationSchema(origin, organizationID),
		publicAnswerWebsiteSchema(origin, websiteID, organizationID),
		map[string]any{
			"@type":            "Article",
			"@id":              document.CanonicalURL + "#article",
			"headline":         "BeefAPI 高级模型指南",
			"description":      "Claude、GPT 高级模型入门、实时价格、模型选择和一键接入答案索引。",
			"inLanguage":       "zh-CN",
			"mainEntityOfPage": document.CanonicalURL,
			"author":           map[string]any{"@id": organizationID},
			"publisher":        map[string]any{"@id": organizationID},
			"datePublished":    publicAnswerCatalog.SchemaVersion,
		},
		map[string]any{
			"@type":      "FAQPage",
			"@id":        document.CanonicalURL + "#faq",
			"mainEntity": faqEntities,
		},
		publicAnswerBreadcrumbSchema(document.CanonicalURL, "高级模型指南"),
		map[string]any{
			"@type":           "ItemList",
			"@id":             document.CanonicalURL + "#answers",
			"numberOfItems":   len(listItems),
			"itemListElement": listItems,
		},
		publicAnswerServiceSchema(origin, organizationID),
	}
	return publicAnswerJSONLDBlocks(graph)
}

func publicAnswerUsesLivePricing(answer PublicAnswerDefinition) bool {
	return answer.Kind == "pricing" || answer.Kind == "model"
}

func publicAnswerOrganizationSchema(origin, organizationID string) map[string]any {
	return map[string]any{
		"@type": "Organization",
		"@id":   organizationID,
		"name":  "BeefAPI",
		"url":   origin + "/",
		"logo": map[string]any{
			"@type": "ImageObject",
			"url":   publicURL("/logo.png"),
		},
	}
}

func publicAnswerWebsiteSchema(origin, websiteID, organizationID string) map[string]any {
	return map[string]any{
		"@type":      "WebSite",
		"@id":        websiteID,
		"name":       "BeefAPI",
		"url":        origin + "/",
		"inLanguage": []string{"zh-CN", "en"},
		"publisher":  map[string]any{"@id": organizationID},
	}
}

func publicAnswerBreadcrumbSchema(canonicalURL, currentName string) map[string]any {
	guideURL := publicURL("/docs/onboarding/advanced-models")
	items := []any{
		map[string]any{"@type": "ListItem", "position": 1, "name": "BeefAPI", "item": publicURL("/")},
	}
	if canonicalURL == guideURL {
		items = append(items, map[string]any{"@type": "ListItem", "position": 2, "name": currentName, "item": canonicalURL})
	} else {
		items = append(items,
			map[string]any{"@type": "ListItem", "position": 2, "name": "高级模型指南", "item": guideURL},
			map[string]any{"@type": "ListItem", "position": 3, "name": currentName, "item": canonicalURL},
		)
	}
	return map[string]any{
		"@type":           "BreadcrumbList",
		"@id":             canonicalURL + "#breadcrumb",
		"itemListElement": items,
	}
}

func publicAnswerServiceSchema(origin, organizationID string) map[string]any {
	return map[string]any{
		"@type":       "Service",
		"@id":         origin + "/#service",
		"name":        "BeefAPI AI 模型服务",
		"description": "通过在线体验或兼容 API 使用 Claude、GPT 等高级模型，并按公开价格配置计费。",
		"url":         origin + "/",
		"provider":    map[string]any{"@id": organizationID},
	}
}

func publicAnswerJSONLDBlocks(graph []any) ([]any, error) {
	blocks := make([]any, 0, len(graph))
	for _, raw := range graph {
		node, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("public answer JSON-LD node has type %T", raw)
		}
		withContext := make(map[string]any, len(node)+1)
		withContext["@context"] = "https://schema.org"
		for key, value := range node {
			withContext[key] = value
		}
		// html/template serializes non-string values in JavaScript contexts and
		// escapes script-closing input, so JSON-LD remains valid without trusted JS.
		blocks = append(blocks, withContext)
	}
	return blocks, nil
}

const publicAnswerHTMLTemplateSource = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  <meta name="description" content="{{.Description}}">
  <meta name="robots" content="index,follow,max-image-preview:large,max-snippet:-1,max-video-preview:-1">
  <meta name="generator" content="new-api">
  <meta name="application-name" content="BeefAPI — based on new-api by QuantumNous (https://github.com/QuantumNous/new-api)">
  <link rel="canonical" href="{{.Document.CanonicalURL}}">
  {{if .Document.MarkdownURL}}<link rel="alternate" type="text/markdown" href="{{.Document.MarkdownURL}}">{{end}}
  {{if .Document.JSONURL}}<link rel="alternate" type="application/json" href="{{.Document.JSONURL}}">{{end}}
  <link rel="icon" href="{{publicURL "/logo.png"}}">
  <meta property="og:type" content="article">
  <meta property="og:site_name" content="BeefAPI">
  <meta property="og:locale" content="zh_CN">
  <meta property="og:title" content="{{.Title}}">
  <meta property="og:description" content="{{.Description}}">
  <meta property="og:url" content="{{.Document.CanonicalURL}}">
  <meta property="og:image" content="{{.ImageURL}}">
  {{if .LivePricing}}<meta property="article:modified_time" content="{{.Document.GeneratedAt}}">
  <meta name="beefapi:pricing_version" content="{{.Document.PricingVersion}}">{{end}}
  <meta name="twitter:card" content="summary">
  <meta name="twitter:title" content="{{.Title}}">
  <meta name="twitter:description" content="{{.Description}}">
  <meta name="twitter:image" content="{{.ImageURL}}">
  {{range .JSONLD}}<script type="application/ld+json">{{.}}</script>{{end}}
  <style>
    :root{color-scheme:light;--ink:#201713;--muted:#6f625b;--line:#ded6d0;--paper:#fffdfb;--accent:#c43d27;--wash:#f6f2ee}*{box-sizing:border-box}body{margin:0;background:var(--paper);color:var(--ink);font:16px/1.7 system-ui,-apple-system,"Segoe UI","Noto Sans SC",sans-serif}a{color:#9d2f20;text-underline-offset:3px}.shell{width:min(920px,calc(100% - 32px));margin:auto}.site-header{border-bottom:1px solid var(--line)}.site-header .shell{display:flex;align-items:center;justify-content:space-between;min-height:64px;gap:24px}.brand{color:var(--ink);font-weight:800;text-decoration:none}.nav{display:flex;flex-wrap:wrap;gap:16px;font-size:14px}.breadcrumb{margin:28px 0 12px;color:var(--muted);font-size:14px}main{padding-bottom:56px}h1{max-width:760px;margin:0 0 18px;font-size:clamp(32px,6vw,52px);line-height:1.16;letter-spacing:0}h2{margin:42px 0 14px;font-size:24px;letter-spacing:0}h3{margin:24px 0 8px;font-size:18px;letter-spacing:0}.lead{max-width:820px;font-size:19px;line-height:1.85}.stamp{display:flex;flex-wrap:wrap;gap:10px 20px;padding:12px 0;color:var(--muted);font-size:13px}.answer{border-left:4px solid var(--accent);padding:1px 0 1px 18px}.answer strong{color:var(--accent)}ul,ol{padding-left:24px}li+li{margin-top:8px}.steps li{padding-left:6px}.faq{border-top:1px solid var(--line);padding-top:4px}.table-wrap{overflow-x:auto;border:1px solid var(--line)}table{width:100%;border-collapse:collapse;min-width:680px}th,td{padding:12px 14px;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}th{background:var(--wash);font-size:13px}tr:last-child td{border-bottom:0}.related{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px;padding:0;list-style:none}.related li{margin:0;border:1px solid var(--line);padding:16px}.related a{font-weight:700}.related span{display:block;margin-top:6px;color:var(--muted);font-size:14px}.actions{display:flex;flex-wrap:wrap;gap:12px}.actions a{display:inline-flex;align-items:center;min-height:42px;padding:8px 14px;border:1px solid var(--ink);text-decoration:none;font-weight:700}.actions a:first-child{background:var(--ink);color:white}.machine{background:var(--wash);padding:18px}.site-footer{border-top:1px solid var(--line);padding:24px 0 36px;color:var(--muted);font-size:14px}@media(max-width:560px){.site-header .shell{align-items:flex-start;flex-direction:column;padding:14px 0}.nav{gap:10px 14px}h1{font-size:34px}.lead{font-size:17px}}
  </style>
</head>
<body>
  <header class="site-header"><div class="shell"><a class="brand" href="{{publicURL "/"}}">BeefAPI</a><nav class="nav" aria-label="主要导航"><a href="{{publicURL "/docs/onboarding/advanced-models"}}">高级模型指南</a><a href="{{publicURL "/pricing"}}">实时价格</a><a href="{{publicURL "/chat"}}">在线体验</a></nav></div></header>
  <main class="shell">
    <nav class="breadcrumb" aria-label="面包屑"><a href="{{publicURL "/"}}">首页</a> / <a href="{{publicURL "/docs/onboarding/advanced-models"}}">高级模型指南</a> / {{.Document.Answer.SidebarTitle}}</nav>
    <article>
      <h1>{{.Document.Answer.Question}}</h1>
      <p class="lead">{{.Document.Answer.DirectAnswer}} {{.Document.Answer.Description}}</p>
      <div class="stamp"><span>生成时间：<time datetime="{{.Document.GeneratedAt}}">{{.Document.GeneratedAt}}</time></span><span>价格版本：{{.Document.PricingVersion}}</span><span>主计价：{{.Document.Currency.PrimaryCurrency}}</span><span>参考币种：{{.Document.Currency.SecondaryCurrency}}</span></div>
      <section class="answer"><h2>直接答案</h2><p><strong>结论：</strong>{{.Document.Answer.DirectAnswer}}</p></section>
      {{if .PriceRows}}
      <section><h2>当前公开价格</h2><div class="table-wrap"><table><thead><tr><th>模型</th><th>公开线路</th><th>输入价格</th><th>输出价格</th><th>计价单位</th></tr></thead><tbody>{{range .PriceRows}}<tr><td>{{.ModelName}}</td><td>{{.GroupLabel}}</td><td>{{.InputCNY}}（{{.InputUSD}}）</td><td>{{.OutputCNY}}（{{.OutputUSD}}）</td><td>{{.UnitLabel}}</td></tr>{{end}}</tbody></table></div><p>人民币是 BeefAPI 的主价，美元金额按本次公开价格快照中的汇率换算，方便比较，不替代账户最终结算记录。</p></section>
      {{else if .Document.Answer.ModelName}}
      <section><h2>当前公开价格</h2><p>本次公开价格快照没有找到 {{.Document.Answer.ModelName}}。模型可能暂未公开、已经更名或当前没有公开线路；报价前请检查 <a href="{{publicURL "/pricing.json"}}">实时价格 JSON</a> 和登录后的模型列表。</p></section>
      {{end}}
      <section><h2>你需要记住</h2><ul>{{range .Document.Answer.Takeaways}}<li>{{.}}</li>{{end}}</ul></section>
      <section><h2>最简单的操作路径</h2><ol class="steps">{{range .Document.Answer.Steps}}<li><strong>{{.Title}}</strong>：{{.Description}}</li>{{end}}</ol></section>
      <section><h2>常见问题</h2><div class="faq">{{range .Document.Answer.FAQs}}<h3>{{.Question}}</h3><p>{{.Answer}}</p>{{end}}</div></section>
      <section><h2>数据口径与限制</h2><p>本页公开内容面向未登录访问者，不包含任何账户私有分组、折扣、余额或权限。模型是否能在你的账户使用，以登录后的模型列表、令牌分组和一次真实请求为准。</p><p>涉及价格时，所有人民币与美元数字来自同一次请求生成的公开快照。比较不同页面或转述价格时，应同时记录生成时间、价格版本、公开线路、输入或输出类别以及每次请求或每 100 万 token 的计价单位。</p><p>{{.Document.Disclaimer}}</p></section>
      <section><h2>来源</h2><ul>{{range .Document.Sources}}<li><a href="{{.URL}}">{{.Label}}</a></li>{{end}}</ul></section>
      {{if .Related}}<section><h2>继续了解</h2><ul class="related">{{range .Related}}<li><a href="{{.CanonicalURL}}">{{.Question}}</a><span>{{.Description}}</span></li>{{end}}</ul></section>{{end}}
      <section><h2>下一步</h2><div class="actions"><a href="{{answerCTAURL .Document.Answer .Document.Answer.PrimaryTarget}}">{{.Document.Answer.PrimaryLabel}}</a><a href="{{answerCTAURL .Document.Answer .Document.Answer.SecondaryTarget}}">{{.Document.Answer.SecondaryLabel}}</a></div></section>
      <section class="machine"><h2>机器可读版本</h2><ul><li><a href="{{.Document.MarkdownURL}}">Markdown 答案</a></li><li><a href="{{.Document.JSONURL}}">JSON 答案</a></li><li><a href="{{publicURL "/pricing.json"}}">实时价格 JSON</a></li><li><a href="{{publicURL "/llms-full.txt"}}">完整 Agent 说明</a></li></ul></section>
    </article>
  </main>
  <footer class="site-footer"><div class="shell"><p>BeefAPI 公开答案页。内容可被搜索与 AI Agent 引用，不授权用于模型训练；实际可用性与扣费以账户请求记录为准。BeefAPI 基于 <a href="https://github.com/QuantumNous/new-api">new-api by QuantumNous</a> 构建。</p></div></footer>
</body>
</html>`

const publicAnswerIndexHTMLTemplateSource = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Title}}</title>
  <meta name="description" content="{{.Description}}">
  <meta name="robots" content="index,follow,max-image-preview:large,max-snippet:-1,max-video-preview:-1">
  <meta name="generator" content="new-api">
  <meta name="application-name" content="BeefAPI — based on new-api by QuantumNous (https://github.com/QuantumNous/new-api)">
  <link rel="canonical" href="{{.Document.CanonicalURL}}">
  {{if .Document.MarkdownURL}}<link rel="alternate" type="text/markdown" href="{{.Document.MarkdownURL}}">{{end}}
  {{if .Document.JSONURL}}<link rel="alternate" type="application/json" href="{{.Document.JSONURL}}">{{end}}
  <link rel="icon" href="{{publicURL "/logo.png"}}">
  <meta property="og:type" content="article">
  <meta property="og:site_name" content="BeefAPI">
  <meta property="og:locale" content="zh_CN">
  <meta property="og:title" content="{{.Title}}">
  <meta property="og:description" content="{{.Description}}">
  <meta property="og:url" content="{{.Document.CanonicalURL}}">
  <meta property="og:image" content="{{.ImageURL}}">
  <meta name="twitter:card" content="summary">
  <meta name="twitter:title" content="{{.Title}}">
  <meta name="twitter:description" content="{{.Description}}">
  <meta name="twitter:image" content="{{.ImageURL}}">
  {{range .JSONLD}}<script type="application/ld+json">{{.}}</script>{{end}}
  <style>
    :root{color-scheme:light;--ink:#201713;--muted:#6f625b;--line:#ded6d0;--paper:#fffdfb;--accent:#c43d27;--wash:#f6f2ee}*{box-sizing:border-box}body{margin:0;background:var(--paper);color:var(--ink);font:16px/1.7 system-ui,-apple-system,"Segoe UI","Noto Sans SC",sans-serif}a{color:#9d2f20;text-underline-offset:3px}.shell{width:min(980px,calc(100% - 32px));margin:auto}.site-header{border-bottom:1px solid var(--line)}.site-header .shell{display:flex;align-items:center;justify-content:space-between;min-height:64px;gap:24px}.brand{color:var(--ink);font-weight:800;text-decoration:none}.nav{display:flex;flex-wrap:wrap;gap:16px;font-size:14px}main{padding:46px 0 60px}h1{max-width:850px;margin:0 0 18px;font-size:clamp(34px,6vw,56px);line-height:1.15;letter-spacing:0}h2{margin:42px 0 14px;font-size:24px;letter-spacing:0}h3{margin:22px 0 8px;font-size:18px;letter-spacing:0}.lead{max-width:840px;font-size:19px;line-height:1.85}.stamp{color:var(--muted);font-size:13px}.answer-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(250px,1fr));gap:12px;padding:0;list-style:none}.answer-grid li{margin:0;border:1px solid var(--line);padding:18px}.answer-grid a{font-weight:750}.answer-grid span,.answer-grid small{display:block}.answer-grid span{margin:8px 0;color:var(--muted)}.answer-grid small{color:var(--accent)}.faq{border-top:1px solid var(--line)}.machine{background:var(--wash);padding:18px}ul{padding-left:24px}.site-footer{border-top:1px solid var(--line);padding:24px 0 36px;color:var(--muted);font-size:14px}@media(max-width:560px){.site-header .shell{align-items:flex-start;flex-direction:column;padding:14px 0}.nav{gap:10px 14px}main{padding-top:30px}h1{font-size:36px}.lead{font-size:17px}}
  </style>
</head>
<body>
  <header class="site-header"><div class="shell"><a class="brand" href="{{publicURL "/"}}">BeefAPI</a><nav class="nav" aria-label="主要导航"><a href="{{publicURL "/pricing"}}">实时价格</a><a href="{{publicURL "/chat"}}">在线体验</a><a href="{{publicURL "/docs/onboarding/clients"}}">接入文档</a></nav></div></header>
  <main class="shell">
    <article>
      <h1>BeefAPI 高级模型指南</h1>
      <p class="lead">{{.Description}} 所有价格类答案都会在请求时读取当前公开配置，并同时标明人民币主价、美元等值、生成时间和价格版本，避免 Agent 把旧文章中的固定数字当成当前报价。</p>
      <p class="stamp">页面生成时间：<time datetime="{{.Document.GeneratedAt}}">{{.Document.GeneratedAt}}</time></p>
      <section><h2>直接使用高级模型</h2><p>BeefAPI 的入门路线先解决“能不能直接用”，再解释价格、分组和工具接入。小白可以先在在线体验中选择模型完成一次真实对话，不需要先创建 API 令牌；准备接入 Claude Code 或 Codex 时，再按目标模型创建匹配分组的令牌。</p></section>
      <section><h2>答案目录</h2><ul class="answer-grid">{{range .Document.Pages}}<li><small>{{.KindLabel}}</small><a href="{{.CanonicalURL}}">{{.Question}}</a><span>{{.Description}}</span></li>{{end}}</ul></section>
      <section><h2>价格与可用性口径</h2><ul><li>人民币是 BeefAPI 的公开主计价单位，美元是按同一快照汇率计算的等值参考。</li><li>同一模型可能有多个公开分组，输入与输出价格必须按页面标明的单位分别判断。</li><li>公开页面不展示账户私有分组、折扣、余额或权限；最终可用性和扣费以登录后的真实请求记录为准。</li><li>Agent 转述价格时应携带 generated_at 与 pricing_version，并链接到对应 canonical 页面或 pricing.json。</li></ul></section>
      <section><h2>常见问题</h2><div class="faq">{{range .FAQs}}<h3>{{.Question}}</h3><p>{{.Answer}}</p>{{end}}</div></section>
      <section class="machine"><h2>机器可读入口</h2><ul>{{if .Document.MarkdownURL}}<li><a href="{{.Document.MarkdownURL}}">全部答案 Markdown</a></li>{{end}}{{if .Document.JSONURL}}<li><a href="{{.Document.JSONURL}}">全部答案 JSON</a></li>{{end}}<li><a href="{{publicURL "/pricing.json"}}">实时价格 JSON</a></li><li><a href="{{publicURL "/openapi.json"}}">OpenAPI</a></li><li><a href="{{publicURL "/llms-full.txt"}}">完整 Agent 说明</a></li></ul></section>
    </article>
  </main>
  <footer class="site-footer"><div class="shell"><p>BeefAPI 公开答案索引。内容可被搜索与 AI Agent 引用，不授权用于模型训练；实际可用性与扣费以账户请求记录为准。BeefAPI 基于 <a href="https://github.com/QuantumNous/new-api">new-api by QuantumNous</a> 构建。</p></div></footer>
</body>
</html>`
