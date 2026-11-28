package openai

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func requiresResponsesCompactionItem(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	request, ok := info.Request.(*dto.OpenAIResponsesRequest)
	return ok && relaycommon.HasResponsesCompactionTrigger(request.Input)
}

func validateUnaryResponsesCompaction(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse) *types.NewAPIError {
	if !requiresResponsesCompactionItem(info) {
		return nil
	}
	count, valid := responsesCompactionOutputState(response)
	c.Set(relaycommon.ResponsesCompactionEvidenceKey, map[string]any{"mode": "native", "output_items": count})
	if count == 1 && valid {
		return nil
	}
	return invalidResponsesCompactionResult(fmt.Sprintf("final items=%d", count))
}

func responsesCompactionOutputState(response *dto.OpenAIResponsesResponse) (int, bool) {
	count, valid := 0, false
	if response != nil {
		for _, item := range response.Output {
			if item.Type == "compaction" {
				count++
				valid = strings.TrimSpace(item.EncryptedContent) != ""
			}
		}
	}
	return count, valid
}

func invalidResponsesCompactionResult(detail string) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{Type: "server_error", Code: "invalid_compaction_response", Message: fmt.Sprintf("The provider did not return a valid compaction result (%s). The conversation was not compacted.", detail)}, http.StatusBadGateway, types.ErrOptionWithSkipRetry(), types.ErrOptionWithUserFacingMessage())
}

// Codex consumes compaction from output_item.done and waits for completion. Native
// streams may omit the item from response.completed.output; do not require a
// duplicate final snapshot. Unary responses still validate their output above.
func validateResponsesCompactionCompletion(response dto.ResponsesStreamResponse, doneCount int, validDone bool) *types.NewAPIError {
	switch response.Type {
	case "response.incomplete", "response.cancelled", "response.canceled":
		return invalidResponsesCompactionResult("stream did not complete")
	case "response.completed", "response.done":
	default:
		return nil
	}
	if doneCount == 1 && validDone {
		return nil
	}
	count, _ := responsesCompactionOutputState(response.Response)
	return invalidResponsesCompactionResult(fmt.Sprintf("stream items=%d, final items=%d", doneCount, count))
}
