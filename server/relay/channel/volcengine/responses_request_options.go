package volcengine

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// These rules apply only to ordinary Ark Responses. They are backed by
// exact-channel probes, not by absence from an SDK schema. Do not silently
// discard conversation content, requested tools, or context-management policy.
func normalizeOrdinaryArkRequestOptions(request *dto.OpenAIResponsesRequest) error {
	for _, option := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"conversation (use input or previous_response_id)", request.Conversation},
		{"prompt (expand the prompt into input/instructions)", request.Prompt},
		{"moderation", request.Moderation},
		{"preset", request.Preset},
		{"enable_thinking (use reasoning.effort)", request.EnableThinking},
		{"thinking_budget (use reasoning.effort)", request.ThinkingBudget},
	} {
		if hasArkOption(option.raw) {
			return unsupportedOrdinaryArkOption(option.name)
		}
	}
	if request.Generate != nil && !*request.Generate {
		return unsupportedOrdinaryArkOption("generate=false (prewarming)")
	}
	request.Generate = nil // true is the ordinary HTTP generation default.
	if request.TopLogProbs != nil && *request.TopLogProbs != 0 {
		return unsupportedOrdinaryArkOption("top_logprobs")
	}
	request.TopLogProbs = nil
	if hasArkOption(request.Truncation) {
		var value string
		if err := common.Unmarshal(request.Truncation, &value); err != nil || value != "disabled" {
			return unsupportedOrdinaryArkOption("truncation (only disabled is supported)")
		}
	}
	request.Truncation = nil
	if raw := bytes.TrimSpace(request.ContextManagement); len(raw) > 0 && raw[0] == '[' {
		var edits []json.RawMessage
		if err := common.Unmarshal(raw, &edits); err != nil || len(edits) != 0 {
			return unsupportedOrdinaryArkOption("OpenAI context_management array (Ark uses its native edits object)")
		}
		request.ContextManagement = nil
	}
	if hasArkOption(request.Include) {
		var includes []string
		if err := common.Unmarshal(request.Include, &includes); err != nil {
			return err
		}
		for _, include := range includes {
			if include == "message.output_text.logprobs" {
				return unsupportedOrdinaryArkOption("include=message.output_text.logprobs")
			}
		}
	}
	// Client attribution and cache preferences are advisory. Ark's supported
	// prompt_cache_key, store, safety_identifier and native context policy remain.
	request.Metadata = nil
	request.User = nil
	request.PromptCacheRetention = nil
	request.PromptCacheOptions = nil
	if hasArkOption(request.Text) {
		var text map[string]json.RawMessage
		if err := common.Unmarshal(request.Text, &text); err != nil {
			return err
		}
		if _, exists := text["verbosity"]; exists {
			delete(text, "verbosity")
			request.Text = nil
			if len(text) > 0 {
				encoded, err := common.Marshal(text)
				if err != nil {
					return err
				}
				request.Text = encoded
			}
		}
	}
	return nil
}

func normalizeOrdinaryArkToolOptions(tool map[string]json.RawMessage, toolType string) error {
	if toolType == "function" || toolType == "" {
		if raw, exists := tool["async"]; exists {
			var async bool
			if err := common.Unmarshal(raw, &async); err != nil || async {
				return unsupportedOrdinaryArkOption("function tool async=true")
			}
			delete(tool, "async") // false is synchronous execution, Ark's default.
		}
		delete(tool, "defer_loading") // Supply the same function eagerly.
	}
	if toolType == "web_search" {
		if hasArkOption(tool["filters"]) {
			return unsupportedOrdinaryArkOption("web_search.filters")
		}
		delete(tool, "search_context_size")
	}
	return nil
}

func hasArkOption(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

func unsupportedOrdinaryArkOption(field string) error {
	return newOrdinaryArkUnsupportedToolChoiceError(fmt.Sprintf("Volcengine Ark Responses does not support %s", field))
}
