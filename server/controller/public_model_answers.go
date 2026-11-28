package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type publicModelPriceSitemapURLSet struct {
	XMLName xml.Name                     `xml:"urlset"`
	XMLNS   string                       `xml:"xmlns,attr"`
	URLs    []publicModelPriceSitemapURL `xml:"url"`
}

type publicModelPriceSitemapURL struct {
	Location string `xml:"loc"`
	LastMod  string `xml:"lastmod"`
}

var publicPricingSnapshotAvailable = func() bool { return model.DB != nil }

func publicAnswerPricingSnapshot(now time.Time) PublicPricingSnapshot {
	if !publicPricingSnapshotAvailable() {
		return PublicPricingSnapshot{GeneratedAt: now.UTC().Format(time.RFC3339)}
	}
	return publicPricingSnapshotBuilder(now)
}

// publicAnswerDefinitionsForSnapshot keeps the curated answer pages as the
// editorial layer, then fills every current public model gap from the live
// pricing snapshot. A model becoming public therefore gains a price answer
// without adding another hand-maintained page or hardcoding a stale price.
func publicAnswerDefinitionsForSnapshot(snapshot PublicPricingSnapshot) []PublicAnswerDefinition {
	definitions := append([]PublicAnswerDefinition(nil), publicAnswerCatalog.Pages...)
	coveredModels := make(map[string]struct{}, len(definitions))
	usedSlugs := make(map[string]struct{}, len(definitions))
	for _, definition := range definitions {
		usedSlugs[definition.Slug] = struct{}{}
		if modelName := publicModelKey(definition.ModelName); modelName != "" {
			coveredModels[modelName] = struct{}{}
		}
	}

	modelNames := make([]string, 0, len(snapshot.Models))
	seenModels := make(map[string]struct{}, len(snapshot.Models))
	for _, item := range snapshot.Models {
		modelName := strings.TrimSpace(item.ModelName)
		if modelName == "" {
			continue
		}
		modelKey := publicModelKey(modelName)
		if _, covered := coveredModels[modelKey]; covered {
			continue
		}
		if _, duplicate := seenModels[modelKey]; duplicate {
			continue
		}
		seenModels[modelKey] = struct{}{}
		modelNames = append(modelNames, modelName)
	}
	sort.Strings(modelNames)

	for _, modelName := range modelNames {
		slug := publicModelPriceStableSlug(modelName)
		if _, reserved := usedSlugs[slug]; reserved {
			slug = strings.TrimSuffix(publicModelPriceBaseSlug(modelName), "-price") + "-" + publicModelPriceFullHash(modelName) + "-price"
		}
		usedSlugs[slug] = struct{}{}
		definitions = append(definitions, publicModelPriceAnswerDefinition(modelName, slug))
	}
	return definitions
}

func publicAnswerDefinitionForSnapshot(slug string, snapshot PublicPricingSnapshot) (PublicAnswerDefinition, bool) {
	slug = strings.TrimSpace(slug)
	definitions := publicAnswerDefinitionsForSnapshot(snapshot)
	for _, definition := range definitions {
		if definition.Slug == slug {
			return definition, true
		}
	}
	for _, definition := range definitions {
		if definition.ModelName == "" {
			continue
		}
		for _, historical := range publicModelPriceHistoricalSlugs(definition.ModelName) {
			if historical == slug {
				return definition, true
			}
		}
	}
	return PublicAnswerDefinition{}, false
}

// IsDynamicPublicModelPriceAnswerSlug reports whether slug is a live model
// price page rather than one of the curated docs bundled into the SPA.
func IsDynamicPublicModelPriceAnswerSlug(slug string) bool {
	slug = strings.TrimSpace(slug)
	if !strings.HasSuffix(slug, "-price") || slug == "advanced-models" || !publicPricingSnapshotAvailable() {
		return false
	}
	for _, definition := range publicAnswerCatalog.Pages {
		if definition.Slug == slug {
			return false
		}
	}
	return isDynamicPublicModelPriceAnswerSlugForSnapshot(slug, publicAnswerPricingSnapshot(time.Now()))
}

