package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestClaudeCodeAutoModeClassifierRequestIsNarrowlyRecognized(t *testing.T) {
	for _, entrypoint := range []string{claudeCodeSDKEntrypoint, claudeCodeCLIEntrypoint} {
		t.Run(entrypoint, func(t *testing.T) {
			system := claudeCodeBillingHeaderPrefix + "2.1.233.295; " + entrypoint + claudeCodeAutoModeMonitor + strings.Repeat(" safety policy", 5000)
			request := &dto.ClaudeRequest{
				Model:    "claude-opus-5",
				System:   system,
				Messages: []dto.ClaudeMessage{{Role: "user", Content: "<transcript>\nUser: run pwd\n</transcript>\n\nEvaluate the latest action."}},
			}
			require.True(t, IsClaudeCodeMessagesRequest(request))
			require.True(t, IsClaudeCodeAutoModeClassifierRequest(request))
			require.Contains(t, ClaudeCodeAutoModeClassifierSensitiveText(request), "run pwd")
			require.NotContains(t, ClaudeCodeAutoModeClassifierSensitiveText(request), "security policy")
		})
	}

	system := claudeCodeBillingHeaderPrefix + "2.1.233.295; " + claudeCodeCLIEntrypoint + claudeCodeAutoModeMonitor + strings.Repeat(" safety policy", 5000)
	request := &dto.ClaudeRequest{
		Model:    "claude-sonnet-5",
		System:   system,
		Messages: []dto.ClaudeMessage{{Role: "user", Content: "<transcript>\nUser: run pwd\n</transcript>\n\nEvaluate the latest action."}},
	}

	withTools := *request
	withTools.Tools = []any{map[string]any{"name": "Bash", "input_schema": map[string]any{"type": "object"}}}
	require.False(t, IsClaudeCodeAutoModeClassifierRequest(&withTools))

	short := *request
	short.System = claudeCodeBillingHeaderPrefix + "2.1.233; " + claudeCodeSDKEntrypoint + claudeCodeAutoModeMonitor
	require.False(t, IsClaudeCodeAutoModeClassifierRequest(&short))

	nonClaude := *request
	nonClaude.System = strings.Repeat(claudeCodeAutoModeMonitor, 2000)
	require.False(t, IsClaudeCodeMessagesRequest(&nonClaude))
	require.False(t, IsClaudeCodeAutoModeClassifierRequest(&nonClaude))

	wrongBody := *request
	wrongBody.Messages = []dto.ClaudeMessage{{Role: "user", Content: "ordinary request"}}
	require.False(t, IsClaudeCodeAutoModeClassifierRequest(&wrongBody))

	unknownEntrypoint := *request
	unknownEntrypoint.System = strings.Replace(system, claudeCodeCLIEntrypoint, "cc_entrypoint=unknown;", 1)
	require.False(t, IsClaudeCodeMessagesRequest(&unknownEntrypoint))
	require.False(t, IsClaudeCodeAutoModeClassifierRequest(&unknownEntrypoint))
}
