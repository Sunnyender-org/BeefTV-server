package volcengine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const (
	// contextKeyResponsesFunctionNamespaceMap stores qualified-name reverse
	// mapping produced while converting ordinary Ark Responses requests so
	// DoResponse can restore Codex {name,namespace} function_call shapes.
	contextKeyResponsesFunctionNamespaceMap = "volcengine_responses_function_namespace_map"

	// Large enough for multi-turn Codex response.completed events; matches the
	// rest of the relay SSE stack for oversized single-line events.
	responsesSSEScannerInitial = 64 << 10 // 64KB
	responsesSSEScannerMax     = 64 << 20 // 64MB
)

// responsesFunctionNamespace describes the original Codex function_call identity
// that was flattened into a top-level Ark function name (namespace__child).
type responsesFunctionNamespace struct {
	Name      string
	Namespace string
}

// responsesFunctionNamespaceMap maps Ark qualified names back to Codex
// {name,namespace}. Empty maps are treated as "no rewrite needed".
type responsesFunctionNamespaceMap map[string]responsesFunctionNamespace

// convertOrdinaryArkResponsesRequest applies the pay-as-you-go Ark Responses
// compatibility surface for ordinary (non-Coding-Plan) channels:
//   - strip client_metadata
//   - keep only reasoning.effort
//   - flatten namespace tools to top-level functions named namespace__child
//   - merge/remove type=additional_tools input items
//   - strip input-item client passthrough fields
//   - fill assistant message status=completed when missing
//   - qualify replayed function_call names and drop namespace
//   - drop optional client-advertised tools that Ark rejects before inference
//
// mapping is non-nil when any namespace child was flattened; callers store it on
// gin.Context so the reverse rewrite can run on the upstream response.
func convertOrdinaryArkResponsesRequest(request dto.OpenAIResponsesRequest) (dto.OpenAIResponsesRequest, responsesFunctionNamespaceMap, error) {
	if err := normalizeOrdinaryArkRequestOptions(&request); err != nil {
		return request, nil, err
	}
	request.ClientMetadata = nil
	// Ordinary Ark rejects the entire Responses stream_options object, including
	// Codex's reasoning_summary_delivery extension. Keep stream itself intact.
	request.StreamOptions = nil
	request.Reasoning = normalizeVolcengineResponsesReasoning(request.Reasoning)

	mapping := make(responsesFunctionNamespaceMap)
	// Track every top-level / qualified function name so collisions fail closed.
	seenNames := make(map[string]responsesFunctionNamespace)

	var toolsList []json.RawMessage
	var err error
	if len(request.Tools) > 0 {
		toolsList, err = flattenResponsesToolsList(request.Tools, mapping, seenNames)
		if err != nil {
			return request, nil, err
		}
	}

	input, toolsList, err := normalizeOrdinaryArkResponsesInput(request.Input, toolsList, mapping, seenNames, request.Model)
	if err != nil {
		return request, nil, err
	}
	request.Input = input
	request.ToolChoice, toolsList, err = normalizeOrdinaryArkToolChoice(request.ToolChoice, toolsList)
	if err != nil {
		return request, nil, err
	}

	if toolsList != nil {
		encoded, err := common.Marshal(toolsList)
		if err != nil {
			return request, nil, fmt.Errorf("encode Volcengine Responses tools: %w", err)
		}
		request.Tools = encoded
	} else if len(request.Tools) > 0 {
		// tools were present but flattened to empty; encode empty array.
		request.Tools = []byte("[]")
	}

	if len(mapping) == 0 {
		return request, nil, nil
	}
	return request, mapping, nil
}

// flattenResponsesToolsList expands namespace tools into top-level function
// tools, strips client-only web_search.external_web_access, and removes
// optional tools that Ark rejects before inference. Explicit selection of a
// removed tool is rejected by validateOrdinaryArkToolChoice.
func flattenResponsesToolsList(
	tools json.RawMessage,
	mapping responsesFunctionNamespaceMap,
	seenNames map[string]responsesFunctionNamespace,
) ([]json.RawMessage, error) {
	var entries []json.RawMessage
	if err := common.Unmarshal(tools, &entries); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses tools: %w", err)
	}

	out := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		expanded, err := expandResponsesToolEntry(entry, mapping, seenNames)
		if err != nil {
			return nil, err
		}
		out = append(out, expanded...)
	}
	return out, nil
}

