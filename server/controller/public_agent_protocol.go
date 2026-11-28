package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	PublicMCPServerName          = "beefapi-public"
	PublicMCPServerVersion       = "1.0.0"
	PublicMCPMaxRequestBodyBytes = 1 << 20
	publicAPICatalogProfile      = "https://www.rfc-editor.org/info/rfc9727"
)

type PublicLinkTarget struct {
	Href string `json:"href"`
	Type string `json:"type,omitempty"`
}

type PublicAPICatalogEntry struct {
	Anchor      string             `json:"anchor"`
	ServiceDesc []PublicLinkTarget `json:"service-desc"`
	ServiceDoc  []PublicLinkTarget `json:"service-doc"`
	ServiceMeta []PublicLinkTarget `json:"service-meta"`
	Status      []PublicLinkTarget `json:"status"`
}

type PublicAPICatalog struct {
	Linkset []PublicAPICatalogEntry `json:"linkset"`
}

type PublicMCPRemote struct {
	Type                      string   `json:"type"`
	URL                       string   `json:"url"`
	SupportedProtocolVersions []string `json:"supportedProtocolVersions,omitempty"`
}

type PublicMCPServerCard struct {
	Schema      string            `json:"$schema"`
	Name        string            `json:"name"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description"`
	Version     string            `json:"version"`
	WebsiteURL  string            `json:"websiteUrl,omitempty"`
	Remotes     []PublicMCPRemote `json:"remotes"`
}

func BuildPublicAPICatalog() PublicAPICatalog {
	return PublicAPICatalog{Linkset: []PublicAPICatalogEntry{{
		Anchor: publicDiscoveryOrigin(),
		ServiceDesc: []PublicLinkTarget{{
			Href: publicURL("/openapi.json"),
			Type: "application/json",
		}},
		ServiceDoc: []PublicLinkTarget{{
			Href: publicURL("/docs/onboarding"),
			Type: "text/html",
		}},
		ServiceMeta: []PublicLinkTarget{
			{Href: publicURL("/llms.txt"), Type: "text/plain"},
			{Href: publicURL("/pricing.json"), Type: "application/json"},
			{Href: publicURL("/.well-known/mcp/server-card.json"), Type: "application/json"},
		},
		Status: []PublicLinkTarget{{
			Href: publicURL("/api/status"),
			Type: "application/json",
		}},
	}}}
}

func BuildPublicMCPServerCard() PublicMCPServerCard {
	return PublicMCPServerCard{
		Schema:      "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json",
		Name:        "com.beefapi/public",
		Title:       "BeefAPI Public",
		Description: "Public read-only BeefAPI model, group, pricing, integration, and service discovery.",
		Version:     PublicMCPServerVersion,
		WebsiteURL:  publicDiscoveryOrigin(),
		Remotes: []PublicMCPRemote{{
			Type:                      "streamable-http",
			URL:                       publicURL("/mcp"),
			SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26"},
		}},
	}
}

func GetPublicAPICatalog(c *gin.Context) {
	catalog := BuildPublicAPICatalog()
	if site := service.ResolveSiteContext(c.Request.Host); site.Market == service.SiteMarketGlobal {
		origin := strings.TrimRight(site.PublicOrigin, "/")
		catalog = PublicAPICatalog{Linkset: []PublicAPICatalogEntry{{
			Anchor:      origin,
			ServiceDesc: []PublicLinkTarget{{Href: origin + "/openapi.json", Type: "application/json"}},
			ServiceDoc:  []PublicLinkTarget{{Href: origin + "/docs", Type: "text/html"}},
			ServiceMeta: []PublicLinkTarget{{Href: origin + "/llms.txt", Type: "text/plain"}, {Href: origin + "/pricing.json", Type: "application/json"}, {Href: origin + "/.well-known/mcp/server-card.json", Type: "application/json"}},
			Status:      []PublicLinkTarget{{Href: origin + "/status", Type: "text/html"}},
		}}}
	}
	data, err := common.Marshal(catalog)
	if err != nil {
		c.Data(http.StatusInternalServerError, "application/json; charset=utf-8", []byte(`{"error":"failed to build API catalog"}`))
		return
	}
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", PublicPricingCacheTTLSeconds))
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Link", `</.well-known/api-catalog>; rel="api-catalog"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, `application/linkset+json; profile="`+publicAPICatalogProfile+`"`, data)
}

