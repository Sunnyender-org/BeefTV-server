package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

var ErrOpaqueCompactionHistory = errors.New("this channel cannot read the previous provider's compacted history; resume with the original provider or start a new conversation with a text handoff")

const summaryCompactionContextKey = "openai_summary_compaction"

func ResetSummaryCompaction(c *gin.Context, info *relaycommon.RelayInfo) {
	c.Set(summaryCompactionContextKey, false)
	c.Set(relaycommon.ResponsesCompactionEvidenceKey, nil)
	info.IsStream = info.ClientWantsStream
}

// Runs after channel parameter overrides and passthrough shaping, so neither
// can re-enable tools, streaming or structured output on the summary turn.
func PrepareSummaryCompactionPayload(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	var request dto.OpenAIResponsesRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	if !relaycommon.HasResponsesCompactionTrigger(request.Input) {
		return nil, errors.New("channel parameters removed the compaction trigger")
	}
	if err := prepareSummaryCompaction(c, info, &request); err != nil {
		return nil, err
	}
	return common.Marshal(request)
}

type summaryCompactionBody struct {
	io.ReadCloser
	stop context.CancelFunc
}

func (b *summaryCompactionBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && b.stop != nil {
		b.stop()
	}
	return n, err
}
func (b *summaryCompactionBody) Close() error {
	if b.stop != nil {
		b.stop()
	}
	return b.ReadCloser.Close()
}

func (a *Adaptor) doSummaryCompactionRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (any, error) {
	stop := channel.StartDownstreamStreamingKeepAlive(c, info)
	resp, err := channel.DoApiRequest(a, c, info, body)
	if err != nil {
		if stop != nil {
			stop()
		}
		return nil, err
	}
	httpResp := resp
	if httpResp == nil || httpResp.Body == nil {
		if stop != nil {
			stop()
		}
		return nil, errors.New("invalid compaction provider response")
	}
	httpResp.Body = &summaryCompactionBody{ReadCloser: httpResp.Body, stop: stop}
	return httpResp, nil
}

// Capability is explicitly declared per channel; a model name or Responses wire
// shape is not evidence that the upstream implements Codex remote compaction.
func UsesSummaryCompaction(info *relaycommon.RelayInfo, input []byte) bool {
	return supportsSummaryCompaction(info) && relaycommon.HasResponsesCompactionTrigger(input)
}

func supportsSummaryCompaction(info *relaycommon.RelayInfo) bool {
	return info != nil && info.ChannelMeta != nil &&
		info.ChannelType == constant.ChannelTypeOpenAI &&
		info.RelayMode == relayconstant.RelayModeResponses &&
		info.ChannelSetting.ResponsesCompactionSummary
}

// Runs after portable replay, including ordinary continuation and passthrough.
// An opted-in provider cannot consume a different provider's opaque history.
func ValidateSummaryCompactionHistory(info *relaycommon.RelayInfo, input []byte) error {
	if !supportsSummaryCompaction(info) {
		return nil
	}
	var items []map[string]any
	if common.Unmarshal(input, &items) != nil {
		return nil // String input and ordinary request validation keep their contract.
	}
	for _, item := range items {
		switch item["type"] {
		case "compaction", "compaction_summary", "context_compaction":
			if value, ok := item["encrypted_content"]; ok && value != nil && value != "" {
				return ErrOpaqueCompactionHistory
			}
		}
	}
	return nil
}