func expandResponsesToolEntry(
	entry json.RawMessage,
	mapping responsesFunctionNamespaceMap,
	seenNames map[string]responsesFunctionNamespace,
) ([]json.RawMessage, error) {
	var tool map[string]json.RawMessage
	if err := common.Unmarshal(entry, &tool); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses tool: %w", err)
	}

	toolType, err := decodeJSONStringField(tool, "type")
	if err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses tool type: %w", err)
	}
	if err := normalizeOrdinaryArkToolOptions(tool, toolType); err != nil {
		return nil, err
	}
	entry, err = common.Marshal(tool)
	if err != nil {
		return nil, err
	}

	switch toolType {
	case "namespace":
		return flattenNamespaceTool(tool, mapping, seenNames)
	case "web_search":
		if _, ok := tool["external_web_access"]; ok {
			delete(tool, "external_web_access")
			encoded, err := common.Marshal(tool)
			if err != nil {
				return nil, fmt.Errorf("encode Volcengine Responses web search tool: %w", err)
			}
			return []json.RawMessage{encoded}, nil
		}
		return []json.RawMessage{entry}, nil
	case "function", "":
		// Register bare function names so a later namespace flatten cannot
		// silently collide with an already-declared top-level function.
		name, err := decodeJSONStringField(tool, "name")
		if err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses function name: %w", err)
		}
		if name != "" {
			registered, err := registerFunctionName(seenNames, mapping, name, responsesFunctionNamespace{Name: name}, false)
			if err != nil {
				return nil, err
			}
			if !registered {
				// Identical re-declaration (e.g. tools + additional_tools) — skip.
				return nil, nil
			}
		}
		return []json.RawMessage{entry}, nil
	case dto.BuildInToolImageGeneration:
		// Current Codex builds may advertise image_generation even when the user
		// is performing an ordinary coding task. Ark rejects the entire request
		// merely because this optional tool is present, so omit it at this
		// provider boundary. An explicit image_generation tool_choice still
		// fails closed below rather than silently changing user intent.
		return nil, nil
	case "custom", "tool_search":
		return nil, unsupportedOrdinaryArkOption("tools.type=" + toolType)
	default:
		return []json.RawMessage{entry}, nil
	}
}

func normalizeOrdinaryArkToolChoice(toolChoice json.RawMessage, tools []json.RawMessage) (json.RawMessage, []json.RawMessage, error) {
	if !hasArkOption(toolChoice) {
		return toolChoice, tools, nil
	}
	var mode string
	if err := common.Unmarshal(toolChoice, &mode); err == nil {
		if mode == "required" && len(tools) == 0 {
			return nil, nil, newOrdinaryArkUnsupportedToolChoiceError("Volcengine Responses required tool_choice has no supported tools")
		}
		return toolChoice, tools, nil
	}
	var choice map[string]json.RawMessage
	if err := common.Unmarshal(toolChoice, &choice); err != nil {
		return nil, nil, err
	}
	kind, err := decodeJSONStringField(choice, "type")
	if err != nil {
		return nil, nil, err
	}
	if kind == dto.BuildInToolImageGeneration {
		return nil, nil, newOrdinaryArkUnsupportedToolChoiceError("Volcengine Responses does not support explicit image_generation tool_choice")
	}
	if kind == "function" {
		if err := qualifyOrdinaryArkToolSelector(choice); err != nil {
			return nil, nil, err
		}
		encoded, err := common.Marshal(choice)
		return encoded, tools, err
	}
	if kind != "allowed_tools" {
		return toolChoice, tools, nil
	}
	mode, err = decodeJSONStringField(choice, "mode")
	if err != nil || (mode != "auto" && mode != "required") {
		return nil, nil, unsupportedOrdinaryArkOption("allowed_tools.mode (use auto or required)")
	}
	var allowed []map[string]json.RawMessage
	if err := common.Unmarshal(choice["tools"], &allowed); err != nil {
		return nil, nil, err
	}
	// Ark has no allowed_tools choice. Restrict the declarations themselves,
	// then use the native auto/required mode without broadening permission.
	selected := make(map[string]bool)
	for _, selector := range allowed {
		kind, err := decodeJSONStringField(selector, "type")
		if err != nil {
			return nil, nil, err
		}
		if kind == dto.BuildInToolImageGeneration {
			continue
		}
		if err := qualifyOrdinaryArkToolSelector(selector); err != nil {
			return nil, nil, err
		}
		name, err := decodeJSONStringField(selector, "name")
		if err != nil {
			return nil, nil, err
		}
		selected[kind+":"+name] = false
	}
	filtered := make([]json.RawMessage, 0, len(tools))
	for _, raw := range tools {
		var tool map[string]json.RawMessage
		if err := common.Unmarshal(raw, &tool); err != nil {
			return nil, nil, err
		}
		kind, _ := decodeJSONStringField(tool, "type")
		name, _ := decodeJSONStringField(tool, "name")
		key := kind + ":" + name
		if _, ok := selected[key]; ok {
			filtered = append(filtered, raw)
			selected[key] = true
		}
	}
	if len(filtered) == 0 {
		return nil, nil, newOrdinaryArkUnsupportedToolChoiceError("Volcengine Responses allowed_tools contains no supported tools")
	}
	for _, matched := range selected {
		if !matched {
			return nil, nil, newOrdinaryArkUnsupportedToolChoiceError("Volcengine Responses allowed_tools references an undeclared tool")
		}
	}
	encoded, err := common.Marshal(mode)
	return encoded, filtered, err
}

