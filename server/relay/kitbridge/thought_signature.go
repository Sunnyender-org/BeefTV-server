package kitbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// RelayKit v0.3.0 drops the Gemini function-call signature extension. Keep
// the opaque value at the host boundary, attached to the same tool occurrence.
// Other protocol conversions must not receive Google's private extension.
func geminiChatPair(from, to types.RelayFormat) bool {
	return from == types.RelayFormatGemini && to == types.RelayFormatOpenAI ||
		from == types.RelayFormatOpenAI && to == types.RelayFormatGemini
}

type signatureCall struct {
	group, ordinal, index                int
	id, name, args                       string
	signature, path                      string
	partial, continuing                  bool
	emitted                              bool
	argsPresent, partialShape, ambiguous bool
	partialArgs                          json.RawMessage
	argumentsConflict                    bool
}

func signatureCalls(raw []byte, format types.RelayFormat, request, stream bool) ([]signatureCall, error) {
	var calls []signatureCall
	add := func(container gjson.Result, prefix string, group int) error {
		ordinal := 0
		for i, item := range container.Array() {
			var call signatureCall
			call.group, call.ordinal = group, ordinal
			if format == types.RelayFormatOpenAI {
				if item.Get("type").String() != "" && item.Get("type").String() != "function" {
					continue
				}
				call.id, call.name, call.args = item.Get("id").String(), item.Get("function.name").String(), item.Get("function.arguments").String()
				// Match the pinned Chat->Gemini allocator: nil index means the
				// position in this delta, including more than one index-less call.
				call.index = i
				if index := item.Get("index"); index.Exists() && index.Type != gjson.Null {
					call.index = int(index.Int())
				}
				call.path = fmt.Sprintf("%s.%d.extra_content.google.thought_signature", prefix, i)
			} else {
				fn := item.Get("functionCall")
				if !fn.IsObject() {
					continue
				}
				call.id, call.name, call.args = fn.Get("id").String(), fn.Get("name").String(), fn.Get("args").Raw
				// Gemini args is optional. RelayKit serializes its absent map as
				// JSON null; compare that existing representation, not a wildcard.
				if !fn.Get("args").Exists() {
					call.args = "null"
				}
				call.continuing = fn.Get("willContinue").Bool()
				call.partial = fn.Get("willContinue").Exists() && fn.Get("willContinue").Type != gjson.Null || len(fn.Get("partialArgs").Array()) > 0
				call.argsPresent = fn.Get("args").Exists()
				call.partialShape = fn.Get("willContinue").Exists() && fn.Get("willContinue").Type != gjson.Null || fn.Get("partialArgs").IsArray()
				call.partialArgs = json.RawMessage(fn.Get("partialArgs").Raw)
				call.path = fmt.Sprintf("%s.%d.thoughtSignature", prefix, i)
			}
			sig := gjson.GetBytes(raw, call.path)
			if sig.Exists() && sig.Type != gjson.Null {
				if sig.Type != gjson.String {
					return fmt.Errorf("function-call thought signature must be a string")
				}
				call.signature = sig.String()
			}
			calls = append(calls, call)
			ordinal++
		}
		return nil
	}
	root := gjson.ParseBytes(raw)
	if request {
		field, child := "messages", "tool_calls"
		if format == types.RelayFormatGemini {
			field, child = "contents", "parts"
		}
		for i, item := range root.Get(field).Array() {
			if err := add(item.Get(child), fmt.Sprintf("%s.%d.%s", field, i, child), 0); err != nil {
				return nil, err
			}
		}
		// Message boundaries can change during conversion; tool history order cannot.
		for i := range calls {
			calls[i].ordinal = i
		}
	} else {
		field, child := "choices", "message.tool_calls"
		if stream {
			child = "delta.tool_calls"
		}
		if format == types.RelayFormatGemini {
			field, child = "candidates", "content.parts"
		}
		for i, item := range root.Get(field).Array() {
			if err := add(item.Get(child), fmt.Sprintf("%s.%d.%s", field, i, child), int(item.Get("index").Int())); err != nil {
				return nil, err
			}
		}
	}
	return calls, nil
}

