package openai

import (
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
)

// A zero-output completion makes Codex end its turn without an answer. Treat
// that upstream failure as an error, not success; the client owns retry policy.
// Do not infer emptiness from text alone: tool-only turns, encrypted compaction
// and output sent in earlier events are legitimate results.
func isEmptyCodexCompletion(info *relaycommon.RelayInfo, event dto.ResponsesStreamResponse, seenOutput bool) bool {
	if !isCodexResponsesClient(info) || info.RelayMode != relayconstant.RelayModeResponses || seenOutput {
		return false
	}
	if request, ok := info.Request.(*dto.OpenAIResponsesRequest); ok && request.Generate != nil && !*request.Generate {
		return false // WebSocket prewarm is intentionally output-free.
	}
	if event.Type != "response.completed" && event.Type != "response.done" {
		return false
	}
	response := event.Response
	return response != nil && len(response.Output) == 0 && response.Usage != nil && response.Usage.OutputTokens == 0
}