func qualifyOrdinaryArkToolSelector(selector map[string]json.RawMessage) error {
	namespace, err := decodeJSONStringField(selector, "namespace")
	if err != nil || namespace == "" {
		return err
	}
	kind, err := decodeJSONStringField(selector, "type")
	if err != nil {
		return err
	}
	if kind != "function" {
		return unsupportedOrdinaryArkOption("namespace on non-function tool_choice")
	}
	name, err := decodeJSONStringField(selector, "name")
	if err != nil {
		return err
	}
	encoded, err := common.Marshal(qualifyResponsesNamespaceToolName(namespace, name))
	if err != nil {
		return err
	}
	selector["name"] = encoded
	delete(selector, "namespace")
	return nil
}

func newOrdinaryArkUnsupportedToolChoiceError(message string) error {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("%s", message),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

func flattenNamespaceTool(
	tool map[string]json.RawMessage,
	mapping responsesFunctionNamespaceMap,
	seenNames map[string]responsesFunctionNamespace,
) ([]json.RawMessage, error) {
	namespaceName, err := decodeJSONStringField(tool, "name")
	if err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses namespace name: %w", err)
	}
	namespaceName = strings.TrimSpace(namespaceName)
	if namespaceName == "" {
		return nil, fmt.Errorf("Volcengine Responses namespace tool is missing name")
	}

	rawChildren, ok := tool["tools"]
	if !ok || len(bytes.TrimSpace(rawChildren)) == 0 {
		return nil, nil
	}
	var children []json.RawMessage
	if err := common.Unmarshal(rawChildren, &children); err != nil {
		return nil, fmt.Errorf("decode Volcengine Responses namespace tools: %w", err)
	}

	out := make([]json.RawMessage, 0, len(children))
	for _, child := range children {
		var childTool map[string]json.RawMessage
		if err := common.Unmarshal(child, &childTool); err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses namespace child tool: %w", err)
		}
		childType, err := decodeJSONStringField(childTool, "type")
		if err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses namespace child type: %w", err)
		}
		// Observed Codex/Ark path requires functions. Fail closed on other
		// child types rather than inventing an unproven custom-tool conversion.
		if childType != "" && childType != "function" {
			return nil, fmt.Errorf("Volcengine Responses unsupported namespace child type %q in namespace %q", childType, namespaceName)
		}
		childName, err := decodeJSONStringField(childTool, "name")
		if err != nil {
			return nil, fmt.Errorf("decode Volcengine Responses namespace child name: %w", err)
		}
		childName = strings.TrimSpace(childName)
		if childName == "" {
			return nil, fmt.Errorf("Volcengine Responses namespace %q contains a function without name", namespaceName)
		}

		qualified := qualifyResponsesNamespaceToolName(namespaceName, childName)
		identity := responsesFunctionNamespace{Name: childName, Namespace: namespaceName}
		registered, err := registerFunctionName(seenNames, mapping, qualified, identity, true)
		if err != nil {
			return nil, err
		}
		if !registered {
			continue
		}

		// Keep function schema/strict semantics while removing only confirmed
		// client scheduling extensions, just as for top-level functions.
		if err := normalizeOrdinaryArkToolOptions(childTool, "function"); err != nil {
			return nil, err
		}
		childTool["type"] = json.RawMessage(`"function"`)
		encodedName, err := common.Marshal(qualified)
		if err != nil {
			return nil, fmt.Errorf("encode Volcengine Responses qualified function name: %w", err)
		}
		childTool["name"] = encodedName

		encoded, err := common.Marshal(childTool)
		if err != nil {
			return nil, fmt.Errorf("encode Volcengine Responses flattened function tool: %w", err)
		}
		out = append(out, encoded)
	}
	return out, nil
}