func sameArguments(a, b string) bool {
	left, err := canonicalSignatureArguments([]byte(a))
	if err != nil {
		return false
	}
	right, err := canonicalSignatureArguments([]byte(b))
	return err == nil && bytes.Equal(left, right)
}

// Keep numbers as JSON numbers rather than float64: adjacent integers above
// 2^53 must never compare equal and authorize attaching another call's signature.
func canonicalSignatureArguments(raw []byte) ([]byte, error) {
	switch common.GetJsonType(raw) {
	case "object":
		var object map[string]json.RawMessage
		if err := common.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
		for key, value := range object {
			converted, err := canonicalSignatureArguments(value)
			if err != nil {
				return nil, err
			}
			object[key] = converted
		}
		return common.Marshal(object)
	case "array":
		var array []json.RawMessage
		if err := common.Unmarshal(raw, &array); err != nil {
			return nil, err
		}
		for i, value := range array {
			converted, err := canonicalSignatureArguments(value)
			if err != nil {
				return nil, err
			}
			array[i] = converted
		}
		return common.Marshal(array)
	case "number":
		var number json.Number
		if err := common.Unmarshal(raw, &number); err != nil {
			return nil, err
		}
		return canonicalSignatureNumber(number.String())
	default:
		var value any
		if err := common.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return common.Marshal(value)
	}
}

// Normalize decimal significand/exponent, without constructing 10^exponent.
// Space is bounded by the input length even for a very large exponent value.
func canonicalSignatureNumber(number string) ([]byte, error) {
	exponent := new(big.Int)
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		if _, ok := exponent.SetString(number[i+1:], 10); !ok {
			return nil, fmt.Errorf("invalid function-call argument number")
		}
		number = number[:i]
	}
	sign := ""
	if strings.HasPrefix(number, "-") {
		sign, number = "-", number[1:]
	}
	fractionDigits := 0
	if i := strings.IndexByte(number, '.'); i >= 0 {
		fractionDigits = len(number) - i - 1
		number = number[:i] + number[i+1:]
	}
	number = strings.TrimLeft(number, "0")
	if number == "" {
		return common.Marshal(json.Number("0"))
	}
	digits := strings.TrimRight(number, "0")
	exponent.Add(exponent, big.NewInt(int64(len(number)-len(digits)-fractionDigits)))
	return common.Marshal(json.Number(sign + digits + "e" + exponent.String()))
}

func matchSignedCall(source, target signatureCall) error {
	if source.id != "" && source.id != target.id || source.name != target.name ||
		!sameArguments(source.args, target.args) {
		return fmt.Errorf("function-call thought signature identity or arguments changed during conversion")
	}
	return nil
}

func restoreThoughtSignatures(raw, converted []byte, from, to types.RelayFormat, request bool) ([]byte, error) {
	if !geminiChatPair(from, to) {
		return converted, nil
	}
	source, err := signatureCalls(raw, from, request, false)
	if err != nil {
		return nil, err
	}
	signed := false
	for _, call := range source {
		signed = signed || call.signature != ""
	}
	if !signed {
		return converted, nil // retain the existing unsigned-history bypass policy
	}
	target, err := signatureCalls(converted, to, request, false)
	if err != nil {
		return nil, err
	}
	if len(source) != len(target) {
		return nil, fmt.Errorf("function-call thought signature occurrence count changed during conversion")
	}
	targetByOccurrence := make(map[signatureSlot]signatureCall, len(target))
	for _, call := range target {
		key := signatureSlot{call.group, call.ordinal}
		if _, exists := targetByOccurrence[key]; exists {
			return nil, fmt.Errorf("function-call thought signature occurrence is ambiguous")
		}
		targetByOccurrence[key] = call
	}
	seen := make(map[signatureSlot]bool, len(source))
	for _, call := range source {
		key := signatureSlot{call.group, call.ordinal}
		if seen[key] {
			return nil, fmt.Errorf("function-call thought signature source occurrence is ambiguous")
		}
		seen[key] = true
		if call.signature == "" {
			continue
		}
		matching, exists := targetByOccurrence[key]
		if !exists {
			return nil, fmt.Errorf("function-call thought signature occurrence changed during conversion")
		}
		if err = matchSignedCall(call, matching); err != nil {
			return nil, err
		}
		converted, err = sjson.SetBytes(converted, matching.path, call.signature)
		if err != nil {
			return nil, err
		}
	}
	return converted, nil
}