func GetPublicMCPServerCard(c *gin.Context) {
	c.Header("Cache-Control", fmt.Sprintf("public, max-age=%d", PublicPricingCacheTTLSeconds))
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("X-Content-Type-Options", "nosniff")
	card := BuildPublicMCPServerCard()
	if service.ResolveSiteContext(c.Request.Host).Market == service.SiteMarketGlobal {
		card.Version = globalPublicMCPVersion
		card.WebsiteURL = globalDiscoveryOrigin
		card.Remotes[0].URL = globalDiscoveryOrigin + "/mcp"
		card.Description = "Public read-only BeefAPI USD model pricing, integration and service discovery."
	}
	c.JSON(http.StatusOK, card)
}

type publicMCPSearchModelsInput struct {
	Query string `json:"query,omitempty" jsonschema:"case-insensitive text to match against model name or description"`
	Group string `json:"group,omitempty" jsonschema:"optional public BeefAPI group name"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum models to return, from 1 to 100"`
}

type publicMCPModelSummary struct {
	ModelName      string   `json:"model_name"`
	Description    string   `json:"description,omitempty"`
	QuotaTypeLabel string   `json:"quota_type_label"`
	EnableGroups   []string `json:"enable_groups"`
}

type publicMCPSearchModelsOutput struct {
	PricingVersion string                  `json:"pricing_version"`
	GeneratedAt    string                  `json:"generated_at"`
	Models         []publicMCPModelSummary `json:"models"`
}

type publicMCPModelInput struct {
	ModelName string `json:"model_name" jsonschema:"exact BeefAPI model name"`
	Group     string `json:"group,omitempty" jsonschema:"optional public BeefAPI group name"`
}

type publicMCPModelOnlyInput struct {
	ModelName string `json:"model_name" jsonschema:"exact BeefAPI model name"`
}

type publicMCPModelPricingOutput struct {
	PricingVersion string                     `json:"pricing_version"`
	GeneratedAt    string                     `json:"generated_at"`
	ModelName      string                     `json:"model_name"`
	Description    string                     `json:"description,omitempty"`
	QuotaTypeLabel string                     `json:"quota_type_label"`
	PriceEstimates []PublicModelPriceEstimate `json:"price_estimates"`
	Disclaimer     string                     `json:"disclaimer"`
}

type publicMCPCompareGroupsOutput struct {
	PricingVersion string                     `json:"pricing_version"`
	GeneratedAt    string                     `json:"generated_at"`
	ModelName      string                     `json:"model_name"`
	PublicGroups   map[string]string          `json:"public_groups"`
	PriceEstimates []PublicModelPriceEstimate `json:"price_estimates"`
	Disclaimer     string                     `json:"disclaimer"`
}

type publicMCPEstimateInput struct {
	ModelName         string `json:"model_name" jsonschema:"exact BeefAPI model name"`
	Group             string `json:"group" jsonschema:"public BeefAPI group name"`
	InputTokens       int64  `json:"input_tokens,omitempty" jsonschema:"number of uncached input tokens"`
	OutputTokens      int64  `json:"output_tokens,omitempty" jsonschema:"number of output tokens"`
	CacheReadTokens   int64  `json:"cache_read_tokens,omitempty" jsonschema:"number of cache-read input tokens"`
	CacheWriteTokens  int64  `json:"cache_write_tokens,omitempty" jsonschema:"number of cache-write input tokens"`
	ImageInputTokens  int64  `json:"image_input_tokens,omitempty" jsonschema:"number of image input tokens"`
	AudioInputTokens  int64  `json:"audio_input_tokens,omitempty" jsonschema:"number of audio input tokens"`
	AudioOutputTokens int64  `json:"audio_output_tokens,omitempty" jsonschema:"number of audio output tokens"`
	Requests          int64  `json:"requests,omitempty" jsonschema:"request count for fixed-price models; defaults to 1"`
}

type publicMCPEstimateOutput struct {
	PricingVersion string  `json:"pricing_version"`
	GeneratedAt    string  `json:"generated_at"`
	ModelName      string  `json:"model_name"`
	Group          string  `json:"group"`
	BillingMode    string  `json:"billing_mode"`
	Unit           string  `json:"unit"`
	TotalCNY       float64 `json:"total_cny"`
	TotalUSD       float64 `json:"total_usd"`
	Formula        string  `json:"formula"`
	Disclaimer     string  `json:"disclaimer"`
}

type publicMCPIntegrationInput struct {
	Topic string `json:"topic,omitempty" jsonschema:"optional topic: quickstart, api, clients, groups-models, errors, or faq"`
}

