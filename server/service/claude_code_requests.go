package service

import (
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

const (
	claudeCodeBillingHeaderPrefix = "x-anthropic-billing-header: cc_version="
	claudeCodeSDKEntrypoint       = "cc_entrypoint=sdk-cli;"
	claudeCodeCLIEntrypoint       = "cc_entrypoint=cli;"
	claudeCodeAutoModeMonitor     = "You are a security monitor for autonomous AI coding agents."
)

// IsClaudeCodeMessagesRequest recognizes Claude Code's authenticated Messages
// shape without relying on a user-controlled model name or metadata field.
func IsClaudeCodeMessagesRequest(request *dto.ClaudeRequest) bool {
	if request == nil {
		return false
	}
	system := claudeCodeSystemText(request)
	if !strings.HasPrefix(system, claudeCodeBillingHeaderPrefix) {
		return false
	}
	headerEnd := len(system)
	if headerEnd > 512 {
		headerEnd = 512
	}
	header := system[:headerEnd]
	return strings.Contains(header, claudeCodeSDKEntrypoint) ||
		strings.Contains(header, claudeCodeCLIEntrypoint)
}

// IsClaudeCodeAutoModeClassifierRequest identifies the fail-closed safety
// classifier subrequest emitted by Claude Code permission-mode=auto. The
// classifier prompt necessarily quotes the full safety rule vocabulary, so
// running BeefAPI's literal prompt-word scan over it creates deterministic
// false positives and prevents the classifier itself from enforcing safety.
// This exemption is deliberately narrow and only skips that literal scan;
// provider restrictions and upstream safety handling still apply.
func IsClaudeCodeAutoModeClassifierRequest(request *dto.ClaudeRequest) bool {
	if !IsClaudeCodeMessagesRequest(request) || request.Tools != nil || len(request.Messages) != 1 {
		return false
	}
	system := claudeCodeSystemText(request)
	if len(system) < 50_000 || !strings.Contains(system[:min(len(system), 1024)], claudeCodeAutoModeMonitor) {
		return false
	}
	message := request.Messages[0]
	if !strings.EqualFold(strings.TrimSpace(message.Role), "user") {
		return false
	}
	content := strings.TrimSpace(claudeCodeMessageText(message))
	return strings.HasPrefix(content, "<transcript>") && strings.Contains(content, "</transcript>")
}

// ClaudeCodeAutoModeClassifierSensitiveText returns only the dynamic
// transcript/action payload. The classifier's 100KB+ shipped system policy is
// static rule text and contains the vocabulary the literal scanner is designed
// to detect; user/session content remains subject to the normal scan.
func ClaudeCodeAutoModeClassifierSensitiveText(request *dto.ClaudeRequest) string {
	if !IsClaudeCodeAutoModeClassifierRequest(request) {
		return ""
	}
	dynamic := *request
	dynamic.System = nil
	meta := dynamic.GetTokenCountMeta()
	if meta == nil {
		return ""
	}
	return meta.CombineText
}

func claudeCodeSystemText(request *dto.ClaudeRequest) string {
	if request == nil || request.System == nil {
		return ""
	}
	if request.IsStringSystem() {
		return request.GetStringSystem()
	}
	var builder strings.Builder
	for _, block := range request.ParseSystem() {
		if block.Type == "text" {
			builder.WriteString(block.GetText())
		}
	}
	return builder.String()
}

func claudeCodeMessageText(message dto.ClaudeMessage) string {
	if value, ok := message.Content.(string); ok {
		return value
	}
	var builder strings.Builder
	blocks, err := message.ParseContent()
	if err != nil {
		return ""
	}
	for _, block := range blocks {
		if block.Type == "text" {
			builder.WriteString(block.GetText())
		}
	}
	return builder.String()
}