type signatureSlot struct{ group, index int }
type signatureID struct {
	group int
	id    string
}

// This state belongs to one Stream, never to shared conversion metadata or a
// Gin context reused by channel retries. Tool names alone are not identities.
type streamThoughtSignatures struct {
	from, to types.RelayFormat
	bySlot   map[signatureSlot]*signatureCall
	byID     map[signatureID]*signatureCall
	ordered  map[int][]*signatureCall
	pending  map[int]*signatureCall
}

func newStreamThoughtSignatures(from, to types.RelayFormat) *streamThoughtSignatures {
	if !geminiChatPair(from, to) {
		return nil
	}
	return &streamThoughtSignatures{from: from, to: to, bySlot: map[signatureSlot]*signatureCall{}, byID: map[signatureID]*signatureCall{}, ordered: map[int][]*signatureCall{}, pending: map[int]*signatureCall{}}
}

func (s *streamThoughtSignatures) observe(raw []byte) error {
	if s == nil {
		return nil
	}
	calls, err := signatureCalls(raw, s.from, false, true)
	if err != nil {
		return err
	}
	for _, incoming := range calls {
		var call *signatureCall
		if incoming.id != "" {
			call = s.byID[signatureID{incoming.group, incoming.id}]
		}
		if s.from == types.RelayFormatOpenAI {
			slot := signatureSlot{incoming.group, incoming.index}
			if call != nil && call.index != incoming.index {
				return fmt.Errorf("function-call thought signature tool id changed index")
			}
			if call == nil {
				call = s.bySlot[slot]
				if call != nil && incoming.id != "" && call.id != "" && call.id != incoming.id {
					// Compatibility gateways reuse an index for a new occurrence.
					// The old ID remains bound to its own immutable occurrence.
					call = nil
				}
			}
			if call != nil && call.emitted {
				return fmt.Errorf("function-call thought signature received data after completion")
			}
			if call == nil {
				call = s.add(incoming)
			}
			s.bySlot[slot] = call
			call.args += incoming.args
		} else {
			if call != nil && call.emitted && (call.signature != "" || incoming.signature != "") {
				return fmt.Errorf("function-call thought signature received data after completion")
			}
			if call == nil {
				call = s.pending[incoming.group]
				if call != nil && incoming.id == "" && (incoming.argsPresent || !incoming.partialShape) {
					call.ambiguous = true
				}
			}
			if call == nil {
				call = s.add(incoming)
			}
			if call.partial || incoming.partial {
				call.args, err = accumulateSignaturePartialArguments(call.args, incoming.partialArgs)
				if err != nil {
					return err
				}
				if incoming.argsPresent && !sameArguments(call.args, incoming.args) {
					call.argumentsConflict = true
				}
			} else if incoming.args != "" {
				if call.emitted && !sameArguments(call.args, incoming.args) {
					return fmt.Errorf("function-call thought signature arguments changed after completion")
				}
				call.args = incoming.args
			}
			call.partial = call.partial || incoming.partial
			if incoming.continuing {
				s.pending[incoming.group] = call
			} else {
				delete(s.pending, incoming.group)
			}
		}
		if incoming.id != "" {
			if call.id != "" && call.id != incoming.id {
				return fmt.Errorf("function-call thought signature changed tool id")
			}
			call.id = incoming.id
			s.byID[signatureID{incoming.group, incoming.id}] = call
		}
		if incoming.name != "" {
			if call.name != "" && call.name != incoming.name {
				return fmt.Errorf("function-call thought signature changed tool name")
			}
			call.name = incoming.name
		}
		if incoming.signature != "" {
			if call.signature != "" && call.signature != incoming.signature {
				return fmt.Errorf("function-call thought signature changed opaque value")
			}
			call.signature = incoming.signature
		}
		if call.ambiguous && call.signature != "" {
			return fmt.Errorf("function-call thought signature pending occurrence is ambiguous")
		}
		if call.argumentsConflict && call.signature != "" {
			return fmt.Errorf("function-call thought signature full arguments disagree with accumulated partial arguments")
		}
	}
	return nil
}

