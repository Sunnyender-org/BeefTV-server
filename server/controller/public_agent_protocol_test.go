package controller

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func TestBuildPublicAPICatalogAdvertisesCanonicalContracts(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test/")

	catalog := BuildPublicAPICatalog()

	require.Len(t, catalog.Linkset, 1)
	entry := catalog.Linkset[0]
	require.Equal(t, "https://example.test", entry.Anchor)
	require.Equal(t, "https://example.test/openapi.json", entry.ServiceDesc[0].Href)
	require.Equal(t, "application/json", entry.ServiceDesc[0].Type)
	require.Equal(t, "https://example.test/docs/onboarding", entry.ServiceDoc[0].Href)
	require.Equal(t, "https://example.test/api/status", entry.Status[0].Href)
}

func TestBuildPublicMCPServerCardDescribesPublicReadOnlyTransport(t *testing.T) {
	t.Setenv("PUBLIC_DISCOVERY_SITE_ORIGIN", "https://example.test/")

	card := BuildPublicMCPServerCard()

	require.Equal(t, "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json", card.Schema)
	require.Equal(t, "com.beefapi/public", card.Name)
	require.Equal(t, "BeefAPI Public", card.Title)
	require.Equal(t, "https://example.test/mcp", card.Remotes[0].URL)
	require.Equal(t, "streamable-http", card.Remotes[0].Type)
	require.Contains(t, card.Remotes[0].SupportedProtocolVersions, "2025-06-18")
}

func TestPublicMCPListsAndCallsReadOnlyPricingTools(t *testing.T) {
	originalBuilder := publicPricingSnapshotBuilder
	publicPricingSnapshotBuilder = func(time.Time) PublicPricingSnapshot {
		return publicMCPTestSnapshot()
	}
	t.Cleanup(func() { publicPricingSnapshotBuilder = originalBuilder })

	httpServer := httptest.NewServer(NewPublicMCPHandler())
	t.Cleanup(httpServer.Close)

	client := mcp.NewClient(&mcp.Implementation{Name: "beefapi-test", Version: "1.0.0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: httpServer.URL}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, session.Close()) })

	listed, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	toolNames := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		toolNames = append(toolNames, tool.Name)
		if tool.Name == "compare_groups" {
			schema, ok := tool.InputSchema.(map[string]any)
			require.True(t, ok)
			properties, ok := schema["properties"].(map[string]any)
			require.True(t, ok)
			require.NotContains(t, properties, "group")
		}
	}
	sort.Strings(toolNames)
	require.Equal(t, []string{
		"check_public_service_status",
		"compare_groups",
		"estimate_request_cost",
		"get_integration_guide",
		"get_model_pricing",
		"search_models",
	}, toolNames)

	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "estimate_request_cost",
		Arguments: map[string]any{
			"model_name":          "claude-fable-5",
			"group":               "claude max",
			"input_tokens":        1_000_000,
			"output_tokens":       500_000,
			"image_input_tokens":  1_000_000,
			"audio_input_tokens":  1_000_000,
			"audio_output_tokens": 500_000,
		},
	})
	require.NoError(t, err)
	require.False(t, result.IsError)
	require.NotEmpty(t, result.Content)
	text, ok := result.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	require.Contains(t, text.Text, `"total_cny":223.75`)
	require.Contains(t, text.Text, `"total_usd":31.612633`)
}

func TestPublicMCPRejectsOversizedRequestBody(t *testing.T) {
	handler := NewPublicMCPHandler()
	body := bytes.Repeat([]byte("x"), PublicMCPMaxRequestBodyBytes+1)
	request := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, request)

	require.NotEqual(t, http.StatusOK, recorder.Code)
}

func publicMCPTestSnapshot() PublicPricingSnapshot {
	return PublicPricingSnapshot{
		SchemaVersion:  PublicPricingSnapshotSchemaVersion,
		Kind:           PublicPricingSnapshotKind,
		GeneratedAt:    "2026-07-11T00:00:00Z",
		PricingVersion: "sha256:test",
		Currency: PublicPricingCurrency{
			PrimaryCurrency:   "CNY",
			SecondaryCurrency: "USD",
		},
		PublicGroups: map[string]string{
			"claude max": "Latest Claude models",
		},
		Models: []PublicPricingModel{
			{
				ModelName:      "claude-fable-5",
				Description:    "Test model",
				EnableGroups:   []string{"claude max"},
				QuotaTypeLabel: "token_ratio",
				PriceEstimates: []PublicModelPriceEstimate{
					{
						Group:          "claude max",
						BillingMode:    "token_ratio",
						Unit:           "per_1m_tokens",
						InputCNY:       float64Ptr(22.5),
						InputUSD:       float64Ptr(3.317895),
						OutputCNY:      float64Ptr(112.5),
						OutputUSD:      float64Ptr(16.589475),
						ImageInputCNY:  float64Ptr(45),
						ImageInputUSD:  float64Ptr(6),
						AudioInputCNY:  float64Ptr(50),
						AudioInputUSD:  float64Ptr(7),
						AudioOutputCNY: float64Ptr(100),
						AudioOutputUSD: float64Ptr(14),
					},
				},
			},
		},
		CanonicalURLs: PublicPricingCanonicalURLs{
			PricingJSON:      "https://example.test/pricing.json",
			PublicPricingAPI: "https://example.test/api/public/pricing",
		},
	}
}

func float64Ptr(value float64) *float64 {
	return &value
}
