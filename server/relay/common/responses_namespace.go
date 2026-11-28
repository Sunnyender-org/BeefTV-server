package common

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const responsesNamespaceContextKey = "responses_namespace_codec"

type responsesToolIdentity struct{ namespace, name string }

// Request-local: declarations from another request/account must never resolve
// an ambiguous bare call. Native Codex retains namespaces; API-key relays use
// ordinary tool names so an intermediary stripping namespace cannot break replay.
type responsesNamespaceCodec struct {
	qualified map[string]responsesToolIdentity
	leaf      map[string]responsesToolIdentity
	ambiguous map[string]bool
	wire      map[responsesToolIdentity]string
}

func ResetResponsesNamespaces(c *gin.Context) {
	if c != nil {
		c.Set(responsesNamespaceContextKey, (*responsesNamespaceCodec)(nil))
	}
}

func responsesNamespaceWireName(id responsesToolIdentity) string {
	name := id.namespace + "__" + id.name
	valid := len(name) <= 64
	for _, char := range name {
		valid = valid && (char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-')
	}
	if !valid {
		return fmt.Sprintf("bfns_%x", sha256.Sum256([]byte(id.namespace+"\x00"+id.name)))[:61]
	}
	return name
}

// PrepareResponsesNamespaces runs at the final transport boundary, including
// body-passthrough requests. Only declarations justify namespace recovery.
func PrepareResponsesNamespaces(c *gin.Context, raw []byte, flatten bool) ([]byte, error) {
	ResetResponsesNamespaces(c)
	codec := &responsesNamespaceCodec{qualified: map[string]responsesToolIdentity{}, leaf: map[string]responsesToolIdentity{}, ambiguous: map[string]bool{}, wire: map[responsesToolIdentity]string{}}
	type declaration struct {
		id  responsesToolIdentity
		raw json.RawMessage
	}
	var declarations []declaration
	collect := func(tools gjson.Result) error {
		for _, tool := range tools.Array() {
			if tool.Get("type").String() != "namespace" {
				declarations = append(declarations, declaration{responsesToolIdentity{name: tool.Get("name").String()}, json.RawMessage(tool.Raw)})
				continue
			}
			namespace := tool.Get("name").String()
			for _, child := range tool.Get("tools").Array() {
				if flatten && child.Get("type").String() != "function" && child.Get("type").String() != "custom" {
					return fmt.Errorf("unsupported Responses namespace child tool type %q", child.Get("type").String())
				}
				name := child.Get("name").String()
				if namespace == "" || name == "" {
					return fmt.Errorf("Responses namespace tool requires namespace and child names")
				}
				declarations = append(declarations, declaration{responsesToolIdentity{namespace, name}, json.RawMessage(child.Raw)})
			}
		}
		return nil
	}
	if err := collect(gjson.GetBytes(raw, "tools")); err != nil {
		return nil, err
	}
	for _, item := range gjson.GetBytes(raw, "input").Array() {
		if item.Get("type").String() == "additional_tools" {
			if err := collect(item.Get("tools")); err != nil {
				return nil, err
			}
		}
	}
	reserved := map[string]responsesToolIdentity{}
	for _, declaration := range declarations {
		id := declaration.id
		if previous, ok := codec.leaf[id.name]; ok && previous != id {
			codec.ambiguous[id.name] = true
		}
		codec.leaf[id.name] = id
		if id.namespace == "" {
			reserved[id.name] = id
		}
	}
	for _, declaration := range declarations {
		id := declaration.id
		if id.namespace == "" {
			continue
		}
		alias := responsesNamespaceWireName(id)
		if previous, ok := reserved[alias]; ok && previous != id && flatten {
			return nil, fmt.Errorf("Responses namespace tool name collision: %s", alias)
		}
		if previous, ok := reserved[alias]; ok && previous != id && !flatten {
			delete(codec.qualified, alias)
			codec.ambiguous[alias] = true
		}
		reserved[alias] = id
		codec.wire[id] = alias
		for _, key := range []string{alias, id.namespace + "." + id.name} {
			if !flatten {
				if previous, ok := reserved[key]; ok && previous != id {
					delete(codec.qualified, key)
					codec.ambiguous[key] = true
					continue
				}
				if codec.ambiguous[key] {
					continue
				}
			}
			if previous, ok := codec.qualified[key]; ok && previous != id {
				if flatten {
					return nil, fmt.Errorf("Responses namespace qualified name collision: %s", key)
				}
				delete(codec.qualified, key)
				codec.ambiguous[key] = true
				continue
			}
			codec.qualified[key] = id
		}
	}
	if len(codec.wire) == 0 {
		return raw, nil
	}
	if c != nil {
		c.Set(responsesNamespaceContextKey, codec)
	}
	if flatten {
		var tools []json.RawMessage
		positions := map[string]int{}
		for _, declaration := range declarations {
			tool, name := []byte(declaration.raw), declaration.id.name
			if declaration.id.namespace != "" {
				name = codec.wire[declaration.id]
				var err error
				tool, err = sjson.SetBytes(tool, "name", name)
				if err != nil {
					return nil, err
				}
				tool, err = sjson.DeleteBytes(tool, "namespace")
				if err != nil {
					return nil, err
				}
			}
			if name != "" {
				if position, ok := positions[name]; ok {
					tools[position] = tool // Later declaration updates the same tool.
					continue
				}
				positions[name] = len(tools)
			}
			tools = append(tools, tool)
		}
		encoded, err := appcommon.Marshal(tools)
		if err != nil {
			return nil, err
		}
		raw, err = sjson.SetRawBytes(raw, "tools", encoded)
		if err != nil {
			return nil, err
		}
	}
	input := make([]json.RawMessage, 0)
	changed := false
	for _, item := range gjson.GetBytes(raw, "input").Array() {
		if flatten && item.Get("type").String() == "additional_tools" {
			changed = true
			continue
		}
		updated, err := codec.rewriteCall([]byte(item.Raw), flatten)
		if err != nil {
			return nil, err
		}
		changed = changed || !bytes.Equal(updated, []byte(item.Raw))
		input = append(input, updated)
	}
	if changed {
		encoded, err := appcommon.Marshal(input)
		if err != nil {
			return nil, err
		}
		var errSet error
		raw, errSet = sjson.SetRawBytes(raw, "input", encoded)
		if errSet != nil {
			return nil, errSet
		}
	}
	if flatten {
		choice := gjson.GetBytes(raw, "tool_choice")
		if choice.IsObject() {
			updated, err := codec.rewriteToolChoice([]byte(choice.Raw))
			if err != nil {
				return nil, err
			}
			return sjson.SetRawBytes(raw, "tool_choice", updated)
		}
	}
	return raw, nil
}

func (codec *responsesNamespaceCodec) rewriteToolChoice(raw []byte) ([]byte, error) {
	updated, err := codec.rewriteCall(raw, true)
	if err != nil {
		return nil, err
	}
	for index, tool := range gjson.GetBytes(updated, "tools").Array() {
		child, err := codec.rewriteToolChoice([]byte(tool.Raw))
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(child, []byte(tool.Raw)) {
			updated, err = sjson.SetRawBytes(updated, fmt.Sprintf("tools.%d", index), child)
			if err != nil {
				return nil, err
			}
		}
	}
	return updated, nil
}

func (codec *responsesNamespaceCodec) rewriteCall(raw []byte, toWire bool) ([]byte, error) {
	kind := gjson.GetBytes(raw, "type").String()
	if kind != "function_call" && kind != "custom_tool_call" && kind != "function" && kind != "custom" {
		return raw, nil
	}
	name := gjson.GetBytes(raw, "name").String()
	namespace := gjson.GetBytes(raw, "namespace").String()
	id := responsesToolIdentity{namespace, name}
	_, known := codec.wire[id]
	if namespace == "" {
		id, known = codec.qualified[name]
		if !known && !codec.ambiguous[name] {
			id, known = codec.leaf[name]
			known = known && id.namespace != ""
		}
	}
	if !known || !toWire && namespace != "" {
		return raw, nil
	}
	if toWire {
		updated, err := sjson.SetBytes(raw, "name", codec.wire[id])
		if err != nil {
			return nil, err
		}
		return sjson.DeleteBytes(updated, "namespace")
	}
	updated, err := sjson.SetBytes(raw, "name", id.name)
	if err != nil {
		return nil, err
	}
	return sjson.SetBytes(updated, "namespace", id.namespace)
}

func (codec *responsesNamespaceCodec) rewriteResponse(raw []byte) ([]byte, error) {
	for _, path := range []string{"item", "output", "response.output"} {
		value := gjson.GetBytes(raw, path)
		if value.IsObject() {
			updated, err := codec.rewriteCall([]byte(value.Raw), false)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(updated, []byte(value.Raw)) {
				raw, err = sjson.SetRawBytes(raw, path, updated)
				if err != nil {
					return nil, err
				}
			}
		} else if value.IsArray() {
			for index, item := range value.Array() {
				updated, err := codec.rewriteCall([]byte(item.Raw), false)
				if err != nil {
					return nil, err
				}
				if !bytes.Equal(updated, []byte(item.Raw)) {
					raw, err = sjson.SetRawBytes(raw, fmt.Sprintf("%s.%d", path, index), updated)
					if err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return raw, nil
}

// RestoreResponsesNamespaces covers both JSON and SSE before the normal relay
// parser. The streaming reader owns no goroutine; closing it closes upstream.
func RestoreResponsesNamespaces(c *gin.Context, response *http.Response) error {
	if c == nil || response == nil || response.Body == nil || response.StatusCode != http.StatusOK {
		return nil
	}
	value, _ := c.Get(responsesNamespaceContextKey)
	codec, _ := value.(*responsesNamespaceCodec)
	if codec == nil {
		return nil
	}
	upstream := response.Body
	if !strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "text/event-stream") {
		raw, err := io.ReadAll(upstream)
		_ = upstream.Close()
		if err != nil {
			return err
		}
		updated, err := codec.rewriteResponse(raw)
		if err != nil {
			return err
		}
		response.Body = io.NopCloser(bytes.NewReader(updated))
		response.ContentLength = int64(len(updated))
	} else {
		scanner := bufio.NewScanner(upstream)
		limit := 64 << 20
		if constant.StreamScannerMaxBufferMB > 0 {
			limit = constant.StreamScannerMaxBufferMB << 20
		}
		scanner.Buffer(make([]byte, 64<<10), limit)
		response.Body = &responsesNamespaceStream{upstream: upstream, scanner: scanner, codec: codec}
		response.ContentLength = -1
	}
	response.Header.Del("Content-Length")
	return nil
}

type responsesNamespaceStream struct {
	upstream io.ReadCloser
	scanner  *bufio.Scanner
	codec    *responsesNamespaceCodec
	pending  []byte
}

func (stream *responsesNamespaceStream) Read(output []byte) (int, error) {
	if len(output) == 0 {
		return 0, nil
	}
	if len(stream.pending) == 0 {
		if !stream.scanner.Scan() {
			if err := stream.scanner.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		line := stream.scanner.Bytes()
		if bytes.HasPrefix(line, []byte("data:")) {
			updated, err := stream.codec.rewriteResponse(bytes.TrimSpace(line[5:]))
			if err != nil {
				return 0, err
			}
			line = append([]byte("data: "), updated...)
		}
		stream.pending = append(append([]byte(nil), line...), '\n')
	}
	count := copy(output, stream.pending)
	stream.pending = stream.pending[count:]
	return count, nil
}

func (stream *responsesNamespaceStream) Close() error {
	return stream.upstream.Close()
}
