package common

import (
	"strings"

	commonpkg "github.com/QuantumNous/new-api/common"
)

const ResponsesUpstreamChatPayloadContextKey = "responses_upstream_chat_payload"

// SanitizeOpenAIResponsesPayload normalizes OpenAI Responses JSON payloads so
// upstream OpenAI-compatible providers do not reject malformed message items.
func SanitizeOpenAIResponsesPayload(jsonData []byte) ([]byte, error) {
	var payload map[string]any
	if err := commonpkg.Unmarshal(jsonData, &payload); err != nil {
		return nil, err
	}

	if raw, ok := payload["input"]; ok {
		encoded, err := commonpkg.Marshal(raw)
		if err != nil {
			return nil, err
		}
		replayed, changed, err := ReplayPortableResponsesInput(encoded)
		if err != nil {
			return nil, err
		}
		if changed {
			if err := commonpkg.Unmarshal(replayed, &raw); err != nil {
				return nil, err
			}
			payload["input"] = raw
			jsonData, err = commonpkg.Marshal(payload)
			if err != nil {
				return nil, err
			}
		}
	}
	inputItems, ok := payload["input"].([]any)
	if !ok {
		return jsonData, nil
	}
	cleaned, changed := sanitizeResponsesInputItems(inputItems)
	if !changed {
		return jsonData, nil
	}
	payload["input"] = cleaned
	return commonpkg.Marshal(payload)
}

func sanitizeResponsesInputItems(items []any) ([]any, bool) {
	cleaned := make([]any, 0, len(items))
	changed := false
	for _, item := range items {
		itemMap, ok := item.(map[string]any)
		if !ok {
			cleaned = append(cleaned, item)
			continue
		}
		dropItem, imageCallChanged := sanitizeOrphanedImageGenerationCall(itemMap)
		if imageCallChanged {
			changed = true
		}
		if dropItem {
			changed = true
			continue
		}
		if sanitizeResponsesImageGenerationCallFields(itemMap) {
			changed = true
		}
		if sanitizeResponsesCompactionFields(itemMap) {
			changed = true
		}
		if sanitizeResponsesArgumentsField(itemMap) {
			changed = true
		}

		if !isResponsesMessageItem(itemMap) {
			cleaned = append(cleaned, itemMap)
			continue
		}

		content, exists := itemMap["content"]
		if !exists || content == nil {
			itemMap["content"] = ""
			changed = true
			cleaned = append(cleaned, itemMap)
			continue
		}

		contentItems, ok := content.([]any)
		if !ok {
			cleaned = append(cleaned, itemMap)
			continue
		}

		nextContent, contentChanged := sanitizeResponsesContentItems(contentItems)
		if len(nextContent) == 0 {
			if s, ok := content.(string); !(ok && s == "") {
				itemMap["content"] = ""
				changed = true
			}
		} else if contentChanged {
			itemMap["content"] = nextContent
			changed = true
		}
		cleaned = append(cleaned, itemMap)
	}
	return cleaned, changed
}

func sanitizeResponsesCompactionFields(item map[string]any) bool {
	if strings.TrimSpace(commonpkg.Interface2String(item["type"])) != "compaction" {
		return false
	}
	changed := false
	// Responses output compaction items can contain presentation and lifecycle
	// fields that are not valid when the item is replayed as input. Preserve the
	// input contract: type, encrypted_content, and optional id.
	for _, field := range []string{"content", "created_by", "quality", "role", "size", "status"} {
		if _, exists := item[field]; exists {
			delete(item, field)
			changed = true
		}
	}
	return changed
}

func sanitizeResponsesImageGenerationCallFields(item map[string]any) bool {
	if strings.TrimSpace(commonpkg.Interface2String(item["type"])) != "image_generation_call" {
		return false
	}
	changed := false
	if _, exists := item["role"]; exists {
		delete(item, "role")
		changed = true
	}
	if _, exists := item["content"]; exists {
		delete(item, "content")
		changed = true
	}
	return changed
}

