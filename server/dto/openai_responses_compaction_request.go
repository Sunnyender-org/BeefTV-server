package dto

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type OpenAIResponsesCompactionRequest struct {
	Model              string          `json:"model"`
	Input              json.RawMessage `json:"input,omitempty"`
	ClientMetadata     json.RawMessage `json:"client_metadata,omitempty"`
	Instructions       json.RawMessage `json:"instructions,omitempty"`
	Tools              json.RawMessage `json:"tools,omitempty"`
	ParallelToolCalls  json.RawMessage `json:"parallel_tool_calls,omitempty"`
	Reasoning          *Reasoning      `json:"reasoning,omitempty"`
	ServiceTier        *string         `json:"service_tier,omitempty"`
	Text               json.RawMessage `json:"text,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	PromptCacheKey     json.RawMessage `json:"prompt_cache_key,omitempty"`
}

func (r *OpenAIResponsesCompactionRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var parts []string
	inputMeta := (&OpenAIResponsesRequest{Input: r.Input}).GetTokenCountMeta()
	if len(r.Instructions) > 0 {
		parts = append(parts, string(r.Instructions))
	}
	if inputMeta.CombineText != "" {
		parts = append(parts, inputMeta.CombineText)
	}
	if len(r.Tools) > 0 {
		parts = append(parts, string(r.Tools))
	}
	if len(r.Text) > 0 {
		parts = append(parts, string(r.Text))
	}
	return &types.TokenCountMeta{
		CombineText: strings.Join(parts, "\n"),
		Files:       inputMeta.Files,
	}
}

func (r *OpenAIResponsesCompactionRequest) IsStream(c *gin.Context) bool {
	return false
}

func (r *OpenAIResponsesCompactionRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}
