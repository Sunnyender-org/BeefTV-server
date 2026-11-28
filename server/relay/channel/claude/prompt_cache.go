package claude

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// applyOpenAIClaudePromptCache supplies the cache breakpoints that OpenAI
// clients do not send. Only the Claude adaptor calls it; native Messages and
// other providers using the shared converter retain their own cache policy.
func applyOpenAIClaudePromptCache(request *dto.ClaudeRequest) {
	if request == nil || !strings.HasPrefix(strings.ToLower(request.Model), "claude-") {
		return
	}
	// This converter owns typed blocks. Leave an existing cache policy intact,
	// including TTL ordering and the provider's four-breakpoint limit.
	system, _ := request.System.([]dto.ClaudeMediaMessage)
	for _, block := range system {
		if len(block.CacheControl) != 0 {
			return
		}
	}
	for _, message := range request.Messages {
		blocks, _ := message.Content.([]dto.ClaudeMediaMessage)
		for _, block := range blocks {
			if len(block.CacheControl) != 0 {
				return
			}
		}
	}
	// Keep content shape stable when an older turn leaves the marker window.
	// Otherwise a previously marked text block becomes a string on turn three.
	for i := range request.Messages {
		if content, ok := request.Messages[i].Content.(string); ok {
			request.Messages[i].Content = []dto.ClaudeMediaMessage{{Type: "text", Text: common.GetPointer(content)}}
		}
	}
	markLastCacheableBlock(system)
	// Keep the previous user boundary too: a tool-heavy turn can grow by more
	// than the provider's 20-block cache lookup window. At most three markers
	// are emitted (system plus two user turns), all using the default 5m TTL.
	remaining := 2
	for i := len(request.Messages) - 1; i >= 0 && remaining > 0; i-- {
		message := &request.Messages[i]
		if message.Role != "user" {
			continue
		}
		blocks, _ := message.Content.([]dto.ClaudeMediaMessage)
		if markLastCacheableBlock(blocks) {
			message.Content = blocks
			remaining--
		}
	}
}

func markLastCacheableBlock(blocks []dto.ClaudeMediaMessage) bool {
	for i := len(blocks) - 1; i >= 0; i-- {
		switch blocks[i].Type {
		case "text":
			if blocks[i].Text == nil || strings.TrimSpace(*blocks[i].Text) == "" {
				continue
			}
		case "image", "document", "tool_result":
		default:
			continue
		}
		blocks[i].CacheControl = json.RawMessage(`{"type":"ephemeral"}`)
		return true
	}
	return false
}
