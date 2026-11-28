package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/dto"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const globalDiscoveryOrigin = "https://global.beefapi.com"
const globalPublicMCPVersion = "1.1.0"

var globalPublicPricebookBuilder = BuildGlobalUSDPublicPricebook

// Global public tools read the same pricebook as the published USD table.
// Domestic tool schemas and calculations remain unchanged on their own server.
func newGlobalPublicMCPServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: PublicMCPServerName, Version: globalPublicMCPVersion, WebsiteURL: globalDiscoveryOrigin}, nil)
	annotations := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	tool := func(name, description string) *mcp.Tool {
		return &mcp.Tool{Name: name, Description: description, Annotations: annotations}
	}
	mcp.AddTool(server, tool("search_models", "Search the current public USD model pricebook. The only public price tier is global."), func(_ context.Context, _ *mcp.CallToolRequest, in publicMCPSearchModelsInput) (*mcp.CallToolResult, GlobalUSDPublicPricebook, error) {
		book := globalPublicPricebookBuilder()
		rows := []GlobalUSDPublicPriceRow{}
		if err := checkGlobalPublicGroup(in.Group); err != nil {
			return nil, book, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		for _, row := range book.Rows {
			if strings.Contains(strings.ToLower(row.ModelName), strings.ToLower(strings.TrimSpace(in.Query))) {
				rows = append(rows, row)
				if len(rows) == limit {
					break
				}
			}
		}
		book.Rows = rows
		return nil, book, nil
	})
	mcp.AddTool(server, tool("get_model_pricing", "Get a model's live USD rates and units; token rates are per million tokens."), func(_ context.Context, _ *mcp.CallToolRequest, in publicMCPModelInput) (*mcp.CallToolResult, GlobalUSDPublicPricebook, error) {
		if err := checkGlobalPublicGroup(in.Group); err != nil {
			return nil, GlobalUSDPublicPricebook{}, err
		}
		book, _, err := globalPublicModel(in.ModelName)
		return nil, book, err
	})
	mcp.AddTool(server, tool("compare_groups", "Return the single global public USD tier for a model. No domestic groups are available here."), func(_ context.Context, _ *mcp.CallToolRequest, in publicMCPModelOnlyInput) (*mcp.CallToolResult, GlobalUSDPublicPricebook, error) {
		book, _, err := globalPublicModel(in.ModelName)
		return nil, book, err
	})
	mcp.AddTool(server, tool("estimate_request_cost", "Estimate USD from live token rates or per-request/per-image rates. Video duration and separate media-token estimates are not supported by this input."), globalPublicEstimate)
	mcp.AddTool(server, tool("get_integration_guide", "Get API key, USD credit and client setup instructions for this site."), func(_ context.Context, _ *mcp.CallToolRequest, in publicMCPIntegrationInput) (*mcp.CallToolResult, publicMCPIntegrationOutput, error) {
		topic := strings.ToLower(strings.TrimSpace(in.Topic))
		if topic == "" {
			topic = "quickstart"
		}
		paths := map[string]string{"quickstart": "/docs/quickstart", "api": "/docs/api", "clients": "/docs/clients", "groups-models": "/docs/models", "errors": "/docs/errors", "faq": "/faq"}
		path, ok := paths[topic]
		if !ok {
			return nil, publicMCPIntegrationOutput{}, fmt.Errorf("unsupported integration topic %q", in.Topic)
		}
		return nil, publicMCPIntegrationOutput{Topic: topic, Steps: []string{"Sign in and create an API key.", "Add USD credit and wait for it to appear in Billing.", "Use https://global.beefapi.com/v1 with Bearer authentication.", "Read current USD rates and pricing_version before estimating; actual charges appear in Usage."}, Links: map[string]string{"documentation": globalDiscoveryOrigin + path, "openapi": globalDiscoveryOrigin + "/openapi.json", "pricing": globalDiscoveryOrigin + "/pricing.usd.json", "authentication": globalDiscoveryOrigin + "/auth.md"}}, nil
	})
	mcp.AddTool(server, tool("check_public_service_status", "Confirm this public MCP request and return this site's status and pricing links."), func(_ context.Context, _ *mcp.CallToolRequest, _ publicMCPStatusInput) (*mcp.CallToolResult, publicMCPStatusOutput, error) {
		return nil, publicMCPStatusOutput{MCPService: "available", CheckedAt: time.Now().UTC().Format(time.RFC3339), Endpoints: map[string]string{"application_status": globalDiscoveryOrigin + "/api/status", "uptime_status": globalDiscoveryOrigin + "/status", "pricing_snapshot": globalDiscoveryOrigin + "/pricing.usd.json"}, Note: "This confirms the MCP request succeeded, not availability of every model."}, nil
	})
	return server
}