type publicMCPIntegrationOutput struct {
	Topic string            `json:"topic"`
	Steps []string          `json:"steps"`
	Links map[string]string `json:"links"`
}

type publicMCPStatusInput struct{}

type publicMCPStatusOutput struct {
	MCPService string            `json:"mcp_service"`
	CheckedAt  string            `json:"checked_at"`
	Endpoints  map[string]string `json:"endpoints"`
	Note       string            `json:"note"`
}

func NewPublicMCPHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{
		Name:       PublicMCPServerName,
		Version:    PublicMCPServerVersion,
		WebsiteURL: publicDiscoveryOrigin(),
	}, nil)
	registerPublicMCPTools(server)
	globalServer := newGlobalPublicMCPServer()
	// Public read-only remote MCP endpoint served behind a loopback reverse proxy;
	// upstream SiteContext enforces the allowed Host list fail-closed.
	handler := mcp.NewStreamableHTTPHandler(func(request *http.Request) *mcp.Server {
		if service.ResolveSiteContext(request.Host).Market == service.SiteMarketGlobal {
			return globalServer
		}
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Body != nil {
			request.Body = http.MaxBytesReader(w, request.Body, PublicMCPMaxRequestBodyBytes)
		}
		handler.ServeHTTP(w, request)
	})
}

func registerPublicMCPTools(server *mcp.Server) {
	annotations := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name: "search_models", Description: "Search current public BeefAPI models and optionally filter by public group.", Annotations: annotations,
	}, publicMCPSearchModels)
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_model_pricing", Description: "Get current public CNY-first and USD-equivalent pricing for one BeefAPI model.", Annotations: annotations,
	}, publicMCPGetModelPricing)
	mcp.AddTool(server, &mcp.Tool{
		Name: "compare_groups", Description: "Compare current public group prices for one BeefAPI model.", Annotations: annotations,
	}, publicMCPCompareGroups)
	mcp.AddTool(server, &mcp.Tool{
		Name: "estimate_request_cost", Description: "Estimate text, cache, image, and audio request cost from current public model and group prices.", Annotations: annotations,
	}, publicMCPEstimateRequestCost)
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_integration_guide", Description: "Get canonical BeefAPI integration steps and documentation links.", Annotations: annotations,
	}, publicMCPGetIntegrationGuide)
	mcp.AddTool(server, &mcp.Tool{
		Name: "check_public_service_status", Description: "Confirm the public MCP service is responding and return canonical status endpoints.", Annotations: annotations,
	}, publicMCPCheckServiceStatus)
}

func publicMCPSearchModels(_ context.Context, _ *mcp.CallToolRequest, input publicMCPSearchModelsInput) (*mcp.CallToolResult, publicMCPSearchModelsOutput, error) {
	snapshot := publicPricingSnapshotBuilder(time.Now())
	query := strings.ToLower(strings.TrimSpace(input.Query))
	group := strings.TrimSpace(input.Group)
	limit := input.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	models := make([]publicMCPModelSummary, 0, limit)
	for _, item := range snapshot.Models {
		if query != "" && !strings.Contains(strings.ToLower(item.ModelName+" "+item.Description), query) {
			continue
		}
		if group != "" && !containsFold(item.EnableGroups, group) {
			continue
		}
		models = append(models, publicMCPModelSummary{
			ModelName: item.ModelName, Description: item.Description, QuotaTypeLabel: item.QuotaTypeLabel, EnableGroups: item.EnableGroups,
		})
		if len(models) == limit {
			break
		}
	}
	return nil, publicMCPSearchModelsOutput{PricingVersion: snapshot.PricingVersion, GeneratedAt: snapshot.GeneratedAt, Models: models}, nil
}

func publicMCPGetModelPricing(_ context.Context, _ *mcp.CallToolRequest, input publicMCPModelInput) (*mcp.CallToolResult, publicMCPModelPricingOutput, error) {
	snapshot := publicPricingSnapshotBuilder(time.Now())
	item, ok := findPublicModel(snapshot.Models, input.ModelName)
	if !ok {
		return nil, publicMCPModelPricingOutput{}, fmt.Errorf("public model %q not found", input.ModelName)
	}
	estimates := filterPublicPriceEstimates(item.PriceEstimates, input.Group)
	if strings.TrimSpace(input.Group) != "" && len(estimates) == 0 {
		return nil, publicMCPModelPricingOutput{}, fmt.Errorf("public group %q is not available for model %q", input.Group, item.ModelName)
	}
	return nil, publicMCPModelPricingOutput{
		PricingVersion: snapshot.PricingVersion, GeneratedAt: snapshot.GeneratedAt, ModelName: item.ModelName,
		Description: item.Description, QuotaTypeLabel: item.QuotaTypeLabel, PriceEstimates: estimates, Disclaimer: snapshot.Disclaimer,
	}, nil
}

