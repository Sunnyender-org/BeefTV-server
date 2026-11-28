package kitbridge

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	kd "github.com/QuantumNous/new-api/relaykit/dto"
	kit "github.com/QuantumNous/new-api/relaykit/relayconvert"
	cm "github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kt "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func responseDTO(f kt.RelayFormat, stream bool) (any, error) {
	switch f {
	case kt.RelayFormatOpenAI:
		if stream {
			return &kd.ChatCompletionsStreamResponse{}, nil
		}
		return &kd.OpenAITextResponse{}, nil
	case kt.RelayFormatOpenAIResponses:
		if stream {
			return &kd.ResponsesStreamResponse{}, nil
		}
		return &kd.OpenAIResponsesResponse{}, nil
	case kt.RelayFormatClaude:
		return &kd.ClaudeResponse{}, nil
	case kt.RelayFormatGemini:
		return &kd.GeminiChatResponse{}, nil
	default:
		return nil, fmt.Errorf("unsupported response format %q", f)
	}
}

// Output is provider JSON plus the SSE event name when the target uses names.
type Output struct {
	Event string
	Data  []byte
}

func output(v any) (Output, error) {
	if event, ok := v.(kit.ChatToResponsesStreamEvent); ok {
		v = event.Payload
	}
	b, err := common.Marshal(v)
	return Output{Event: gjson.GetBytes(b, "type").String(), Data: b}, err
}

func ConvertResponse(c *gin.Context, info *rc.RelayInfo, from, to types.RelayFormat, raw []byte) (Output, *dto.Usage, error) {
	in, err := responseDTO(kt.RelayFormat(from), false)
	if err != nil {
		return Output{}, nil, err
	}
	if err = common.Unmarshal(raw, in); err != nil {
		return Output{}, nil, err
	}
	r, err := kit.ConvertResponse(Context(c), Meta(c, info), kt.RelayFormat(to), in)
	if err != nil {
		return Output{}, nil, err
	}
	usage, err := Usage(r.Usage)
	if err != nil {
		return Output{}, nil, err
	}
	o, err := output(r.Value)
	if err == nil {
		o.Data, err = restoreThoughtSignatures(raw, o.Data, from, to, false)
	}
	if err == nil {
		o, err = patchWireUsage(o, to, usage)
	}
	return o, usage, err
}

type Stream struct {
	state          *kit.ResponseStreamState
	meta           *cm.Values
	from           types.RelayFormat
	terminal       bool
	closed         bool
	tools          map[string]*responseTool
	announcedTools map[string]bool
	signatures     *streamThoughtSignatures
	Text           strings.Builder
}

func NewStream(c *gin.Context, info *rc.RelayInfo, from, to types.RelayFormat, id string) (*Stream, error) {
	m := Meta(c, info)
	s, err := kit.NewResponseStreamState(kt.RelayFormat(from), kt.RelayFormat(to), kit.ResponseStreamOptions{ID: id, Model: m.UpstreamModelName, IncludeUsage: true, EmitSequenceNumber: true})
	if err != nil {
		return nil, err
	}
	return &Stream{state: s, meta: m, from: from, signatures: newStreamThoughtSignatures(from, to)}, nil
}

func (s *Stream) Usage() (*dto.Usage, error) { return Usage(s.state.Usage()) }

func (s *Stream) SetUsage(usage *dto.Usage) error {
	var converted kd.Usage
	if err := Copy(usage, &converted); err != nil {
		return err
	}
	s.state.SetUsage(&converted)
	return nil
}

