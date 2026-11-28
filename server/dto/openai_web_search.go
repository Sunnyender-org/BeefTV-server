package dto

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

type OpenAIWebSearchSettings struct {
	SearchContextSize string `json:"search_context_size,omitempty"`
}

// OpenAIWebSearchRequest is the Codex standalone web-search request sent to
// /v1/alpha/search. The relay forwards the reusable raw body so fields added by
// newer Codex versions survive; this DTO only owns validation, model routing,
// token estimation, and per-call billing metadata.
type OpenAIWebSearchRequest struct {
	ID              string                   `json:"id,omitempty"`
	Model           string                   `json:"model"`
	Reasoning       json.RawMessage          `json:"reasoning,omitempty"`
	Input           json.RawMessage          `json:"input,omitempty"`
	Commands        json.RawMessage          `json:"commands,omitempty"`
	Settings        *OpenAIWebSearchSettings `json:"settings,omitempty"`
	MaxOutputTokens *uint                    `json:"max_output_tokens,omitempty"`
}

func (r *OpenAIWebSearchRequest) GetTokenCountMeta() *types.TokenCountMeta {
	texts := make([]string, 0, 2)
	if len(r.Input) > 0 {
		texts = append(texts, string(r.Input))
	}
	if len(r.Commands) > 0 {
		texts = append(texts, string(r.Commands))
	}
	return &types.TokenCountMeta{
		CombineText: strings.Join(texts, "\n"),
		MaxTokens:   int(lo.FromPtrOr(r.MaxOutputTokens, uint(0))),
		TokenType:   types.TokenTypeTokenizer,
	}
}

func (r *OpenAIWebSearchRequest) IsStream(*gin.Context) bool {
	return false
}

func (r *OpenAIWebSearchRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}

func (r *OpenAIWebSearchRequest) GetSearchContextSize() string {
	if r == nil || r.Settings == nil {
		return "medium"
	}
	size := strings.TrimSpace(r.Settings.SearchContextSize)
	if size == "" {
		return "medium"
	}
	return size
}

type OpenAIWebSearchResponse struct {
	EncryptedOutput *string `json:"encrypted_output,omitempty"`
	Output          string  `json:"output,omitempty"`
	Error           any     `json:"error,omitempty"`
}

func (r *OpenAIWebSearchResponse) GetOpenAIError() *types.OpenAIError {
	if r == nil {
		return nil
	}
	return GetOpenAIError(r.Error)
}