func publicMCPCompareGroups(_ context.Context, _ *mcp.CallToolRequest, input publicMCPModelOnlyInput) (*mcp.CallToolResult, publicMCPCompareGroupsOutput, error) {
	snapshot := publicPricingSnapshotBuilder(time.Now())
	item, ok := findPublicModel(snapshot.Models, input.ModelName)
	if !ok {
		return nil, publicMCPCompareGroupsOutput{}, fmt.Errorf("public model %q not found", input.ModelName)
	}
	groups := make(map[string]string, len(item.EnableGroups))
	for _, group := range item.EnableGroups {
		groups[group] = snapshot.PublicGroups[group]
	}
	return nil, publicMCPCompareGroupsOutput{
		PricingVersion: snapshot.PricingVersion, GeneratedAt: snapshot.GeneratedAt, ModelName: item.ModelName,
		PublicGroups: groups, PriceEstimates: item.PriceEstimates, Disclaimer: snapshot.Disclaimer,
	}, nil
}

func publicMCPEstimateRequestCost(_ context.Context, _ *mcp.CallToolRequest, input publicMCPEstimateInput) (*mcp.CallToolResult, publicMCPEstimateOutput, error) {
	if input.InputTokens < 0 || input.OutputTokens < 0 || input.CacheReadTokens < 0 || input.CacheWriteTokens < 0 ||
		input.ImageInputTokens < 0 || input.AudioInputTokens < 0 || input.AudioOutputTokens < 0 || input.Requests < 0 {
		return nil, publicMCPEstimateOutput{}, fmt.Errorf("token and request counts must not be negative")
	}
	snapshot := publicPricingSnapshotBuilder(time.Now())
	item, ok := findPublicModel(snapshot.Models, input.ModelName)
	if !ok {
		return nil, publicMCPEstimateOutput{}, fmt.Errorf("public model %q not found", input.ModelName)
	}
	estimates := filterPublicPriceEstimates(item.PriceEstimates, input.Group)
	if len(estimates) == 0 {
		return nil, publicMCPEstimateOutput{}, fmt.Errorf("public group %q is not available for model %q", input.Group, item.ModelName)
	}
	estimate := estimates[0]
	if estimate.Unit == "per_second" || estimate.BillingMode == "video_seconds" {
		return nil, publicMCPEstimateOutput{}, fmt.Errorf("video estimates require output duration, resolution and measured reference video duration; use video_second_prices from /api/public/pricing")
	}
	if estimate.Unit == "per_1m_video_tokens" {
		field := "video_token_price_tiers"
		if len(item.GroupVideoTokenPrices[estimate.Group]) > 0 {
			field = "group_video_token_prices"
		}
		return nil, publicMCPEstimateOutput{}, fmt.Errorf("video token estimates require resolution and video-input mode; use this model's %s from /api/public/pricing", field)
	}
	requests := input.Requests
	if requests == 0 {
		requests = 1
	}
	totalCNY, totalUSD := publicMCPEstimateTotals(estimate, input, requests)
	return nil, publicMCPEstimateOutput{
		PricingVersion: snapshot.PricingVersion, GeneratedAt: snapshot.GeneratedAt, ModelName: item.ModelName,
		Group: estimate.Group, BillingMode: estimate.BillingMode, Unit: estimate.Unit,
		TotalCNY: publicPricingRound(totalCNY), TotalUSD: publicPricingRound(totalUSD), Formula: estimate.Formula,
		Disclaimer: "Estimate uses the current non-personalized public snapshot. Authenticated usage logs and final billing are authoritative.",
	}, nil
}