func checkGlobalPublicGroup(group string) error {
	if group = strings.TrimSpace(group); group != "" && group != "global" {
		return fmt.Errorf("only the global public USD tier is available on this site")
	}
	return nil
}
func globalPublicModel(name string) (GlobalUSDPublicPricebook, GlobalUSDPublicPriceRow, error) {
	book := globalPublicPricebookBuilder()
	for _, row := range book.Rows {
		if strings.EqualFold(row.ModelName, strings.TrimSpace(name)) {
			book.Rows = []GlobalUSDPublicPriceRow{row}
			return book, row, nil
		}
	}
	book.Rows = []GlobalUSDPublicPriceRow{}
	return book, GlobalUSDPublicPriceRow{}, fmt.Errorf("public USD model %q not found", name)
}

type globalPublicEstimateOutput struct {
	PricingVersion string  `json:"pricing_version"`
	ModelName      string  `json:"model_name"`
	Currency       string  `json:"currency"`
	TotalUSD       float64 `json:"total_usd"`
	Unit           string  `json:"unit"`
	PricingNote    string  `json:"pricing_note,omitempty"`
	Disclaimer     string  `json:"disclaimer"`
}

func globalPublicEstimate(_ context.Context, _ *mcp.CallToolRequest, in publicMCPEstimateInput) (*mcp.CallToolResult, globalPublicEstimateOutput, error) {
	empty := globalPublicEstimateOutput{}
	if err := checkGlobalPublicGroup(in.Group); err != nil {
		return nil, empty, err
	}
	if in.InputTokens < 0 || in.OutputTokens < 0 || in.CacheReadTokens < 0 || in.CacheWriteTokens < 0 || in.ImageInputTokens < 0 || in.AudioInputTokens < 0 || in.AudioOutputTokens < 0 || in.Requests < 0 {
		return nil, empty, fmt.Errorf("counts must not be negative")
	}
	book, row, err := globalPublicModel(in.ModelName)
	if err != nil {
		return nil, empty, err
	}
	if in.ImageInputTokens != 0 || in.AudioInputTokens != 0 || in.AudioOutputTokens != 0 {
		return nil, empty, fmt.Errorf("separate media-token rates are not in this public USD pricebook; inspect the pricing table and actual usage")
	}
	total := 0.0
	unit := "per_1m_tokens"
	switch row.Mode {
	case "token":
		if (in.CacheReadTokens > 0 && row.CacheReadUSD == nil) || (in.CacheWriteTokens > 0 && row.CacheWriteUSD == nil) {
			return nil, empty, fmt.Errorf("requested cache rate is unavailable; do not treat it as zero")
		}
		total = (row.InputUSD*float64(in.InputTokens) + row.OutputUSD*float64(in.OutputTokens) + pointerValue(row.CacheReadUSD)*float64(in.CacheReadTokens) + pointerValue(row.CacheWriteUSD)*float64(in.CacheWriteTokens)) / 1_000_000
	case "per_request":
		if row.Unit == publicPriceUnitSecond || len(row.PerSecondUSD) > 0 {
			return nil, empty, fmt.Errorf("video estimates need duration and resolution; use per_second_usd in the pricebook")
		}
		if in.InputTokens != 0 || in.OutputTokens != 0 || in.CacheReadTokens != 0 || in.CacheWriteTokens != 0 {
			return nil, empty, fmt.Errorf("token counts do not apply to this fixed-price model")
		}
		count := in.Requests
		if count == 0 {
			count = 1
		}
		total = row.PerRequestUSD * float64(count) * float64(dto.DefaultImageCount(row.ModelName))
		unit = row.Unit
	default:
		return nil, empty, fmt.Errorf("unsupported USD price mode %q", row.Mode)
	}
	return nil, globalPublicEstimateOutput{PricingVersion: book.Version, ModelName: row.ModelName, Currency: "USD", TotalUSD: publicPricingRound(total), Unit: unit, PricingNote: row.PricingNote, Disclaimer: "Estimate from public USD rates. Actual usage and final charges are authoritative."}, nil
}
