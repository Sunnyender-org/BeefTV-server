package claude

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestClaudeModernThinkingChatAndResponses(t *testing.T) {
	for _, model := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-opus-5", "claude-opus-4-7", "claude-opus-4-8"} {
		for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
			t.Run(model+"/"+effort, func(t *testing.T) {
				chat := dto.GeneralOpenAIRequest{Model: model, ReasoningEffort: effort, Temperature: common.GetPointer(0.7), TopP: common.GetPointer(0.9), Messages: []dto.Message{{Role: "user", Content: "hello"}}}
				got, err := RequestOpenAI2ClaudeMessage(nil, chat)
				require.NoError(t, err)
				require.Equal(t, "adaptive", got.Thinking.Type)
				require.Nil(t, got.Thinking.BudgetTokens)
				require.Equal(t, effort, got.GetEfforts())
				require.Nil(t, got.Temperature)
				require.Nil(t, got.TopP)
				var responses dto.OpenAIResponsesRequest
				raw, err := common.Marshal(map[string]any{"model": model, "input": "hello", "reasoning": map[string]any{"effort": effort}})
				require.NoError(t, err)
				require.NoError(t, common.Unmarshal(raw, &responses))
				got, err = RequestResponses2ClaudeMessage(nil, responses)
				require.NoError(t, err)
				require.Equal(t, "adaptive", got.Thinking.Type)
				require.Nil(t, got.Thinking.BudgetTokens)
				require.Equal(t, effort, got.GetEfforts())
			})
		}
	}
}

func TestClaudeModernNativeThinkingPreservesIntent(t *testing.T) {
	for _, tc := range []struct{ name, thinking, output, wantType, wantEffort string }{
		{"adaptive", "{\"type\":\"adaptive\",\"display\":\"summarized\"}", "{\"effort\":\"xhigh\",\"format\":{\"type\":\"json_schema\"}}", "adaptive", "xhigh"},
		{"manual", "{\"type\":\"enabled\",\"budget_tokens\":4096}", "{}", "adaptive", "medium"},
		{"explicit effort", "{\"type\":\"enabled\",\"budget_tokens\":4096}", "{\"effort\":\"max\"}", "adaptive", "max"},
		{"disabled", "{\"type\":\"disabled\"}", "{}", "disabled", ""},
		{"omitted", "null", "{}", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req dto.ClaudeRequest
			require.NoError(t, common.UnmarshalJsonStr(`{"model":"claude-opus-5-5","temperature":0.7,"top_p":0.9,"top_k":20,"thinking":`+tc.thinking+`,"output_config":`+tc.output+`}`, &req))
			_, err := (&Adaptor{}).ConvertClaudeRequest(nil, nil, &req)
			require.NoError(t, err)
			if tc.wantType == "" {
				require.Nil(t, req.Thinking)
			} else {
				require.Equal(t, tc.wantType, req.Thinking.Type)
				require.Nil(t, req.Thinking.BudgetTokens)
			}
			require.Equal(t, tc.wantEffort, req.GetEfforts())
			// Modern models reject sampling overrides even when thinking is omitted.
			require.Nil(t, req.Temperature)
			require.Nil(t, req.TopP)
			require.Nil(t, req.TopK)
			if tc.name == "adaptive" {
				require.Equal(t, "summarized", req.Thinking.Display)
				require.JSONEq(t, tc.output, string(req.OutputConfig))
			}
		})
	}
}

func TestClaudeThinkingOlderModelsKeepManualBudget(t *testing.T) {
	for _, model := range []string{"claude-sonnet-4-5", "claude-opus-4-5", "provider-custom-model"} {
		got, err := RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: model, ReasoningEffort: "medium"})
		require.NoError(t, err)
		require.Equal(t, "enabled", got.Thinking.Type)
		require.Equal(t, 2048, *got.Thinking.BudgetTokens)
	}
	for _, model := range []string{"claude-opus-4-6", "claude-sonnet-4-6"} {
		req := dto.ClaudeRequest{Model: model, Thinking: &dto.Thinking{Type: "enabled", BudgetTokens: common.GetPointer(4096)}}
		_, err := (&Adaptor{}).ConvertClaudeRequest(nil, nil, &req)
		require.NoError(t, err)
		require.Equal(t, "enabled", req.Thinking.Type)
		require.Equal(t, 4096, *req.Thinking.BudgetTokens)
	}
}

func TestClaudeModernThinkingAliasesAndOmission(t *testing.T) {
	got, err := RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5-high", ReasoningEffort: "medium"})
	require.NoError(t, err)
	require.Equal(t, "claude-opus-5-5", got.Model)
	require.Equal(t, "adaptive", got.Thinking.Type)
	require.Equal(t, "medium", got.GetEfforts())
	got, err = RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5"})
	require.NoError(t, err)
	require.Nil(t, got.Thinking)
	got, err = RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", ReasoningEffort: "none"})
	require.NoError(t, err)
	require.Equal(t, "disabled", got.Thinking.Type)
	got, err = RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", ReasoningEffort: "minimal"})
	require.NoError(t, err)
	require.Equal(t, "low", got.GetEfforts())
}

func TestClaudeModernManualBudgetBoundaries(t *testing.T) {
	for _, tc := range []struct {
		budget int
		effort string
	}{{1024, "low"}, {1025, "medium"}, {8192, "medium"}, {8193, "high"}} {
		req := dto.ClaudeRequest{Model: "claude-opus-5-5", Thinking: &dto.Thinking{Type: "enabled", BudgetTokens: common.GetPointer(tc.budget)}, OutputConfig: []byte(`{"format":{"type":"json_schema"}}`)}
		require.NoError(t, normalizeClaudeThinking(&req))
		require.Equal(t, tc.effort, req.GetEfforts())
		require.Nil(t, req.Thinking.BudgetTokens)
		require.Contains(t, string(req.OutputConfig), `"format"`)
	}
	for _, budget := range []int{0, -1} {
		req := dto.ClaudeRequest{Model: "claude-opus-5-5", Thinking: &dto.Thinking{Type: "enabled", BudgetTokens: common.GetPointer(budget)}}
		require.Error(t, normalizeClaudeThinking(&req), "invalid explicit budgets must not silently enable high effort")
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		got, err := RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5-" + effort})
		require.NoError(t, err)
		require.Equal(t, "claude-opus-5-5", got.Model)
		require.Equal(t, effort, got.GetEfforts())
	}
	got, err := RequestOpenAI2ClaudeMessage(nil, dto.GeneralOpenAIRequest{Model: "claude-opus-5-5", ReasoningEffort: "max", Reasoning: []byte(`{"max_tokens":1024}`)})
	require.NoError(t, err)
	require.Equal(t, "low", got.GetEfforts(), "retain numeric budget precedence")
}