// Independently reconstruct the raw partial values for signature validation.
// The pinned converter owns emitted arguments; this check catches any semantic
// change, especially its float64 numberValue rounding, before adding a signature.
func accumulateSignaturePartialArguments(arguments string, raw json.RawMessage) (string, error) {
	if arguments == "" {
		arguments = "{}"
	}
	if len(raw) == 0 {
		return arguments, nil
	}
	var partials []struct {
		Path   string          `json:"jsonPath"`
		String *string         `json:"stringValue"`
		Number json.RawMessage `json:"numberValue"`
		Bool   *bool           `json:"boolValue"`
		Null   json.RawMessage `json:"nullValue"`
	}
	if err := common.Unmarshal(raw, &partials); err != nil {
		return "", err
	}
	for _, partial := range partials {
		path, err := signaturePartialPath(partial.Path)
		if err != nil {
			return "", err
		}
		var value json.RawMessage
		switch {
		case partial.String != nil:
			value, err = common.Marshal(*partial.String)
		case len(partial.Number) > 0 && string(partial.Number) != "null":
			value = partial.Number // keep the original number, never float64
		case partial.Bool != nil:
			value, err = common.Marshal(*partial.Bool)
		case len(partial.Null) > 0:
			value = json.RawMessage("null")
		default:
			continue
		}
		if err != nil {
			return "", err
		}
		updated, err := setSignaturePartialValue(json.RawMessage(arguments), path, value, partial.String != nil)
		if err != nil {
			return "", err
		}
		arguments = string(updated)
	}
	return arguments, nil
}

type signaturePartialSegment struct {
	member  string
	index   int
	indexed bool
}

// Support the pinned library's member/quoted-member/array JSONPath selectors
// and the same 4095 maximum array index; do not expand arbitrary expressions.
func signaturePartialPath(path string) ([]signaturePartialSegment, error) {
	path = strings.TrimSpace(path)
	invalid := fmt.Errorf("unsupported Gemini partial argument path")
	if path == "" || path[0] != '$' {
		return nil, invalid
	}
	var segments []signaturePartialSegment
	for offset := 1; offset < len(path); {
		switch path[offset] {
		case '.':
			offset++
			start := offset
			for offset < len(path) && path[offset] != '.' && path[offset] != '[' {
				offset++
			}
			member := path[start:offset]
			if member == "" || strings.ContainsAny(member, "]*?") {
				return nil, invalid
			}
			segments = append(segments, signaturePartialSegment{member: member})
		case '[':
			offset++
			if offset >= len(path) {
				return nil, invalid
			}
			if quote := path[offset]; quote == '\'' || quote == '"' {
				start := offset
				offset++
				for offset < len(path) && path[offset] != quote {
					if path[offset] == '\\' {
						offset++
					}
					offset++
				}
				if offset >= len(path) {
					return nil, invalid
				}
				raw := path[start : offset+1]
				if quote == '\'' {
					raw = `"` + strings.ReplaceAll(strings.ReplaceAll(raw[1:len(raw)-1], `"`, `\"`), `\'`, `'`) + `"`
				}
				var member string
				if err := common.Unmarshal([]byte(raw), &member); err != nil {
					return nil, invalid
				}
				offset++
				if offset >= len(path) || path[offset] != ']' {
					return nil, invalid
				}
				offset++
				segments = append(segments, signaturePartialSegment{member: member})
			} else {
				start := offset
				for offset < len(path) && path[offset] >= '0' && path[offset] <= '9' {
					offset++
				}
				if start == offset || offset >= len(path) || path[offset] != ']' {
					return nil, invalid
				}
				index, err := strconv.Atoi(path[start:offset])
				if err != nil || index > 4095 {
					return nil, invalid
				}
				offset++
				segments = append(segments, signaturePartialSegment{index: index, indexed: true})
			}
		default:
			return nil, invalid
		}
	}
	if len(segments) == 0 || segments[0].indexed {
		return nil, invalid
	}
	return segments, nil
}