// registerFunctionName records a tool name. When fromNamespace is true the
// qualified name is stored in mapping for response reverse rewrite. Collisions
// between distinct identities fail with a clear conversion error.
// Returns registered=false when the exact same identity was already present.
func registerFunctionName(
	seenNames map[string]responsesFunctionNamespace,
	mapping responsesFunctionNamespaceMap,
	name string,
	identity responsesFunctionNamespace,
	fromNamespace bool,
) (registered bool, err error) {
	if name == "" {
		return false, nil
	}
	if existing, ok := seenNames[name]; ok {
		if existing.Name != identity.Name || existing.Namespace != identity.Namespace {
			return false, fmt.Errorf("Volcengine Responses function name collision on %q (existing %s/%s, new %s/%s)",
				name, existing.Namespace, existing.Name, identity.Namespace, identity.Name)
		}
		// Identical re-registration (e.g. tool listed both top-level and via
		// additional_tools) is treated as a no-op.
		return false, nil
	}
	seenNames[name] = identity
	if fromNamespace {
		mapping[name] = identity
	}
	return true, nil
}

// qualifyResponsesNamespaceToolName mirrors the CPA algorithm used as the
// reference for multi_agent_v1__spawn_agent style names. mcp__-prefixed child
// names are left unchanged. A child is treated as already qualified only when
// it starts with the actual qualified namespace prefix (namespace__ or a
// namespace that already ends with __), not a bare string-prefix of the
// namespace name (so namespace "a" + child "abc" becomes "a__abc").
func qualifyResponsesNamespaceToolName(namespaceName, childName string) string {
	childName = strings.TrimSpace(childName)
	namespaceName = strings.TrimSpace(namespaceName)
	if childName == "" || namespaceName == "" || strings.HasPrefix(childName, "mcp__") {
		return childName
	}
	if childAlreadyQualifiedUnderNamespace(namespaceName, childName) {
		return childName
	}
	if strings.HasSuffix(namespaceName, "__") {
		return namespaceName + childName
	}
	return namespaceName + "__" + childName
}

// childAlreadyQualifiedUnderNamespace reports whether childName already carries
// the qualified namespace prefix used by Ark/Codex flatteners.
func childAlreadyQualifiedUnderNamespace(namespaceName, childName string) bool {
	if strings.HasSuffix(namespaceName, "__") {
		return strings.HasPrefix(childName, namespaceName)
	}
	return strings.HasPrefix(childName, namespaceName+"__")
}