func sanitizeOrphanedImageGenerationCall(item map[string]any) (drop bool, changed bool) {
	if strings.TrimSpace(commonpkg.Interface2String(item["type"])) != "image_generation_call" {
		return false, false
	}
	idValid, idChanged := sanitizeNonEmptyResponsesStringField(item, "id")
	resultValid, resultChanged := sanitizeNonEmptyResponsesStringField(item, "result")
	return !idValid && !resultValid, idChanged || resultChanged
}

func sanitizeNonEmptyResponsesStringField(item map[string]any, field string) (valid bool, changed bool) {
	value, exists := item[field]
	if !exists {
		return false, false
	}
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		delete(item, field)
		return false, true
	}
	return true, false
}

func sanitizeResponsesArgumentsField(item map[string]any) bool {
	itemType := strings.TrimSpace(commonpkg.Interface2String(item["type"]))
	switch itemType {
	case "function_call", "mcp_call", "mcp_approval_request":
		return sanitizeResponsesJSONStringArguments(item)
	case "mcp_tool_call":
		changed := false
		if item["type"] != "mcp_call" {
			item["type"] = "mcp_call"
			changed = true
		}
		if sanitizeResponsesJSONStringArguments(item) {
			changed = true
		}
		return changed
	case "custom_tool_call":
		return sanitizeResponsesCustomToolCallInput(item)
	case "tool_search_call":
		return false
	default:
		if _, exists := item["arguments"]; exists {
			delete(item, "arguments")
			return true
		}
		return false
	}
}

func sanitizeResponsesJSONStringArguments(item map[string]any) bool {
	arguments, exists := item["arguments"]
	if !exists || arguments == nil {
		item["arguments"] = "{}"
		return true
	}

	if s, ok := arguments.(string); ok {
		if strings.TrimSpace(s) == "" {
			item["arguments"] = "{}"
			return true
		}
		return false
	}

	encoded, err := commonpkg.Marshal(arguments)
	if err != nil {
		item["arguments"] = "{}"
		return true
	}
	item["arguments"] = string(encoded)
	return true
}

func sanitizeResponsesCustomToolCallInput(item map[string]any) bool {
	changed := false
	if input, exists := item["input"]; !exists || input == nil {
		if arguments, hasArguments := item["arguments"]; hasArguments {
			item["input"] = responsesStringFieldValue(arguments)
		} else {
			item["input"] = ""
		}
		changed = true
	}
	if _, exists := item["arguments"]; exists {
		delete(item, "arguments")
		changed = true
	}
	return changed
}

func responsesStringFieldValue(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	encoded, err := commonpkg.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func sanitizeResponsesContentItems(items []any) ([]any, bool) {
	cleaned := make([]any, 0, len(items))
	changed := false
	for _, item := range items {
		itemMap, ok := item.(map[string]any)
		if !ok {
			cleaned = append(cleaned, item)
			continue
		}
		if shouldDropEmptyResponsesTextItem(itemMap) {
			changed = true
			continue
		}
		cleaned = append(cleaned, itemMap)
	}
	return cleaned, changed
}

func isResponsesMessageItem(item map[string]any) bool {
	itemType := strings.TrimSpace(commonpkg.Interface2String(item["type"]))
	if itemType != "" {
		return itemType == "message"
	}
	// EasyInputMessage objects may omit type, so retain the role fallback only
	// for untyped items. Typed Responses extensions such as additional_tools
	// can also carry a role but must not gain a content field.
	return strings.TrimSpace(commonpkg.Interface2String(item["role"])) != ""
}

func shouldDropEmptyResponsesTextItem(item map[string]any) bool {
	itemType := strings.TrimSpace(commonpkg.Interface2String(item["type"]))
	switch itemType {
	case "text", "input_text", "output_text":
		return strings.TrimSpace(commonpkg.Interface2String(item["text"])) == ""
	default:
		return false
	}
}
