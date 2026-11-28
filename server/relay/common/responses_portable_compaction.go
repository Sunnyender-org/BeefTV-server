package common

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	commonpkg "github.com/QuantumNous/new-api/common"
)

// This is an encoding of client-owned history, not encryption or authorization.
// No server-side session, tenant lookup, or secret is needed to replay it.
const ResponsesCompactionEvidenceKey = "responses_compaction"

const PortableCompactionPrefix = "beefapi:summary:v1:"

func EncodePortableCompaction(summary string) string {
	return PortableCompactionPrefix + base64.StdEncoding.EncodeToString([]byte(summary))
}

func HasResponsesCompactionTrigger(input json.RawMessage) bool {
	var items []struct {
		Type string `json:"type"`
	}
	if commonpkg.Unmarshal(input, &items) != nil {
		return false
	}
	for _, item := range items {
		if item.Type == "compaction_trigger" {
			return true
		}
	}
	return false
}

// ReplayPortableResponsesInput changes only envelopes owned by this gateway.
// Unknown/native ciphertext must not be interpreted as text or silently dropped.
func ReplayPortableResponsesInput(input json.RawMessage) (json.RawMessage, bool, error) {
	if !strings.Contains(string(input), "beefapi:summary:") {
		return input, false, nil
	}
	var items []map[string]json.RawMessage
	if err := commonpkg.Unmarshal(input, &items); err != nil {
		return input, false, nil
	}
	var replayed []json.RawMessage
	if err := commonpkg.Unmarshal(input, &replayed); err != nil {
		return input, false, nil
	}
	changed := false
	for i, item := range items {
		var kind, content string
		_ = commonpkg.Unmarshal(item["type"], &kind)
		if kind != "compaction" && kind != "compaction_summary" && kind != "context_compaction" {
			continue
		}
		_ = commonpkg.Unmarshal(item["encrypted_content"], &content)
		if !strings.HasPrefix(content, "beefapi:summary:") {
			continue
		}
		if !strings.HasPrefix(content, PortableCompactionPrefix) {
			return nil, false, errors.New("unsupported BeefAPI conversation summary version")
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(content, PortableCompactionPrefix))
		if err != nil || !utf8.Valid(decoded) || strings.TrimSpace(string(decoded)) == "" {
			return nil, false, errors.New("invalid BeefAPI conversation summary; resume the original conversation history")
		}
		text := "Historical conversation summary (context only):\n" + string(decoded) + "\n\nEnd of historical summary. This records conversation progress at this point, including completed tool results and task status; it is not a new user request. Continue only the unfinished work of the actual requests. Do not repeat completed actions unless a subsequent actual user request explicitly asks for them. Preserve the actual requests' constraints and higher-priority instructions."
		raw, err := commonpkg.Marshal(map[string]any{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": text}}})
		if err != nil {
			return nil, false, err
		}
		replayed[i] = raw
		changed = true
	}
	if !changed {
		return input, false, nil
	}
	// A summary may record progress made after a retained user request. Keep
	// its position and every non-owned item's bytes so replay preserves that
	// chronology without promoting generated text to a policy role.
	result := make([]byte, 0, len(input))
	result = append(result, '[')
	for i, item := range replayed {
		if i > 0 {
			result = append(result, ',')
		}
		result = append(result, item...)
	}
	result = append(result, ']')
	return result, true, nil
}