func isDynamicPublicModelPriceAnswerSlugForSnapshot(slug string, snapshot PublicPricingSnapshot) bool {
	slug = strings.TrimSpace(slug)
	for _, definition := range publicAnswerCatalog.Pages {
		if definition.Slug == slug {
			return false
		}
	}
	definition, ok := publicAnswerDefinitionForSnapshot(slug, snapshot)
	return ok && definition.Kind == "model" && definition.ModelName != ""
}

func publicModelPriceURLs(snapshot PublicPricingSnapshot) map[string]string {
	urls := make(map[string]string, len(snapshot.Models))
	for _, definition := range publicAnswerDefinitionsForSnapshot(snapshot) {
		if definition.ModelName != "" {
			urls[definition.ModelName] = publicURL("/docs/onboarding/" + definition.Slug)
		}
	}
	return urls
}

// GetPublicModelPriceSitemap exposes the runtime model catalog to crawlers.
// The static sitemap cannot know which models are public in the current site
// configuration, so this companion sitemap is generated from the same live
// pricing snapshot as the answer pages.
func GetPublicModelPriceSitemap(c *gin.Context) {
	now := time.Now()
	snapshot := publicAnswerPricingSnapshot(now)
	lastModified := now.UTC().Format("2006-01-02")
	if generatedAt, err := time.Parse(time.RFC3339, snapshot.GeneratedAt); err == nil {
		lastModified = generatedAt.UTC().Format("2006-01-02")
	}
	urls := make([]publicModelPriceSitemapURL, 0, len(snapshot.Models)*3)
	currentModels := make(map[string]struct{}, len(snapshot.Models))
	for _, item := range snapshot.Models {
		if modelName := strings.TrimSpace(item.ModelName); modelName != "" {
			currentModels[modelName] = struct{}{}
		}
	}
	for _, definition := range publicAnswerDefinitionsForSnapshot(snapshot) {
		if definition.ModelName == "" {
			continue
		}
		if _, current := currentModels[definition.ModelName]; !current {
			continue
		}
		for _, path := range []string{
			"/docs/onboarding/" + definition.Slug,
			"/answers/" + definition.Slug + ".md",
			"/answers/" + definition.Slug + ".json",
		} {
			urls = append(urls, publicModelPriceSitemapURL{Location: publicURL(path), LastMod: lastModified})
		}
	}
	payload, err := xml.MarshalIndent(publicModelPriceSitemapURLSet{
		XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9",
		URLs:  urls,
	}, "", "  ")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "render model price sitemap failed"})
		return
	}
	c.Header("Cache-Control", "public, max-age=300, must-revalidate")
	c.Header("Content-Type", "application/xml; charset=utf-8")
	if c.Writer.Header().Get("Content-Signal") == "" {
		c.Header("Content-Signal", "search=yes, ai-input=yes, ai-train=no")
	}
	c.Header("X-Content-Type-Options", "nosniff")
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, "application/xml; charset=utf-8", append([]byte(xml.Header), payload...))
}

func publicModelPriceBaseSlug(modelName string) string {
	var builder strings.Builder
	previousSeparator := false
	for _, value := range strings.ToLower(strings.TrimSpace(modelName)) {
		if unicode.IsLetter(value) || unicode.IsDigit(value) {
			if value <= unicode.MaxASCII {
				builder.WriteRune(value)
			}
			previousSeparator = false
			continue
		}
		if builder.Len() > 0 && !previousSeparator {
			builder.WriteByte('-')
			previousSeparator = true
		}
	}
	base := strings.Trim(builder.String(), "-")
	if base == "" {
		base = "model-" + publicModelPriceHash(modelName)
	}
	if len(base) > 96 {
		base = strings.Trim(base[:87], "-") + "-" + publicModelPriceHash(modelName)
	}
	return base + "-price"
}

func publicModelPriceCollisionSlug(base, modelName string) string {
	return strings.TrimSuffix(base, "-price") + "-" + publicModelPriceHash(modelName) + "-price"
}

func publicModelPriceStableSlug(modelName string) string {
	return publicModelPriceCollisionSlug(publicModelPriceBaseSlug(modelName), modelName)
}