func setSignaturePartialValue(raw json.RawMessage, path []signaturePartialSegment, value json.RawMessage, appendString bool) (json.RawMessage, error) {
	if len(path) == 0 {
		if appendString && common.GetJsonType(raw) == "string" {
			var previous, next string
			if err := common.Unmarshal(raw, &previous); err != nil {
				return nil, err
			}
			if err := common.Unmarshal(value, &next); err != nil {
				return nil, err
			}
			return common.Marshal(previous + next)
		}
		return value, nil
	}
	segment := path[0]
	kind := common.GetJsonType(raw)
	if segment.indexed {
		var array []json.RawMessage
		if len(raw) != 0 && kind != "null" {
			if kind != "array" {
				return nil, fmt.Errorf("Gemini partial argument array traverses a different type")
			}
			if err := common.Unmarshal(raw, &array); err != nil {
				return nil, err
			}
		}
		for len(array) <= segment.index {
			array = append(array, nil)
		}
		updated, err := setSignaturePartialValue(array[segment.index], path[1:], value, appendString)
		if err != nil {
			return nil, err
		}
		array[segment.index] = updated
		return common.Marshal(array)
	}
	object := map[string]json.RawMessage{}
	if len(raw) != 0 && kind != "null" {
		if kind != "object" {
			return nil, fmt.Errorf("Gemini partial argument member traverses a different type")
		}
		if err := common.Unmarshal(raw, &object); err != nil {
			return nil, err
		}
	}
	updated, err := setSignaturePartialValue(object[segment.member], path[1:], value, appendString)
	if err != nil {
		return nil, err
	}
	object[segment.member] = updated
	return common.Marshal(object)
}

func (s *streamThoughtSignatures) add(incoming signatureCall) *signatureCall {
	call := &signatureCall{group: incoming.group, ordinal: len(s.ordered[incoming.group]), index: incoming.index}
	s.ordered[incoming.group] = append(s.ordered[incoming.group], call)
	return call
}

func (s *streamThoughtSignatures) patch(out Output) (Output, error) {
	if s == nil {
		return out, nil
	}
	target, err := signatureCalls(out.Data, s.to, false, true)
	if err != nil {
		return out, err
	}
	for _, incoming := range target {
		call := s.byID[signatureID{incoming.group, incoming.id}]
		if call == nil {
			index := incoming.ordinal
			if s.to == types.RelayFormatOpenAI {
				index = incoming.index
			}
			if index < len(s.ordered[incoming.group]) && index >= 0 {
				call = s.ordered[incoming.group][index]
			}
		}
		if call == nil {
			return out, fmt.Errorf("function-call thought signature output has no matching occurrence")
		}
		if call.signature != "" {
			if s.to == types.RelayFormatOpenAI && call.ordinal != incoming.index {
				return out, fmt.Errorf("function-call thought signature output tool index changed")
			}
			if err = matchSignedCall(*call, incoming); err != nil {
				return out, err
			}
			out.Data, err = sjson.SetBytes(out.Data, incoming.path, call.signature)
			if err != nil {
				return out, err
			}
		}
		call.emitted = true
	}
	return out, nil
}
