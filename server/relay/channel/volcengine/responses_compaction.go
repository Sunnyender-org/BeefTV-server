package volcengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// Codex remote compaction v2 is a Codex-backend contract. Ark's Responses
// surface has no equivalent: it rejects the transport-only `compaction_trigger`
// input item with `InvalidParameter: unknown type: compaction_trigger`
// (production channel 286, 2026-09-18), and rejects a replayed `compaction`
// item the same way. BeefAPI therefore serves the compaction turn itself as one
// unary Ark summarization request and synthesizes the lifecycle Codex validates:
// exactly one `compaction` output item before `response.completed`.
const (
	arkCompactionSummaryPrefix  = "Conversation summary:\n"
	arkCompactionMissingSummary = "compaction response contained no summary text"

	arkResponsesCompactionKeepAliveContextKey = "volcengine_responses_compaction_keepalive"
)

// applyArkResponsesCompactionRequest narrows a Codex compaction turn to the one
// unary call Ark can serve. The trigger item is already gone by this point
// (claude.PrepareResponsesRemoteCompactionV2 removed it), so this only shapes
// the remaining request: no tools, no continuation, no streaming.
func applyArkResponsesCompactionRequest(request *dto.OpenAIResponsesRequest) error {
	if request == nil {
		return nil
	}
	stream := false
	request.Stream = &stream
	request.StreamOptions = nil
	request.Tools = nil
	request.ToolChoice = nil
	request.ParallelToolCalls = nil
	// A compaction turn is self-contained: the trigger carries the full history
	// inline, so continuing a stored response would duplicate context.
	request.PreviousResponseID = ""

	input, err := appendArkResponsesCompactionInstruction(request.Input)
	if err != nil {
		return err
	}
	request.Input = input
	return nil
}

// applyArkResponsesCompactionKeepAlive starts the downstream ping keep-alive
// used while the unary summary is in flight. Codex streams the compaction turn,
// so a silent upstream call must not look like a dead connection.
func applyArkResponsesCompactionKeepAlive(c *gin.Context, info *relaycommon.RelayInfo) context.CancelFunc {
	if !claude.IsResponsesRemoteCompactionV2(c) || info == nil || !info.ClientWantsStream {
		return nil
	}
	return channel.StartDownstreamStreamingKeepAlive(c, info)
}

// storeArkResponsesCompactionKeepAlive hands the keep-alive to DoResponse,
// which owns the window between "request dispatched" and "summary parsed".
func storeArkResponsesCompactionKeepAlive(c *gin.Context, stop context.CancelFunc) {
	if c == nil || stop == nil {
		return
	}
	c.Set(arkResponsesCompactionKeepAliveContextKey, stop)
}

func consumeArkResponsesCompactionKeepAlive(c *gin.Context) context.CancelFunc {
	if c == nil {
		return nil
	}
	value, ok := c.Get(arkResponsesCompactionKeepAliveContextKey)
	if !ok {
		return nil
	}
	c.Set(arkResponsesCompactionKeepAliveContextKey, nil)
	stop, _ := value.(context.CancelFunc)
	return stop
}

// appendArkResponsesCompactionInstruction appends the summarization instruction
// to the last user message, mirroring the Claude/Kiro compatibility paths, and
// appends a dedicated user item when the history does not end with one.
func appendArkResponsesCompactionInstruction(input json.RawMessage) (json.RawMessage, error) {
	instruction := claude.ResponsesCompactionInstruction
	switch common.GetJsonType(input) {
	case "unknown":
		return arkResponsesCompactionUserItem(instruction)
	case "string":
		var text string
		if err := common.Unmarshal(input, &text); err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses input string: %w", err)
		}
		return common.Marshal(joinArkCompactionText(text, instruction))
	case "array":
		var items []json.RawMessage
		if err := common.Unmarshal(input, &items); err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses input items: %w", err)
		}
		applied := false
		if len(items) > 0 {
			updated, ok, err := appendArkCompactionInstructionToUserItem(items[len(items)-1], instruction)
			if err != nil {
				return nil, err
			}
			if ok {
				items[len(items)-1] = updated
				applied = true
			}
		}
		if !applied {
			item, err := arkResponsesCompactionUserItem(instruction)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return common.Marshal(items)
	default:
		// Not a shape this compatibility layer owns; leave it for the ordinary
		// conversion so the client still receives its normal validation error.
		return input, nil
	}
}