func prepareSummaryCompaction(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) error {
	c.Set(summaryCompactionContextKey, false)
	if !UsesSummaryCompaction(info, request.Input) {
		return nil
	}
	if request.PreviousResponseID != "" || (len(request.Conversation) > 0 && string(request.Conversation) != "null") {
		return errors.New("summary compaction requires the full conversation input; stored conversation references are not supported")
	}
	input, _, err := relaycommon.ReplayPortableResponsesInput(request.Input)
	if err != nil {
		return err
	}
	if err := ValidateSummaryCompactionHistory(info, input); err != nil {
		return err
	}
	var items []map[string]any
	if err := common.Unmarshal(input, &items); err != nil {
		return err
	}
	kept := make([]map[string]any, 0, len(items))
	for _, item := range items {
		switch item["type"] {
		case "compaction_trigger", "additional_tools":
			continue
		case "compaction", "compaction_summary", "context_compaction":
			// Only empty markers remain after history validation.
			continue
		}
		kept = append(kept, item)
	}
	kept = append(kept, map[string]any{"type": "message", "role": "user", "content": []map[string]string{{"type": "input_text", "text": claude.ResponsesCompactionInstruction}}})
	request.Input, err = common.Marshal(kept)
	if err != nil {
		return err
	}
	stream := false
	request.Stream = &stream
	request.StreamOptions = nil
	request.Tools = nil
	request.ToolChoice = nil
	request.ParallelToolCalls = nil
	request.MaxToolCalls = nil
	request.Text = nil
	request.ContextManagement = nil
	// The Responses default is disabled. Some compatible providers reject the
	// field entirely; omit it rather than injecting it or forwarding "auto".
	request.Truncation = nil
	request.Generate = nil
	if request.MaxOutputTokens == nil {
		limit := uint(8192)
		request.MaxOutputTokens = &limit
	}
	info.IsStream = false
	info.EnableUpstreamDrainImmediately()
	c.Set(summaryCompactionContextKey, true)
	c.Set(relaycommon.ResponsesCompactionEvidenceKey, map[string]any{"mode": "summary", "output_items": 0})
	return nil
}

// A successful unary summary is validated before any replacement history is
// emitted. Truncation, tool calls and empty summaries must never look completed.
func summaryCompactionResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	fail := func(err error) (*dto.Usage, *types.NewAPIError) {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	const maxBytes = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	// Stop the unary keep-alive before writing the synthesized SSE lifecycle.
	_ = resp.Body.Close()
	if err != nil {
		return fail(err)
	}
	if len(body) > maxBytes {
		return fail(errors.New("compaction response exceeded the size limit"))
	}
	var response dto.OpenAIResponsesResponse
	if err := common.Unmarshal(body, &response); err != nil {
		return fail(errors.New("compaction provider returned an invalid Responses body"))
	}
	if apiErr := response.GetOpenAIError(); apiErr != nil && apiErr.Type != "" {
		return nil, types.WithOpenAIError(*apiErr, http.StatusBadGateway)
	}
	var status string
	_ = common.Unmarshal(response.Status, &status)
	if status != "completed" || response.IncompleteDetails != nil {
		return fail(fmt.Errorf("compaction response did not complete (status %q)", status))
	}
	var text strings.Builder
	for _, item := range response.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || (item.Status != "" && item.Status != "completed") {
			return fail(errors.New("compaction provider returned non-summary output"))
		}
		for _, part := range item.Content {
			if part.Type != "output_text" {
				return fail(errors.New("compaction provider returned non-text output"))
			}
			text.WriteString(part.Text)
		}
	}
	summary := strings.TrimSpace(text.String())
	if summary == "" {
		return fail(errors.New("compaction response contained no summary text"))
	}
	if err := claude.ValidateCompactionSummaryText(summary); err != nil {
		return fail(err)
	}
	usage := &dto.Usage{}
	mergeResponsesUsage(usage, response.Usage)
	envelope := relaycommon.EncodePortableCompaction(summary)
	c.Set(relaycommon.ResponsesCompactionEvidenceKey, map[string]any{"mode": "summary", "output_items": 1})
	if info.ClientWantsStream {
		return claude.WriteResponsesCompactionStream(c, info, response.ID, info.OriginModelName, envelope, usage)
	}
	output, err := common.Marshal([]map[string]string{{"type": "compaction", "encrypted_content": envelope}})
	if err != nil {
		return fail(err)
	}
	result, err := common.Marshal(dto.OpenAIResponsesCompactionResponse{ID: response.ID, Object: "response.compaction", CreatedAt: response.CreatedAt, Output: output, Usage: usage})
	if err != nil {
		return fail(err)
	}
	info.MarkUpstreamSemanticOutput()
	service.IOCopyBytesGracefully(c, resp, result)
	return usage, nil
}