func (s *Stream) Consume(c *gin.Context, raw []byte) ([]Output, error) {
	if s.closed {
		return nil, fmt.Errorf("stream conversion already finalized")
	}
	if err := s.signatures.observe(raw); err != nil {
		return nil, err
	}
	in, err := responseDTO(kt.RelayFormat(s.from), true)
	if err != nil {
		return nil, err
	}
	if err = common.Unmarshal(raw, in); err != nil {
		return nil, err
	}
	root := gjson.ParseBytes(raw)
	if s.from == types.RelayFormatOpenAIResponses {
		if kind := root.Get("type").String(); kind == "response.completed" || kind == "response.incomplete" {
			if !root.Get("response").IsObject() {
				return nil, fmt.Errorf("Responses terminal event requires a response object")
			}
		}
		if err := s.observeResponsesTools(root); err != nil {
			return nil, err
		}
	}
	switch s.from {
	case types.RelayFormatOpenAI:
		for _, choice := range root.Get("choices").Array() {
			if choice.Get("finish_reason").Type == gjson.String {
				s.terminal = true
			}
			s.Text.WriteString(choice.Get("delta.content").String())
			s.Text.WriteString(choice.Get("delta.reasoning_content").String())
			for _, call := range choice.Get("delta.tool_calls").Array() {
				s.Text.WriteString(call.Get("function.arguments").String())
			}
		}
	case types.RelayFormatClaude:
		if root.Get("type").String() == "message_stop" {
			s.terminal = true
		}
		s.Text.WriteString(root.Get("delta.text").String())
		s.Text.WriteString(root.Get("delta.thinking").String())
		s.Text.WriteString(root.Get("delta.partial_json").String())
	case types.RelayFormatGemini:
		for _, candidate := range root.Get("candidates").Array() {
			if candidate.Get("finishReason").String() != "" {
				s.terminal = true
			}
			for _, part := range candidate.Get("content.parts").Array() {
				s.Text.WriteString(part.Get("text").String())
				s.Text.WriteString(part.Get("functionCall.args").Raw)
			}
		}
	case types.RelayFormatOpenAIResponses:
		t := root.Get("type").String()
		if t == "response.completed" || t == "response.incomplete" {
			s.terminal = true
		}
		s.Text.WriteString(root.Get("delta").String())
	}
	// RelayKit v0.3.0's Chat->Claude stage drops text when it shares a chunk
	// with tool_calls. Separate independent deltas before that stage; retain
	// usage and finish_reason on the tool chunk, never fabricate a terminal.
	var inputs []any
	if s.state.To == kt.RelayFormatClaude {
		if gemini, ok := in.(*kd.GeminiChatResponse); ok {
			var texts kd.GeminiChatResponse
			if err := Copy(gemini, &texts); err != nil {
				return nil, err
			}
			mixed := false
			for i := range gemini.Candidates {
				var textParts, otherParts []kd.GeminiPart
				for _, p := range gemini.Candidates[i].Content.Parts {
					if p.FunctionCall == nil {
						textParts = append(textParts, p)
					} else {
						otherParts = append(otherParts, p)
					}
				}
				if len(textParts) > 0 && len(otherParts) > 0 {
					mixed = true
					gemini.Candidates[i].Content.Parts = otherParts
					texts.Candidates[i].Content.Parts = textParts
					texts.Candidates[i].FinishReason = nil
				} else {
					texts.Candidates[i].Content.Parts = nil
					texts.Candidates[i].FinishReason = nil
				}
			}
			if mixed {
				texts.UsageMetadata = kd.GeminiUsageMetadata{}
				inputs = append(inputs, &texts)
			}
		}
		if chat, ok := in.(*kd.ChatCompletionsStreamResponse); ok {
			var texts kd.ChatCompletionsStreamResponse
			if err := Copy(chat, &texts); err != nil {
				return nil, err
			}
			mixed := false
			for i := range chat.Choices {
				if len(chat.Choices[i].Delta.ToolCalls) > 0 && chat.Choices[i].Delta.GetContentString() != "" {
					mixed = true
					chat.Choices[i].Delta.SetContentString("")
					texts.Choices[i].Delta.ToolCalls = nil
					texts.Choices[i].FinishReason = nil
				} else {
					texts.Choices[i].Delta.SetContentString("")
					texts.Choices[i].Delta.ToolCalls = nil
					texts.Choices[i].FinishReason = nil
				}
			}
			if mixed {
				texts.Usage = nil
				inputs = append(inputs, &texts)
			}
		}
	}
	inputs = append(inputs, in)
	var outputs []Output
	for _, input := range inputs {
		converted, err := kit.ConvertStreamResponseChunk(Context(c), s.meta, s.state, input)
		if err != nil {
			return nil, err
		}
		for _, r := range converted {
			o, err := output(r.Value)
			if err != nil {
				return nil, err
			}
			outputs = append(outputs, o)
		}
	}
	for i := range outputs {
		var err error
		outputs[i], err = s.normalizeOutput(outputs[i])
		if err != nil {
			return nil, err
		}
	}
	return outputs, nil
}

func (s *Stream) Finalize(c *gin.Context, successful bool) ([]Output, error) {
	if s.closed {
		return nil, nil
	}
	s.closed = true
	if !successful || !s.terminal {
		r, _ := s.state.FailResponsesStream("upstream_read_error", "Upstream stream ended before a valid terminal event.", "")
		var out []Output
		for _, v := range r {
			o, err := output(v.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, fmt.Errorf("upstream stream ended without a valid terminal event")
	}
	r, err := kit.FinalizeStreamResponse(Context(c), s.meta, s.state)
	if err != nil {
		return nil, err
	}
	var out []Output
	for _, v := range r {
		o, err := output(v.Value)
		if err == nil {
			o, err = s.normalizeOutput(o)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Stream) normalizeOutput(out Output) (Output, error) {
	out, err := s.signatures.patch(out)
	if err != nil {
		return out, err
	}
	usage, err := s.Usage()
	if err != nil {
		return out, err
	}
	out, err = patchWireUsage(out, types.RelayFormat(s.state.To), usage)
	if err != nil {
		return out, err
	}
	// RelayKit v0.3.0 omits an empty reasoning summary. Responses clients
	// require the array to accept the item before its summary deltas arrive,
	// matching the host ResponsesOutput marshaler's existing contract.
	if s.state.To == kt.RelayFormatOpenAIResponses &&
		(out.Event == "response.output_item.added" || out.Event == "response.output_item.done") &&
		gjson.GetBytes(out.Data, "item.type").String() == "reasoning" &&
		!gjson.GetBytes(out.Data, "item.summary").IsArray() {
		out.Data, err = sjson.SetBytes(out.Data, "item.summary", []any{})
		return out, err
	}
	if s.state.To != kt.RelayFormatOpenAI {
		return out, nil
	}
	if s.announcedTools == nil {
		s.announcedTools = make(map[string]bool)
	}
	for ci, choice := range gjson.GetBytes(out.Data, "choices").Array() {
		for ti, tool := range choice.Get("delta.tool_calls").Array() {
			key := fmt.Sprintf("%d:%d", choice.Get("index").Int(), tool.Get("index").Int())
			path := fmt.Sprintf("choices.%d.delta.tool_calls.%d", ci, ti)
			if s.announcedTools[key] {
				for _, field := range []string{"id", "type", "function.name"} {
					out.Data, err = sjson.DeleteBytes(out.Data, path+"."+field)
					if err != nil {
						return out, err
					}
				}
			} else if tool.Get("id").String() != "" || tool.Get("function.name").String() != "" {
				s.announcedTools[key] = true
			}
		}
	}
	return out, nil
}