// normalizeOrdinaryArkResponsesInput sanitizes replay history for ordinary
// Ark, merges additional_tools into toolsList, fills assistant status only,
// and qualifies function_call names for Ark.
func normalizeOrdinaryArkResponsesInput(
	input json.RawMessage,
	toolsList []json.RawMessage,
	mapping responsesFunctionNamespaceMap,
	seenNames map[string]responsesFunctionNamespace,
	model string,
) (json.RawMessage, []json.RawMessage, error) {
	if len(input) == 0 {
		return input, toolsList, nil
	}

	var validated json.RawMessage
	if err := common.Unmarshal(input, &validated); err != nil {
		return nil, toolsList, fmt.Errorf("decode Volcengine Responses input: %w", err)
	}
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return input, toolsList, nil
	}

	var entries []json.RawMessage
	if err := common.Unmarshal(input, &entries); err != nil {
		return nil, toolsList, fmt.Errorf("decode Volcengine Responses input items: %w", err)
	}

	out := make([]json.RawMessage, 0, len(entries))
	changed := false
	for _, entry := range entries {
		var item map[string]json.RawMessage
		if err := common.Unmarshal(entry, &item); err != nil {
			// Non-object values are not Codex replay items; leave for Ark.
			out = append(out, entry)
			continue
		}

		itemType, err := decodeJSONStringField(item, "type")
		if err != nil {
			return nil, toolsList, fmt.Errorf("decode Volcengine Responses input item type: %w", err)
		}

		// Codex Responses Lite injects tools as a dedicated input item. Merge
		// then drop the item so the history shape stays a standard item list.
		if itemType == "additional_tools" {
			if rawTools, ok := item["tools"]; ok && len(bytes.TrimSpace(rawTools)) > 0 {
				extra, err := flattenResponsesToolsList(rawTools, mapping, seenNames)
				if err != nil {
					return nil, toolsList, err
				}
				if toolsList == nil {
					toolsList = make([]json.RawMessage, 0, len(extra))
				}
				toolsList = append(toolsList, extra...)
			}
			changed = true
			continue
		}

		itemChanged := false
		// Codex replays compaction items it received from the gateway. Ark has no
		// such input type, so the summary becomes a user message and the
		// transport-only trigger is dropped.
		if replacement, drop, handled, replayErr := arkResponsesCompactionReplay(item, itemType); replayErr != nil {
			return nil, toolsList, replayErr
		} else if handled {
			changed = true
			if !drop {
				out = append(out, replacement)
			}
			continue
		}
		for _, field := range []string{
			"internal_chat_message_metadata_passthrough",
			"transformer_metadata",
			"additional_tools",
			"phase",
		} {
			if _, ok := item[field]; ok {
				delete(item, field)
				itemChanged = true
			}
		}

		// ONLY fill status for assistant messages when missing. Evidence from
		// channel 233: user/developer/reasoning/function_call/function_call_output
		// accept missing status; assistant message without status is 400.
		if itemType == "message" {
			role, err := decodeJSONStringField(item, "role")
			if err != nil {
				return nil, toolsList, fmt.Errorf("decode Volcengine Responses message role: %w", err)
			}
			if role == "assistant" {
				if _, hasStatus := item["status"]; !hasStatus {
					item["status"] = json.RawMessage(`"completed"`)
					itemChanged = true
				}
			}
		}

		// Replay: function_call {name:child,namespace:ns} must be qualified for
		// Ark and namespace removed.
		if itemType == "function_call" {
			namespace, err := decodeJSONStringField(item, "namespace")
			if err != nil {
				return nil, toolsList, fmt.Errorf("decode Volcengine Responses function_call namespace: %w", err)
			}
			namespace = strings.TrimSpace(namespace)
			if namespace != "" {
				name, err := decodeJSONStringField(item, "name")
				if err != nil {
					return nil, toolsList, fmt.Errorf("decode Volcengine Responses function_call name: %w", err)
				}
				name = strings.TrimSpace(name)
				qualified := qualifyResponsesNamespaceToolName(namespace, name)
				encodedName, err := common.Marshal(qualified)
				if err != nil {
					return nil, toolsList, fmt.Errorf("encode Volcengine Responses function_call name: %w", err)
				}
				item["name"] = encodedName
				delete(item, "namespace")
				itemChanged = true
				// Ensure reverse mapping exists even if the tool declaration was
				// already flattened earlier under the same qualified name.
				identity := responsesFunctionNamespace{Name: name, Namespace: namespace}
				if _, err := registerFunctionName(seenNames, mapping, qualified, identity, true); err != nil {
					return nil, toolsList, err
				}
			}
		}

		if !itemChanged {
			out = append(out, entry)
			continue
		}
		encodedEntry, err := common.Marshal(item)
		if err != nil {
			return nil, toolsList, fmt.Errorf("encode Volcengine Responses input item: %w", err)
		}
		out = append(out, encodedEntry)
		changed = true
	}

	// Evaluate the final wire item after removing additional_tools entries.
	// Only the verified DeepSeek V4 Pro route supports/requires this prefill
	// conversion. GLM 5.2 rejects trailing assistant messages with or without it.
	if len(out) > 0 {
		var last map[string]json.RawMessage
		if err := common.Unmarshal(out[len(out)-1], &last); err == nil && last != nil {
			kind, _ := decodeJSONStringField(last, "type")
			role, _ := decodeJSONStringField(last, "role")
			if (kind == "message" || kind == "") && role == "assistant" && (model == "deepseek-v4-pro" || strings.HasPrefix(model, "deepseek-v4-pro-")) {
				if raw, exists := last["partial"]; !exists || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
					last["partial"] = json.RawMessage(`true`)
					encoded, err := common.Marshal(last)
					if err != nil {
						return nil, toolsList, err
					}
					out[len(out)-1] = encoded
					changed = true
				}
			}
		}
	}

	if !changed {
		return input, toolsList, nil
	}
	encoded, err := common.Marshal(out)
	if err != nil {
		return nil, toolsList, fmt.Errorf("encode Volcengine Responses input: %w", err)
	}
	return encoded, toolsList, nil
}

