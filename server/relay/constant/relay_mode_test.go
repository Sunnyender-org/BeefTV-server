package constant

import "testing"

func TestPath2RelayModeClaudeCountTokens(t *testing.T) {
	if got := Path2RelayMode("/v1/messages/count_tokens"); got != RelayModeClaudeCountTokens {
		t.Fatalf("Path2RelayMode count_tokens = %d, want %d", got, RelayModeClaudeCountTokens)
	}
}

func TestPath2RelayModeResponsesAliases(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/responses", "/backend-api/codex/responses"} {
		if got := Path2RelayMode(path); got != RelayModeResponses {
			t.Fatalf("Path2RelayMode(%q) = %d, want %d", path, got, RelayModeResponses)
		}
	}
}

func TestPath2RelayModeResponsesCompactAliases(t *testing.T) {
	for _, path := range []string{"/v1/responses/compact", "/responses/compact", "/backend-api/codex/responses/compact"} {
		if got := Path2RelayMode(path); got != RelayModeResponsesCompact {
			t.Fatalf("Path2RelayMode(%q) = %d, want %d", path, got, RelayModeResponsesCompact)
		}
	}
}

func TestPath2RelayModeWebSearch(t *testing.T) {
	if got := Path2RelayMode("/v1/alpha/search"); got != RelayModeWebSearch {
		t.Fatalf("Path2RelayMode(%q) = %d, want %d", "/v1/alpha/search", got, RelayModeWebSearch)
	}
}
