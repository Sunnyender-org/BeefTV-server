package kitbridge

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	rc "github.com/QuantumNous/new-api/relay/common"
	kd "github.com/QuantumNous/new-api/relaykit/dto"
	kit "github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ResponsesBuffer uses RelayKit's accumulator for JSON clients served by a
// streaming Responses upstream. The same terminal/tool gate applies as SSE.
type ResponsesBuffer struct {
	stream      *Stream
	accumulator *kit.ResponsesBufferedAccumulator
	terminal    *kd.OpenAIResponsesResponse
	info        *rc.RelayInfo
	id          string
}

func NewResponsesBuffer(c *gin.Context, info *rc.RelayInfo, id string) (*ResponsesBuffer, error) {
	s, err := NewStream(c, info, types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponses, id)
	if err != nil {
		return nil, err
	}
	return &ResponsesBuffer{stream: s, accumulator: kit.NewResponsesBufferedAccumulator(), info: info, id: id}, nil
}

func (b *ResponsesBuffer) Consume(c *gin.Context, raw []byte) error {
	if _, err := b.stream.Consume(c, raw); err != nil {
		return err
	}
	var event kd.ResponsesStreamResponse
	if err := common.Unmarshal(raw, &event); err != nil {
		return err
	}
	b.accumulator.ProcessEvent(&event)
	if event.Type == "response.completed" || event.Type == "response.incomplete" {
		b.terminal = event.Response
	}
	return nil
}

func (b *ResponsesBuffer) Finish(c *gin.Context, valid bool) (Output, *dto.Usage, error) {
	if _, err := b.stream.Finalize(c, valid); err != nil {
		return Output{}, nil, err
	}
	if b.terminal == nil {
		return Output{}, nil, fmt.Errorf("Responses stream has no completed response")
	}
	b.accumulator.SupplementResponseOutput(b.terminal)
	if b.terminal.ID == "" {
		b.terminal.ID = b.id
	}
	raw, err := common.Marshal(b.terminal)
	if err != nil {
		return Output{}, nil, err
	}
	out, _, err := ConvertResponse(c, b.info, types.RelayFormatOpenAIResponses, b.info.RelayFormat, raw)
	if err != nil {
		return Output{}, nil, err
	}
	usage, err := b.stream.Usage()
	if err != nil {
		return Output{}, nil, err
	}
	if usage != nil {
		out, err = patchWireUsage(out, b.info.RelayFormat, usage)
	}
	return out, usage, err
}

func (b *ResponsesBuffer) UsageText() string { return b.stream.Text.String() }