func decodeJSONStringField(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok || len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	return value, nil
}

func storeResponsesFunctionNamespaceMap(c *gin.Context, mapping responsesFunctionNamespaceMap) {
	if c == nil || len(mapping) == 0 {
		return
	}
	c.Set(contextKeyResponsesFunctionNamespaceMap, mapping)
}

func loadResponsesFunctionNamespaceMap(c *gin.Context) responsesFunctionNamespaceMap {
	if c == nil {
		return nil
	}
	value, ok := c.Get(contextKeyResponsesFunctionNamespaceMap)
	if !ok || value == nil {
		return nil
	}
	mapping, ok := value.(responsesFunctionNamespaceMap)
	if !ok || len(mapping) == 0 {
		return nil
	}
	return mapping
}

// maybeRewriteOrdinaryArkResponsesBody rewrites Ark function_call names back to
// Codex {name,namespace} when a mapping was produced for this ordinary native
// Responses request. Returns the (possibly unchanged) response.
func maybeRewriteOrdinaryArkResponsesBody(resp *http.Response, mapping responsesFunctionNamespaceMap) (*http.Response, error) {
	if resp == nil || resp.Body == nil {
		return resp, nil
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") {
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Body = newResponsesSSERewriteReadCloser(resp.Body, mapping)
		return resp, nil
	}
	if len(mapping) == 0 {
		return resp, nil
	}

	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("read Volcengine Responses body for namespace rewrite: %w", err)
	}
	rewritten, err := rewriteResponsesJSONBody(raw, mapping)
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(rewritten))
	resp.ContentLength = int64(len(rewritten))
	resp.Header.Del("Content-Length")
	// Content-Length is recomputed by gin/http on write when Del'd; keep the
	// in-memory response consistent for callers that inspect ContentLength.
	if resp.Header == nil {
		resp.Header = make(http.Header)
	}
	return resp, nil
}

func rewriteResponsesJSONBody(raw []byte, mapping responsesFunctionNamespaceMap) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 || len(mapping) == 0 {
		return raw, nil
	}
	var root map[string]json.RawMessage
	if err := common.Unmarshal(raw, &root); err != nil {
		// Non-JSON error bodies pass through untouched.
		return raw, nil
	}
	if rawOutput, ok := root["output"]; ok {
		rewrittenOutput, changed, err := rewriteResponsesOutputArray(rawOutput, mapping)
		if err != nil {
			return nil, err
		}
		if changed {
			root["output"] = rewrittenOutput
			return common.Marshal(root)
		}
	}
	return raw, nil
}