func appendArkCompactionInstructionToUserItem(raw json.RawMessage, instruction string) (json.RawMessage, bool, error) {
	var item map[string]json.RawMessage
	if err := common.Unmarshal(raw, &item); err != nil {
		return raw, false, nil
	}
	itemType, err := decodeJSONStringField(item, "type")
	if err != nil {
		return nil, false, err
	}
	if itemType != "" && itemType != "message" {
		return raw, false, nil
	}
	role, err := decodeJSONStringField(item, "role")
	if err != nil {
		return nil, false, err
	}
	if role != "user" {
		return raw, false, nil
	}

	content := bytes.TrimSpace(item["content"])
	switch {
	case len(content) == 0 || bytes.Equal(content, []byte("null")):
		encoded, err := arkCompactionInstructionContent(instruction)
		if err != nil {
			return nil, false, err
		}
		item["content"] = encoded
	case content[0] == '"':
		var text string
		if err := common.Unmarshal(content, &text); err != nil {
			return nil, false, fmt.Errorf("decode Volcengine Responses message content: %w", err)
		}
		encoded, err := common.Marshal(joinArkCompactionText(text, instruction))
		if err != nil {
			return nil, false, err
		}
		item["content"] = encoded
	case content[0] == '[':
		var parts []json.RawMessage
		if err := common.Unmarshal(content, &parts); err != nil {
			return nil, false, fmt.Errorf("decode Volcengine Responses message parts: %w", err)
		}
		part, err := common.Marshal(map[string]string{"type": "input_text", "text": instruction})
		if err != nil {
			return nil, false, err
		}
		parts = append(parts, part)
		encoded, err := common.Marshal(parts)
		if err != nil {
			return nil, false, err
		}
		item["content"] = encoded
	default:
		return raw, false, nil
	}

	encoded, err := common.Marshal(item)
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

func arkResponsesCompactionUserItem(text string) (json.RawMessage, error) {
	content, err := arkCompactionInstructionContent(text)
	if err != nil {
		return nil, err
	}
	item, err := common.Marshal(map[string]json.RawMessage{
		"type":    json.RawMessage(`"message"`),
		"role":    json.RawMessage(`"user"`),
		"content": content,
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

// arkCompactionInstructionContent renders the canonical Responses content array
// so the synthesized message matches the shape Codex sends.
func arkCompactionInstructionContent(text string) (json.RawMessage, error) {
	part, err := common.Marshal(map[string]string{"type": "input_text", "text": text})
	if err != nil {
		return nil, err
	}
	content, err := common.Marshal([]json.RawMessage{part})
	if err != nil {
		return nil, err
	}
	return content, nil
}

func joinArkCompactionText(existing string, instruction string) string {
	existing = strings.TrimSpace(existing)
	if existing == "" {
		return instruction
	}
	return existing + "\n\n" + instruction
}

// arkResponsesCompactionReplay rewrites a replayed Codex compaction item into
// the only Ark-acceptable equivalent, a user message carrying the summary, and
// drops the transport-only trigger. handled=false leaves the item untouched.
func arkResponsesCompactionReplay(item map[string]json.RawMessage, itemType string) (replacement json.RawMessage, drop bool, handled bool, err error) {
	switch itemType {
	case "compaction_trigger":
		return nil, true, true, nil
	case "compaction", "compaction_summary":
		summary := ""
		for _, field := range []string{"encrypted_content", "summary", "content"} {
			if raw, ok := item[field]; ok {
				if text := arkCompactionTextFromJSON(raw); text != "" {
					summary = text
					break
				}
			}
		}
		if summary == "" {
			// Nothing to replay; an empty compaction item carries no context.
			return nil, true, true, nil
		}
		message, err := arkResponsesCompactionUserItem(arkCompactionSummaryPrefix + summary)
		if err != nil {
			return nil, false, true, err
		}
		return message, false, true, nil
	default:
		return nil, false, false, nil
	}
}

// arkCompactionTextFromJSON reads summary text from the shapes a compaction item
// may carry: a plain string, a summary part array, or an object with text.
func arkCompactionTextFromJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var text string
		if err := common.Unmarshal(trimmed, &text); err != nil {
			return ""
		}
		return strings.TrimSpace(text)
	case '[':
		var parts []json.RawMessage
		if err := common.Unmarshal(trimmed, &parts); err != nil {
			return ""
		}
		texts := make([]string, 0, len(parts))
		for _, part := range parts {
			if text := arkCompactionTextFromJSON(part); text != "" {
				texts = append(texts, text)
			}
		}
		return strings.Join(texts, "\n")
	case '{':
		var obj map[string]json.RawMessage
		if err := common.Unmarshal(trimmed, &obj); err != nil {
			return ""
		}
		for _, field := range []string{"text", "summary", "content"} {
			if value, ok := obj[field]; ok {
				if text := arkCompactionTextFromJSON(value); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

type arkResponsesCompactionResult struct {
	id      string
	model   string
	summary string
	usage   *dto.Usage
}

func readArkResponsesCompactionResult(resp *http.Response, info *relaycommon.RelayInfo) (*arkResponsesCompactionResult, *types.NewAPIError) {
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeReadResponseBodyFailed)
	}
	var parsed dto.OpenAIResponsesResponse
	if err := common.Unmarshal(body, &parsed); err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if openAIErr := parsed.GetOpenAIError(); openAIErr != nil && openAIErr.Type != "" {
		return nil, types.WithOpenAIError(*openAIErr, resp.StatusCode)
	}

	summary := arkResponsesOutputSummaryText(parsed.Output)
	if summary == "" {
		return nil, types.NewError(errors.New(arkCompactionMissingSummary), types.ErrorCodeBadResponseBody)
	}

	model := strings.TrimSpace(parsed.Model)
	if model == "" && info != nil {
		model = info.OriginModelName
		if model == "" && info.ChannelMeta != nil {
			model = info.UpstreamModelName
		}
	}
	return &arkResponsesCompactionResult{
		id:      parsed.ID,
		model:   model,
		summary: summary,
		usage:   arkResponsesUsageFromResponse(parsed.Usage),
	}, nil
}

func arkResponsesOutputSummaryText(output []dto.ResponsesOutput) string {
	texts := make([]string, 0, len(output))
	for _, item := range output {
		if item.Type != "" && item.Type != "message" {
			continue
		}
		for _, part := range item.Content {
			if part.Type != "" && part.Type != "output_text" && part.Type != "text" {
				continue
			}
			if text := strings.TrimSpace(part.Text); text != "" {
				texts = append(texts, text)
			}
		}
	}
	return strings.Join(texts, "\n")
}

// arkResponsesUsageFromResponse mirrors the ordinary Responses usage mapping so
// a synthesized compaction turn is billed exactly like a normal Ark turn.
func arkResponsesUsageFromResponse(usage *dto.Usage) *dto.Usage {
	result := &dto.Usage{}
	if usage == nil {
		return result
	}
	result.PromptTokens = usage.InputTokens
	result.CompletionTokens = usage.OutputTokens
	result.TotalTokens = usage.TotalTokens
	if result.TotalTokens == 0 {
		result.TotalTokens = result.PromptTokens + result.CompletionTokens
	}
	if usage.InputTokensDetails != nil {
		result.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
		result.PromptTokensDetails.CachedCreationTokens = usage.InputTokensDetails.GetCacheCreationTokens()
	}
	return result
}

// arkResponsesCompactionStreamHandler adapts Ark's unary summary into the
// remote-compaction v2 lifecycle Codex validates.
func arkResponsesCompactionStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	result, apiErr := readArkResponsesCompactionResult(resp, info)
	if apiErr != nil {
		return nil, apiErr
	}
	return claude.WriteResponsesCompactionStream(c, info, result.id, result.model, result.summary, result.usage)
}

// arkResponsesCompactionHandler serves clients that did not ask for a stream.
func arkResponsesCompactionHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	result, apiErr := readArkResponsesCompactionResult(resp, info)
	if apiErr != nil {
		return nil, apiErr
	}
	output, err := common.Marshal([]map[string]string{{
		"type":              "compaction",
		"encrypted_content": result.summary,
	}})
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if info != nil {
		info.MarkUpstreamSemanticOutput()
	}
	compact := dto.OpenAIResponsesCompactionResponse{
		ID:        common.GetStringIfEmpty(result.id, helper.GetResponseID(c)),
		Object:    "response.compaction",
		CreatedAt: int(common.GetTimestamp()),
		Output:    output,
		Usage:     result.usage,
	}
	data, err := common.Marshal(compact)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	resp.Header.Set("Content-Type", "application/json")
	service.IOCopyBytesGracefully(c, resp, data)
	return result.usage, nil
}
