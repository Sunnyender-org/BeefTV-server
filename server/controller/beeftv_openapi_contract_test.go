package controller

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

type beeftvOpenAPIDocument struct {
	OpenAPI    string                    `json:"openapi"`
	Servers    []struct{ URL string }    `json:"servers"`
	Paths      map[string]map[string]any `json:"paths"`
	Components struct {
		Schemas map[string]beeftvOpenAPISchema `json:"schemas"`
	} `json:"components"`
}

type beeftvOpenAPISchema struct {
	Properties map[string]any `json:"properties"`
	AllOf      []struct {
		Ref        string         `json:"$ref"`
		Properties map[string]any `json:"properties"`
	} `json:"allOf"`
}

func collectBeefTVStructJSONTags(t reflect.Type) []string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var tags []string
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.Anonymous {
			tags = append(tags, collectBeefTVStructJSONTags(field.Type)...)
			continue
		}
		if field.PkgPath != "" {
			continue
		}
		tag := field.Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name != "" {
			tags = append(tags, name)
		}
	}
	return tags
}

func collectBeefTVSchemaProperties(doc beeftvOpenAPIDocument, schemaName string) map[string]bool {
	out := map[string]bool{}
	var visit func(name string)
	visit = func(name string) {
		schema, ok := doc.Components.Schemas[name]
		if !ok {
			return
		}
		for k := range schema.Properties {
			out[k] = true
		}
		for _, sub := range schema.AllOf {
			for k := range sub.Properties {
				out[k] = true
			}
			if strings.HasPrefix(sub.Ref, "#/components/schemas/") {
				visit(strings.TrimPrefix(sub.Ref, "#/components/schemas/"))
			}
		}
	}
	visit(schemaName)
	return out
}

