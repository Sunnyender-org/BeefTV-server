package kitbridge

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

type responseTool struct {
	name, arguments string
	custom          bool
}

// A translated tool call must be usable before a successful terminal can be
// committed. Responses announces identity separately from argument deltas.
func (s *Stream) observeResponsesTools(root gjson.Result) error {
	if s.tools == nil {
		s.tools = make(map[string]*responseTool)
	}
	resolve := func(id, callID string, index gjson.Result) *responseTool {
		var keys []string
		if id != "" {
			keys = append(keys, "id:"+id)
		}
		if callID != "" {
			keys = append(keys, "call:"+callID)
		}
		if index.Exists() {
			keys = append(keys, fmt.Sprintf("output:%d", index.Int()))
		}
		var tool *responseTool
		for _, key := range keys {
			if s.tools[key] != nil {
				tool = s.tools[key]
				break
			}
		}
		if tool == nil {
			tool = &responseTool{}
		}
		for _, key := range keys {
			s.tools[key] = tool
		}
		return tool
	}
	remember := func(item gjson.Result, index gjson.Result) {
		kind := item.Get("type").String()
		if kind != "function_call" && kind != "custom_tool_call" {
			return
		}
		t := resolve(item.Get("id").String(), item.Get("call_id").String(), index)
		if name := item.Get("name").String(); name != "" {
			t.name = name
		}
		t.custom = kind == "custom_tool_call"
		if a := item.Get("arguments"); a.Exists() {
			t.arguments = a.String()
		}
		if t.custom {
			t.arguments = item.Get("input").String()
		}
	}
	kind := root.Get("type").String()
	switch kind {
	case "response.output_item.added", "response.output_item.done":
		remember(root.Get("item"), root.Get("output_index"))
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		t := resolve(root.Get("item_id").String(), root.Get("call_id").String(), root.Get("output_index"))
		if kind == "response.function_call_arguments.delta" {
			t.arguments += root.Get("delta").String()
		} else if a := root.Get("arguments"); a.Exists() {
			t.arguments = a.String()
		}
	case "response.completed", "response.incomplete":
		for i, item := range root.Get("response.output").Array() {
			remember(item, gjson.Parse(fmt.Sprint(i)))
		}
		for _, t := range s.tools {
			if strings.TrimSpace(t.name) == "" {
				return fmt.Errorf("responses function_call has empty name")
			}
			if !t.custom {
				var args any
				if err := common.Unmarshal([]byte(t.arguments), &args); err != nil {
					return fmt.Errorf("responses function_call has invalid JSON arguments")
				}
			}
		}
	}
	return nil
}