func publicMCPGetIntegrationGuide(_ context.Context, _ *mcp.CallToolRequest, input publicMCPIntegrationInput) (*mcp.CallToolResult, publicMCPIntegrationOutput, error) {
	topic := strings.ToLower(strings.TrimSpace(input.Topic))
	if topic == "" {
		topic = "quickstart"
	}
	allowed := map[string]bool{"quickstart": true, "api": true, "clients": true, "groups-models": true, "errors": true, "faq": true}
	if !allowed[topic] {
		return nil, publicMCPIntegrationOutput{}, fmt.Errorf("unsupported integration topic %q", input.Topic)
	}
	return nil, publicMCPIntegrationOutput{
		Topic: topic,
		Steps: []string{
			"Create a BeefAPI account and sign in.",
			"Recharge the account and create an API token in the dashboard.",
			"Choose a group that exposes the required model.",
			"Use the BeefAPI base URL with an OpenAI-compatible client and send the token as a Bearer credential.",
			"Fetch pricing.json at answer time for current public CNY and USD price estimates.",
		},
		Links: map[string]string{
			"documentation":  publicURL("/docs/onboarding/" + topic),
			"openapi":        publicURL("/openapi.json"),
			"pricing":        publicURL("/pricing.json"),
			"authentication": publicURL("/auth.md"),
		},
	}, nil
}

func publicMCPCheckServiceStatus(_ context.Context, _ *mcp.CallToolRequest, _ publicMCPStatusInput) (*mcp.CallToolResult, publicMCPStatusOutput, error) {
	return nil, publicMCPStatusOutput{
		MCPService: "available",
		CheckedAt:  time.Now().UTC().Format(time.RFC3339),
		Endpoints: map[string]string{
			"application_status": publicURL("/api/status"),
			"uptime_status":      publicURL("/api/uptime/status"),
			"pricing_snapshot":   publicURL("/pricing.json"),
		},
		Note: "available confirms this MCP request completed; follow the status endpoints for broader service health.",
	}, nil
}

func publicMCPEstimateTotals(estimate PublicModelPriceEstimate, input publicMCPEstimateInput, requests int64) (float64, float64) {
	if estimate.BillingMode == "fixed_price" || estimate.FixedPriceCNY != nil || estimate.FixedPriceUSD != nil {
		return pointerValue(estimate.FixedPriceCNY) * float64(requests), pointerValue(estimate.FixedPriceUSD) * float64(requests)
	}
	const tokenUnit = 1_000_000
	cny := pointerValue(estimate.InputCNY)*float64(input.InputTokens)/tokenUnit +
		pointerValue(estimate.OutputCNY)*float64(input.OutputTokens)/tokenUnit +
		pointerValue(estimate.CacheReadCNY)*float64(input.CacheReadTokens)/tokenUnit +
		pointerValue(estimate.CacheWriteCNY)*float64(input.CacheWriteTokens)/tokenUnit +
		pointerValue(estimate.ImageInputCNY)*float64(input.ImageInputTokens)/tokenUnit +
		pointerValue(estimate.AudioInputCNY)*float64(input.AudioInputTokens)/tokenUnit +
		pointerValue(estimate.AudioOutputCNY)*float64(input.AudioOutputTokens)/tokenUnit
	usd := pointerValue(estimate.InputUSD)*float64(input.InputTokens)/tokenUnit +
		pointerValue(estimate.OutputUSD)*float64(input.OutputTokens)/tokenUnit +
		pointerValue(estimate.CacheReadUSD)*float64(input.CacheReadTokens)/tokenUnit +
		pointerValue(estimate.CacheWriteUSD)*float64(input.CacheWriteTokens)/tokenUnit +
		pointerValue(estimate.ImageInputUSD)*float64(input.ImageInputTokens)/tokenUnit +
		pointerValue(estimate.AudioInputUSD)*float64(input.AudioInputTokens)/tokenUnit +
		pointerValue(estimate.AudioOutputUSD)*float64(input.AudioOutputTokens)/tokenUnit
	return cny, usd
}

func findPublicModel(models []PublicPricingModel, name string) (PublicPricingModel, bool) {
	name = strings.TrimSpace(name)
	for _, item := range models {
		if strings.EqualFold(item.ModelName, name) {
			return item, true
		}
	}
	return PublicPricingModel{}, false
}

func filterPublicPriceEstimates(estimates []PublicModelPriceEstimate, group string) []PublicModelPriceEstimate {
	group = strings.TrimSpace(group)
	if group == "" {
		return append([]PublicModelPriceEstimate(nil), estimates...)
	}
	filtered := make([]PublicModelPriceEstimate, 0, 1)
	for _, estimate := range estimates {
		if strings.EqualFold(estimate.Group, group) {
			filtered = append(filtered, estimate)
		}
	}
	return filtered
}

func containsFold(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}

func pointerValue(value *float64) float64 {
	if value == nil {
		return 0
	}
	return *value
}