func TestBeefTVOpenAPIContract(t *testing.T) {
	specPath := filepath.Join("..", "..", "docs-site", "public", "openapi.json")
	if _, err := os.Stat(specPath); os.IsNotExist(err) {
		specPath = filepath.Join("..", "openapi.json")
	}
	raw, err := os.ReadFile(specPath)
	require.NoError(t, err, "BeefTV OpenAPI spec must exist at %s", specPath)

	lower := strings.ToLower(string(raw))
	require.NotContains(t, lower, "beefapi", "BeefTV OpenAPI spec must not contain internal brand substrings")

	var doc beeftvOpenAPIDocument
	require.NoError(t, common.Unmarshal(raw, &doc))
	require.Equal(t, "3.1.0", doc.OpenAPI)
	require.Len(t, doc.Servers, 1)
	require.Equal(t, "https://beeftv.cn", doc.Servers[0].URL)
	require.NotContains(t, lower, "beeftv.app", "BeefTV OpenAPI spec must use https://beeftv.cn only")

	expectedEndpoints := map[string][]string{
		"/v1/media/tasks":                   {"post"},
		"/v1/media/tasks/{task_ref}":        {"get"},
		"/v1/media/tasks/{task_ref}/cancel": {"post"},
		"/v1/media/uploads":                 {"post"},
		"/v1/media/uploads/complete":        {"post"},
		"/v1/models":                        {"get"},
		"/v1/pricing/estimate":              {"post"},
		"/v1/balance":                       {"get"},
		"/v1/usage":                         {"get"},
		"/v1/usage/requests":                {"get"},
		"/v1/chat/completions":              {"post"},
		"/v1/responses":                     {"post"},
		"/v1/messages":                      {"post"},
		"/v1/images/generations":            {"post"},
		"/v1/images/edits":                  {"post"},
		"/v1/videos":                        {"post"},
		"/v1/videos/{task_id}":              {"get"},
		"/v1/videos/{task_id}/content":      {"get"},
		"/v1/audio/speech":                  {"post"},
		"/v1/audio/transcriptions":          {"post"},
		"/v1/3d/capabilities":               {"get"},
		"/v1/3d/tasks":                      {"post"},
		"/v1/3d/tasks/{task_id}":            {"get"},
		"/v1/3d/tasks/{task_id}/content":    {"get"},
		"/v1/tools/search":                  {"post"},
		"/v1/tools/fetch":                   {"post"},
	}
	require.Len(t, doc.Paths, len(expectedEndpoints))
	for p, methods := range expectedEndpoints {
		pathItem, ok := doc.Paths[p]
		require.True(t, ok, "missing path %s in BeefTV OpenAPI spec", p)
		for _, m := range methods {
			_, hasMethod := pathItem[m]
			require.True(t, hasMethod, "missing method %s on path %s", m, p)
		}
	}

	dtoContracts := []struct {
		schemaName string
		typ        reflect.Type
	}{
		{"MediaTaskRequest", reflect.TypeOf(dto.MediaTaskRequest{})},
		{"MediaTaskWebhook", reflect.TypeOf(dto.MediaTaskWebhook{})},
		{"MediaTaskWebhookEvent", reflect.TypeOf(dto.MediaTaskWebhookEvent{})},
		{"MediaTaskInput", reflect.TypeOf(dto.MediaTaskInput{})},
		{"MediaReference", reflect.TypeOf(dto.MediaReference{})},
		{"MediaTaskProjection", reflect.TypeOf(dto.MediaTaskProjection{})},
		{"MediaTaskOutput", reflect.TypeOf(dto.MediaTaskOutput{})},
		{"MediaTaskError", reflect.TypeOf(dto.MediaTaskError{})},
		{"MediaResultReceipt", reflect.TypeOf(dto.MediaResultReceipt{})},
		{"KeyBalanceSummary", reflect.TypeOf(model.KeyBalanceSummary{})},
		{"KeyBalanceWallet", reflect.TypeOf(model.KeyBalanceWallet{})},
		{"KeyBalanceToken", reflect.TypeOf(model.KeyBalanceToken{})},
		{"KeyUsageRecord", reflect.TypeOf(model.KeyUsageRecord{})},
		{"KeyUsageSummary", reflect.TypeOf(model.KeyUsageSummary{})},
		{"KeyUsageBucket", reflect.TypeOf(model.KeyUsageBucket{})},
		{"PricingEstimateRequest", reflect.TypeOf(PricingEstimateRequest{})},
		{"PricingEstimateTarget", reflect.TypeOf(PricingEstimateTarget{})},
		{"PricingEstimateItem", reflect.TypeOf(PricingEstimateItem{})},
		{"PricingEstimateSummary", reflect.TypeOf(PricingEstimateSummary{})},
		{"PricingEstimateResponse", reflect.TypeOf(PricingEstimateResponse{})},
		{"MediaUploadRequest", reflect.TypeOf(service.VideoReferenceUploadRequest{})},
		{"MediaUploadSession", reflect.TypeOf(service.VideoReferenceUploadSession{})},
		{"MediaUploadCompleteRequest", reflect.TypeOf(service.VideoReferenceCompleteRequest{})},
		{"MediaUploadCompleteResult", reflect.TypeOf(service.VideoReferenceCompleteResult{})},
		{"WebToolSearchRequest", reflect.TypeOf(service.WebToolSearchRequest{})},
		{"WebToolSearchItem", reflect.TypeOf(service.WebToolSearchItem{})},
		{"WebToolSearchResponse", reflect.TypeOf(service.WebToolSearchResponse{})},
		{"WebToolFetchRequest", reflect.TypeOf(service.WebToolFetchRequest{})},
		{"WebToolFetchResponse", reflect.TypeOf(service.WebToolFetchResponse{})},
	}

	for _, contract := range dtoContracts {
		props := collectBeefTVSchemaProperties(doc, contract.schemaName)
		require.NotEmpty(t, props, "schema %s missing or empty in BeefTV OpenAPI spec", contract.schemaName)
		goFields := map[string]bool{}
		for _, field := range collectBeefTVStructJSONTags(contract.typ) {
			goFields[field] = true
			require.True(t, props[field], "schema %s missing JSON field %q from Go DTO %s", contract.schemaName, field, contract.typ.Name())
		}
		for prop := range props {
			require.True(t, goFields[prop], "schema %s documents extra property %q not present on Go DTO %s", contract.schemaName, prop, contract.typ.Name())
		}
	}

	audioGoFields := map[string]bool{}
	for _, field := range collectBeefTVStructJSONTags(reflect.TypeOf(dto.AudioRequest{})) {
		audioGoFields[field] = true
	}
	audioProps := collectBeefTVSchemaProperties(doc, "AudioSpeechRequest")
	require.NotEmpty(t, audioProps, "AudioSpeechRequest schema missing")
	for prop := range audioProps {
		require.True(t, audioGoFields[prop], "AudioSpeechRequest documents non-existent top-level field %q", prop)
	}
	require.True(t, audioProps["metadata"], "AudioSpeechRequest must document metadata")
	require.False(t, audioProps["emotion"], "AudioSpeechRequest must not put emotion at top level")
	require.False(t, audioProps["lyrics"], "AudioSpeechRequest must not put lyrics at top level")

	imgItemProps := collectBeefTVSchemaProperties(doc, "ImageDataItem")
	for _, field := range []string{"url", "size", "output_format", "background", "z_index", "bounding_box", "name", "description"} {
		require.True(t, imgItemProps[field], "ImageDataItem schema missing field %q", field)
	}
	bboxProps := collectBeefTVSchemaProperties(doc, "ImageBoundingBox")
	require.True(t, bboxProps["absolute"], "ImageBoundingBox missing absolute")
	require.True(t, bboxProps["normalized"], "ImageBoundingBox missing normalized")
}