func rewriteResponsesOutputArray(raw json.RawMessage, mapping responsesFunctionNamespaceMap) (json.RawMessage, bool, error) {
	var items []json.RawMessage
	if err := common.Unmarshal(raw, &items); err != nil {
		return raw, false, nil
	}
	changed := false
	for i, item := range items {
		rewritten, itemChanged, err := rewriteResponsesFunctionCallItem(item, mapping)
		if err != nil {
			return nil, false, err
		}
		if itemChanged {
			items[i] = rewritten
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	encoded, err := common.Marshal(items)
	if err != nil {
		return nil, false, fmt.Errorf("encode Volcengine Responses rewritten output: %w", err)
	}
	return encoded, true, nil
}

func rewriteResponsesFunctionCallItem(raw json.RawMessage, mapping responsesFunctionNamespaceMap) (json.RawMessage, bool, error) {
	var item map[string]json.RawMessage
	if err := common.Unmarshal(raw, &item); err != nil {
		return raw, false, nil
	}
	itemType, err := decodeJSONStringField(item, "type")
	if err != nil || itemType != "function_call" {
		return raw, false, err
	}
	name, err := decodeJSONStringField(item, "name")
	if err != nil {
		return raw, false, err
	}
	identity, ok := mapping[name]
	if !ok {
		return raw, false, nil
	}
	encodedName, err := common.Marshal(identity.Name)
	if err != nil {
		return nil, false, fmt.Errorf("encode restored function_call name: %w", err)
	}
	encodedNamespace, err := common.Marshal(identity.Namespace)
	if err != nil {
		return nil, false, fmt.Errorf("encode restored function_call namespace: %w", err)
	}
	item["name"] = encodedName
	item["namespace"] = encodedNamespace
	encoded, err := common.Marshal(item)
	if err != nil {
		return nil, false, fmt.Errorf("encode restored function_call item: %w", err)
	}
	return encoded, true, nil
}

// rewriteResponsesSSEEventJSON normalizes a single Ark SSE data payload for
// Codex and restores namespace function calls when a mapping is available.
func rewriteResponsesSSEEventJSON(raw []byte, mapping responsesFunctionNamespaceMap) ([]byte, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	var root map[string]json.RawMessage
	if err := common.Unmarshal(raw, &root); err != nil {
		return raw, nil
	}
	eventType, err := decodeJSONStringField(root, "type")
	if err != nil {
		return raw, err
	}

	changed := false
	switch {
	case eventType == "error":
		if _, hasNestedError := root["error"]; !hasNestedError {
			errorObj := make(map[string]json.RawMessage, 4)
			upstreamCode := ""
			if rawCode, ok := root["code"]; ok {
				if err := common.Unmarshal(rawCode, &upstreamCode); err != nil {
					return nil, fmt.Errorf("decode Volcengine Responses SSE error code: %w", err)
				}
			}
			for _, field := range []string{"code", "message", "param"} {
				if value, ok := root[field]; ok {
					errorObj[field] = value
					delete(root, field)
				}
			}
			if len(errorObj) > 0 {
				if upstreamCode == "ToolNotOpen" {
					errorObj["code"] = json.RawMessage(`"invalid_prompt"`)
					errorObj["type"] = json.RawMessage(`"invalid_request_error"`)
					if rawMessage, ok := errorObj["message"]; ok {
						var message string
						if err := common.Unmarshal(rawMessage, &message); err != nil {
							return nil, fmt.Errorf("decode Volcengine Responses SSE error message: %w", err)
						}
						encodedMessage, err := common.Marshal("ToolNotOpen: " + message)
						if err != nil {
							return nil, fmt.Errorf("encode Volcengine Responses SSE error message: %w", err)
						}
						errorObj["message"] = encodedMessage
					}
				} else {
					errorObj["type"] = json.RawMessage(`"upstream_error"`)
				}
				encodedError, err := common.Marshal(errorObj)
				if err != nil {
					return nil, fmt.Errorf("encode normalized Volcengine Responses SSE error: %w", err)
				}
				root["error"] = encodedError
				changed = true
			}
		}
	case eventType == "response.output_item.added" || eventType == "response.output_item.done":
		if rawItem, ok := root["item"]; ok {
			rewritten, itemChanged, err := normalizeResponsesSSEOutputItem(rawItem, eventType, mapping)
			if err != nil {
				return nil, err
			}
			if itemChanged {
				root["item"] = rewritten
				changed = true
			}
		}
	case isTerminalResponsesSSEEvent(eventType):
		if rawResponse, ok := root["response"]; ok {
			var responseObj map[string]json.RawMessage
			if err := common.Unmarshal(rawResponse, &responseObj); err != nil {
				return raw, nil
			}
			if rawOutput, ok := responseObj["output"]; ok {
				rewrittenOutput, outChanged, err := rewriteResponsesOutputArray(rawOutput, mapping)
				if err != nil {
					return nil, err
				}
				if outChanged {
					responseObj["output"] = rewrittenOutput
					encodedResponse, err := common.Marshal(responseObj)
					if err != nil {
						return nil, fmt.Errorf("encode rewritten %s response: %w", eventType, err)
					}
					root["response"] = encodedResponse
					changed = true
				}
			}
		}
	default:
		return raw, nil
	}
	if !changed {
		return raw, nil
	}
	return common.Marshal(root)
}

func normalizeResponsesSSEOutputItem(
	raw json.RawMessage,
	eventType string,
	mapping responsesFunctionNamespaceMap,
) (json.RawMessage, bool, error) {
	rewritten, changed, err := rewriteResponsesFunctionCallItem(raw, mapping)
	if err != nil {
		return nil, false, err
	}
	if eventType != "response.output_item.added" {
		return rewritten, changed, nil
	}

	var item map[string]json.RawMessage
	if err := common.Unmarshal(rewritten, &item); err != nil {
		return rewritten, changed, nil
	}
	itemType, err := decodeJSONStringField(item, "type")
	if err != nil {
		return nil, false, fmt.Errorf("decode Volcengine Responses SSE item type: %w", err)
	}
	switch itemType {
	case "message":
		if rawContent, ok := item["content"]; ok && !bytes.Equal(bytes.TrimSpace(rawContent), []byte("null")) {
			return rewritten, changed, nil
		}
		item["content"] = json.RawMessage(`[]`)
	case "reasoning":
		if rawSummary, ok := item["summary"]; ok && !bytes.Equal(bytes.TrimSpace(rawSummary), []byte("null")) {
			return rewritten, changed, nil
		}
		item["summary"] = json.RawMessage(`[]`)
	default:
		return rewritten, changed, nil
	}
	encoded, err := common.Marshal(item)
	if err != nil {
		return nil, false, fmt.Errorf("encode normalized Volcengine Responses SSE item: %w", err)
	}
	return encoded, true, nil
}

// isTerminalResponsesSSEEvent reports events that may carry a full response
// object (including output[]) at stream end. Both American spellings of
// cancelled are accepted because upstreams and clients disagree.
func isTerminalResponsesSSEEvent(eventType string) bool {
	switch eventType {
	case "response.completed",
		"response.done",
		"response.incomplete",
		"response.failed",
		"response.cancelled",
		"response.canceled":
		return true
	default:
		return false
	}
}

// responsesSSERewriteReadCloser streams SSE lines, normalizing Ark events and
// rewriting function_call names without buffering the entire stream.
type responsesSSERewriteReadCloser struct {
	scanner *bufio.Scanner
	mapping responsesFunctionNamespaceMap
	pending []byte
	err     error
	closed  bool
	src     io.ReadCloser
}

func newResponsesSSERewriteReadCloser(src io.ReadCloser, mapping responsesFunctionNamespaceMap) *responsesSSERewriteReadCloser {
	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, responsesSSEScannerInitial), responsesSSEScannerMax)
	return &responsesSSERewriteReadCloser{
		scanner: scanner,
		mapping: mapping,
		src:     src,
	}
}

func (r *responsesSSERewriteReadCloser) Read(p []byte) (int, error) {
	if r.err != nil && len(r.pending) == 0 {
		return 0, r.err
	}
	for len(r.pending) == 0 {
		if r.closed {
			return 0, io.EOF
		}
		if !r.scanner.Scan() {
			if err := r.scanner.Err(); err != nil {
				r.err = err
				return 0, err
			}
			r.closed = true
			r.err = io.EOF
			return 0, io.EOF
		}
		line := r.scanner.Text()
		// Preserve blank lines and non-data framing (event:, id:, retry:, :).
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload != "" && payload != "[DONE]" {
				rewritten, err := rewriteResponsesSSEEventJSON([]byte(payload), r.mapping)
				if err != nil {
					r.err = err
					return 0, err
				}
				// Keep a single space after data: when original had content.
				line = "data: " + string(rewritten)
			}
		}
		r.pending = append([]byte(line), '\n')
	}

	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func (r *responsesSSERewriteReadCloser) Close() error {
	r.closed = true
	if r.src != nil {
		return r.src.Close()
	}
	return nil
}