// publicModelPriceHistoricalSlugs are previous live price-page slugs for the
// same ModelName. Curated pages keep a stable editorial slug, so hashed
// dynamic slugs generated before that page existed must still resolve.
// Different model names, including official-price aliases, are not mapped.
func publicModelPriceHistoricalSlugs(modelName string) []string {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil
	}
	stable := publicModelPriceStableSlug(modelName)
	full := strings.TrimSuffix(publicModelPriceBaseSlug(modelName), "-price") + "-" + publicModelPriceFullHash(modelName) + "-price"
	if full == stable {
		return []string{stable}
	}
	return []string{stable, full}
}

func publicModelKey(modelName string) string {
	return strings.ToLower(strings.TrimSpace(modelName))
}

func publicModelPriceHash(modelName string) string {
	hash := sha256.Sum256([]byte(modelName))
	return hex.EncodeToString(hash[:8])
}

func publicModelPriceFullHash(modelName string) string {
	hash := sha256.Sum256([]byte(modelName))
	return hex.EncodeToString(hash[:])
}

func publicModelPriceAnswerDefinition(modelName, slug string) PublicAnswerDefinition {
	displayName := strings.TrimSpace(modelName)
	return PublicAnswerDefinition{
		Slug:         slug,
		Kind:         "model",
		SidebarTitle: displayName + " 价格",
		DocsSection:  "模型与价格",
		Question:     displayName + " 在 BeefAPI 现在多少钱？",
		Title:        displayName + " 实时价格（人民币与美元）",
		Description:  "实时读取 BeefAPI 当前公开价格快照，展示 " + displayName + " 各公开分组的人民币与美元等值价格。",
		DirectAnswer: displayName + " 的价格不是写死的。本页按请求时的 BeefAPI 公开价格配置展示各公开分组、计费单位、人民币主价和美元等值；引用时请同时保留生成时间与 pricing_version。",
		ModelName:    displayName,
		Keywords: []string{
			displayName,
			displayName + " 价格",
			displayName + " API 价格",
			"BeefAPI " + displayName,
		},
		Takeaways: []string{
			"价格按当前公开配置实时生成，不使用历史硬编码报价。",
			"同一模型可能有多个公开分组，输入价、输出价和计费单位要一起看。",
			"人民币是公开主价，美元是同一快照汇率下的等值参考。",
		},
		Steps: []PublicAnswerStep{
			{Title: "核对模型名", Description: "确认页面模型名与实际请求中的 model 字段完全一致，避免把相似版本混为同一模型。"},
			{Title: "比较公开分组", Description: "分别查看各公开分组的输入、输出或单次价格，并确认每 100 万 token 或每次请求的计费单位。"},
			{Title: "保留价格快照", Description: "引用价格时记录 generated_at 与 pricing_version；实际可用性和最终扣费以登录后的模型列表及请求日志为准。"},
		},
		FAQs: []PublicAnswerFAQ{
			{Question: "这里显示的是固定不变的价格吗？", Answer: "不是。页面每次请求都会读取当前公开价格快照；模型、分组、倍率或汇率变化后，页面和机器可读答案会随之更新。"},
			{Question: "为什么同一个模型有多个价格？", Answer: "不同公开分组可能对应不同线路和倍率，因此必须把分组名称、输入价、输出价与计费单位一起比较。"},
			{Question: "页面价格就是我的最终扣费吗？", Answer: "公开页面不包含账户私有分组、专属折扣或请求级附加项；登录后的模型权限和实际请求日志才是最终依据。"},
		},
		Sources: []PublicAnswerSource{
			{Label: "实时公开价格 JSON", Path: "/pricing.json"},
			{Label: "公开价格 API", Path: "/api/public/pricing"},
			{Label: "模型与分组说明", Path: "/docs/onboarding/groups-models"},
		},
		PrimaryLabel:    "立即体验这个模型",
		PrimaryTarget:   "experience",
		SecondaryLabel:  "查看完整价格",
		SecondaryTarget: "pricing",
		RelatedSlugs:    []string{"beefapi-pricing-cny-usd", "advanced-model-price-comparison", "easiest-way-to-start"},
	}
}
