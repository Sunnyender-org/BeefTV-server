package claude

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"

	"github.com/gin-gonic/gin"
)

const ResponsesCompactionInstruction = "Summarize only the conversation content included inline in this request into a dense continuation note for a coding agent. This is a context-compaction control operation, not a new user task. Separate compaction-control instructions from the latest actual user task; do not record this operation as the user's latest intent. Preserve that task, any unfinished response, and identifiers, values, or response constraints the user explicitly asked to retain, verbatim. Preserve decisions, file paths, errors, and remaining tasks. Do not call tools, inspect files, workspaces, transcript stores, or external state, and do not output tool-call markup. Reply with summary text only."

const responsesRemoteCompactionV2ContextKey = "responses_remote_compaction_v2"

// PrepareResponsesRemoteCompactionV2 removes Codex's transport-only trigger
// before a provider-specific compatibility conversion. The request-scoped
// marker lets the adaptor route the provider result back to the v2 SSE shape.
func PrepareResponsesRemoteCompactionV2(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) bool {
	if info == nil || request == nil || info.RelayMode != relayconstant.RelayModeResponses || len(request.Input) == 0 {
		return false
	}
	var items []json.RawMessage
	if err := common.Unmarshal(request.Input, &items); err != nil {
		return false
	}
	kept := make([]json.RawMessage, 0, len(items))
	found := false
	for _, item := range items {
		var envelope struct {
			Type string `json:"type"`
		}
		if err := common.Unmarshal(item, &envelope); err == nil && envelope.Type == "compaction_trigger" {
			found = true
			continue
		}
		kept = append(kept, item)
	}
	if !found {
		return false
	}
	stripped, err := common.Marshal(kept)
	if err != nil {
		return false
	}
	request.Input = stripped
	info.EnableUpstreamDrainImmediately()
	// Compatibility providers perform compaction as one paid unary operation.
	// Once selected, let that operation finish even if the streaming client
	// disconnects before the provider exposes its first semantic result.
	if c != nil {
		c.Set(responsesRemoteCompactionV2ContextKey, true)
	}
	return true
}

func IsResponsesRemoteCompactionV2(c *gin.Context) bool {
	return c != nil && c.GetBool(responsesRemoteCompactionV2ContextKey)
}

func ApplyResponsesCompactionClaudeRequest(request *dto.ClaudeRequest) {
	if request == nil {
		return
	}
	stream := false
	request.Stream = &stream
	request.Tools = nil
	request.ToolChoice = nil
	maxTokens := uint(4096)
	request.MaxTokens = &maxTokens
	if len(request.Messages) > 0 && request.Messages[len(request.Messages)-1].Role == "user" {
		request.Messages[len(request.Messages)-1].Content = appendResponsesCompactionText(
			request.Messages[len(request.Messages)-1].Content,
			ResponsesCompactionInstruction,
		)
		return
	}
	request.Messages = append(request.Messages, dto.ClaudeMessage{
		Role:    "user",
		Content: ResponsesCompactionInstruction,
	})
}

func appendResponsesCompactionText(content any, extra string) any {
	if extra == "" {
		return content
	}
	switch value := content.(type) {
	case string:
		if value == "" {
			return extra
		}
		return value + "\n\n" + extra
	case []dto.ClaudeMediaMessage:
		text := extra
		return append(value, dto.ClaudeMediaMessage{Type: "text", Text: &text})
	case []any:
		return append(value, map[string]any{"type": "text", "text": extra})
	default:
		if content == nil {
			return extra
		}
		encoded, err := common.Marshal(content)
		if err != nil {
			return extra
		}
		return string(encoded) + "\n\n" + extra
	}
}
