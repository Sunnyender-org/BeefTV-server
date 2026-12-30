package kitbridge

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	kit "github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func WithID(out Output, id string) (Output, error) {
	var err error
	out.Data, err = sjson.SetBytes(out.Data, "id", id)
	return out, err
}

func IsTerminal(out Output, to types.RelayFormat) bool {
	switch to {
	case types.RelayFormatClaude:
		return out.Event == "message_delta" || out.Event == "message_stop"
	case types.RelayFormatOpenAIResponses:
		return out.Event == "response.completed" || out.Event == "response.incomplete" || out.Event == "response.failed"
	case types.RelayFormatOpenAI:
		for _, c := range gjson.GetBytes(out.Data, "choices").Array() {
			if c.Get("finish_reason").Type == gjson.String {
				return true
			}
		}
	case types.RelayFormatGemini:
		for _, c := range gjson.GetBytes(out.Data, "candidates").Array() {
			if c.Get("finishReason").String() != "" {
				return true
			}
		}
	}
	return false
}

func textPaths(out Output, to types.RelayFormat) []string {
	switch to {
	case types.RelayFormatOpenAI:
		return []string{"choices.0.delta.content", "choices.0.message.content"}
	case types.RelayFormatClaude:
		return []string{"delta.text", "content.0.text"}
	case types.RelayFormatGemini:
		return []string{"candidates.0.content.parts.0.text"}
	case types.RelayFormatOpenAIResponses:
		if out.Event == "response.output_text.delta" {
			return []string{"delta"}
		}
		return []string{"output.0.content.0.text", "response.output.0.content.0.text"}
	}
	return nil
}

func OutputText(out Output, to types.RelayFormat) string {
	var b strings.Builder
	// Collect all blocks for estimates, including tools and reasoning.
	var visit func(gjson.Result)
	visit = func(v gjson.Result) {
		if v.IsObject() {
			v.ForEach(func(k, x gjson.Result) bool {
				switch k.String() {
				case "text", "content", "arguments", "reasoning_content":
					if x.Type == gjson.String {
						b.WriteString(x.String())
						return true
					}
				}
				visit(x)
				return true
			})
		} else if v.IsArray() {
			v.ForEach(func(_, x gjson.Result) bool { visit(x); return true })
		}
	}
	visit(gjson.ParseBytes(out.Data))
	return b.String()
}

func PatchWarning(out Output, to types.RelayFormat, warning string, sent bool) (Output, error) {
	if warning == "" {
		return out, nil
	}
	// Responses terminals contain a complete output snapshot. Other stream
	// terminals are deltas and must not repeat the already emitted warning.
	if sent && (to != types.RelayFormatOpenAIResponses || !IsTerminal(out, to)) {
		return out, nil
	}
	for _, path := range textPaths(out, to) {
		v := gjson.GetBytes(out.Data, path)
		if v.Type != gjson.String {
			continue
		}
		var err error
		out.Data, err = sjson.SetBytes(out.Data, path, strings.TrimSpace(warning)+"\n\n"+v.String())
		return out, err
	}
	return out, nil
}

func PatchUsage(out Output, to types.RelayFormat, usage *dto.Usage) (Output, error) {
	input := usage.PromptTokens
	read, write := usage.PromptTokensDetails.CachedTokens, usage.PromptTokensDetails.GetCacheCreationTokens()
	if usage.UsageSemantic == "anthropic" {
		input += read + write
	}
	var wire any = usage
	path := "usage"
	switch to {
	case types.RelayFormatOpenAI:
		client := *usage
		client.PromptTokens, client.InputTokens = input, input
		client.TotalTokens = input + client.CompletionTokens
		wire = &client
	case types.RelayFormatOpenAIResponses:
		wire = map[string]any{"input_tokens": input, "output_tokens": usage.CompletionTokens, "total_tokens": input + usage.CompletionTokens, "input_tokens_details": usage.PromptTokensDetails, "output_tokens_details": usage.CompletionTokenDetails}
		if strings.HasPrefix(out.Event, "response.") {
			path = "response.usage"
		}
	case types.RelayFormatClaude:
		uncached := input - read - write
		if uncached < 0 {
			uncached = 0
		}
		cache5m, cache1h := kit.NormalizeCacheCreationSplit(write, usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens)
		wire = map[string]any{"input_tokens": uncached, "output_tokens": usage.CompletionTokens, "cache_read_input_tokens": read, "cache_creation_input_tokens": write, "cache_creation": map[string]int{"ephemeral_5m_input_tokens": cache5m, "ephemeral_1h_input_tokens": cache1h}}
		if out.Event == "message_start" {
			path = "message.usage"
		}
	case types.RelayFormatGemini:
		path = "usageMetadata"
		candidates := max(0, usage.CompletionTokens-usage.CompletionTokenDetails.ReasoningTokens)
		wire = map[string]any{"promptTokenCount": input, "candidatesTokenCount": candidates, "thoughtsTokenCount": usage.CompletionTokenDetails.ReasoningTokens, "totalTokenCount": input + usage.CompletionTokens, "cachedContentTokenCount": read}
	}
	b, err := common.Marshal(wire)
	if err != nil {
		return out, err
	}
	// Preserve provider detail keys while updating the canonical counters.
	gjson.ParseBytes(b).ForEach(func(k, v gjson.Result) bool {
		out.Data, err = sjson.SetRawBytes(out.Data, path+"."+k.String(), []byte(v.Raw))
		return err == nil
	})
	return out, err
}

// PatchObservedUsage refreshes existing usage fields after the final upstream
// counters arrive. It does not add usage to events that have none.
func PatchObservedUsage(out Output, to types.RelayFormat, usage *dto.Usage) (Output, error) {
	return patchWireUsage(out, to, usage)
}

func patchWireUsage(out Output, to types.RelayFormat, usage *dto.Usage) (Output, error) {
	var err error
	for _, path := range []string{"usage.billing_usage", "message.usage.billing_usage", "response.usage.billing_usage", "usageMetadata.billing_usage"} {
		out.Data, err = sjson.DeleteBytes(out.Data, path)
		if err != nil {
			return out, err
		}
	}
	if usage != nil {
		for _, path := range []string{"usage", "message.usage", "response.usage", "usageMetadata"} {
			if !gjson.GetBytes(out.Data, path).Exists() {
				continue
			}
			out, err = PatchUsage(out, to, usage)
			if err != nil {
				return out, err
			}
			break
		}
	}
	return out, err
}
