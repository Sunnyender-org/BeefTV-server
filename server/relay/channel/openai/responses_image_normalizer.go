package openai

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	gptimage "github.com/QuantumNous/new-api/relay/channel/gpt_image"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const (
	legacyResponsesImageDataPrefix = "data:image/"
	legacyResponsesProbeLimit      = 64 * 1024
)

type responsesStreamForwardEvent struct {
	response dto.ResponsesStreamResponse
	data     string
}

type legacyResponsesImageStreamMode int

const (
	legacyResponsesImageStreamUnknown legacyResponsesImageStreamMode = iota
	legacyResponsesImageStreamPassthrough
	legacyResponsesImageStreamNormalize
)

// legacyResponsesImageStreamNormalizer converts providers that expose a
// direct GPT Image model through /v1/responses but return the final image as a
// message/output_text data URL. Codex treats that shape as Markdown, so large
// images render as raw base64 and can exhaust the Markdown renderer.
//
// The normalizer buffers only the small preamble while it identifies the
// shape. Once a data URL is detected, it retains one copy of the image payload
// and suppresses the repeated output_text events until response.completed.
type legacyResponsesImageStreamNormalizer struct {
	enabled      bool
	codexVisible bool
	mode         legacyResponsesImageStreamMode
	pending      []responsesStreamForwardEvent
	pendingBytes int
	probe        strings.Builder
	imageDataURL strings.Builder
	imageResult  string
	imageFormat  string
	imageQuality string
	imageSize    string
	canonical    bool
	created      *responsesStreamForwardEvent
	itemID       string
	outputIndex  int
}

func newLegacyResponsesImageStreamNormalizer(info *relaycommon.RelayInfo) *legacyResponsesImageStreamNormalizer {
	return &legacyResponsesImageStreamNormalizer{
		enabled:      isDirectGPTImageResponsesModel(info),
		codexVisible: isCodexResponsesClient(info),
	}
}

func (n *legacyResponsesImageStreamNormalizer) Process(
	streamResponse dto.ResponsesStreamResponse,
	data string,
) ([]responsesStreamForwardEvent, bool, error) {
	if n == nil || !n.enabled || n.mode == legacyResponsesImageStreamPassthrough {
		return nil, false, nil
	}

	event := responsesStreamForwardEvent{response: streamResponse, data: data}
	n.captureEventMetadata(event)

	if streamResponse.Item != nil && streamResponse.Item.Type == dto.ResponsesOutputTypeImageGenerationCall {
		if !n.codexVisible {
			return n.flushPendingWith(event), true, nil
		}
		n.mode = legacyResponsesImageStreamNormalize
		n.captureCanonicalImage(*streamResponse.Item)
		n.pending = nil
		n.pendingBytes = 0
		return nil, true, nil
	}

	if n.mode == legacyResponsesImageStreamNormalize {
		return n.processNormalizedEvent(event)
	}

	n.pending = append(n.pending, event)
	n.pendingBytes += len(data)

	switch streamResponse.Type {
	case "response.output_text.delta":
		n.probe.WriteString(streamResponse.Delta)
		probe := n.probe.String()
		if strings.HasPrefix(probe, legacyResponsesImageDataPrefix) {
			n.mode = legacyResponsesImageStreamNormalize
			n.imageDataURL.WriteString(probe)
			n.pending = nil
			n.pendingBytes = 0
			return nil, true, nil
		}
		if strings.HasPrefix(legacyResponsesImageDataPrefix, probe) {
			return nil, true, nil
		}
		return n.flushPending(), true, nil

	case "response.completed", "response.done":
		if n.codexVisible {
			if output, ok := directImageOutputFromResponse(streamResponse.Response); ok {
				n.mode = legacyResponsesImageStreamNormalize
				n.captureCanonicalImage(output)
				n.pending = nil
				n.pendingBytes = 0
				return n.buildCanonicalTerminalEvents(streamResponse.Response)
			}
		}
		if text, ok := legacyImageDataURLFromResponse(streamResponse.Response); ok {
			n.mode = legacyResponsesImageStreamNormalize
			n.imageDataURL.WriteString(text)
			n.pending = nil
			n.pendingBytes = 0
			return n.buildCanonicalTerminalEvents(streamResponse.Response)
		}
		return n.flushPending(), true, nil

	case "response.incomplete", "response.cancelled", "response.canceled":
		return n.flushPending(), true, nil
	}

	if n.pendingBytes > legacyResponsesProbeLimit {
		return n.flushPending(), true, nil
	}
	return nil, true, nil
}

func (n *legacyResponsesImageStreamNormalizer) processNormalizedEvent(
	event responsesStreamForwardEvent,
) ([]responsesStreamForwardEvent, bool, error) {
	switch event.response.Type {
	case "response.output_text.delta":
		n.imageDataURL.WriteString(event.response.Delta)
		return nil, true, nil
	case "response.completed", "response.done":
		events, _, err := n.buildCanonicalTerminalEvents(event.response.Response)
		return events, true, err
	case "response.incomplete", "response.cancelled", "response.canceled":
		return nil, true, fmt.Errorf("direct image response ended without a completed image")
	default:
		// output_text.done, content_part.done, and the legacy message item all
		// repeat the same large data URL. Suppress them instead of retaining
		// multiple copies in memory or sending them to the Markdown renderer.
		return nil, true, nil
	}
}

func (n *legacyResponsesImageStreamNormalizer) captureCanonicalImage(output dto.ResponsesOutput) {
	n.canonical = true
	if strings.TrimSpace(output.Result) != "" {
		n.imageResult = strings.TrimSpace(output.Result)
	}
	if strings.TrimSpace(output.OutputFormat) != "" {
		n.imageFormat = strings.ToLower(strings.TrimSpace(output.OutputFormat))
	}
	if strings.TrimSpace(output.Quality) != "" {
		n.imageQuality = strings.TrimSpace(output.Quality)
	}
	if strings.TrimSpace(output.Size) != "" {
		n.imageSize = strings.TrimSpace(output.Size)
	}
}

func (n *legacyResponsesImageStreamNormalizer) captureEventMetadata(event responsesStreamForwardEvent) {
	if event.response.Type == "response.created" && n.created == nil {
		created := event
		n.created = &created
	}
	if event.response.Item != nil {
		if n.itemID == "" {
			n.itemID = strings.TrimSpace(event.response.Item.ID)
		}
		if event.response.OutputIndex != nil {
			n.outputIndex = *event.response.OutputIndex
		}
	}
}

func (n *legacyResponsesImageStreamNormalizer) flushPendingWith(event responsesStreamForwardEvent) []responsesStreamForwardEvent {
	n.pending = append(n.pending, event)
	return n.flushPending()
}

func (n *legacyResponsesImageStreamNormalizer) flushPending() []responsesStreamForwardEvent {
	n.mode = legacyResponsesImageStreamPassthrough
	events := n.pending
	n.pending = nil
	n.pendingBytes = 0
	n.probe.Reset()
	return events
}

func (n *legacyResponsesImageStreamNormalizer) buildCanonicalTerminalEvents(
	response *dto.OpenAIResponsesResponse,
) ([]responsesStreamForwardEvent, bool, error) {
	if response == nil {
		return nil, true, fmt.Errorf("direct image response completed without response metadata")
	}
	result := n.imageResult
	outputFormat := n.imageFormat
	if result == "" {
		var err error
		result, outputFormat, err = parseLegacyResponsesImageDataURL(n.imageDataURL.String())
		if err != nil {
			return nil, true, err
		}
	} else if err := validateResponsesImageResult(result, outputFormat); err != nil {
		return nil, true, err
	}

	if n.codexVisible {
		return n.buildCodexVisibleTerminalEvents(response, result, outputFormat)
	}

	itemID := strings.TrimSpace(n.itemID)
	if itemID == "" {
		itemID = legacyResponsesImageItemID(response.ID, 0)
	}
	outputIndex := n.outputIndex
	addedSequence, doneSequence, completedSequence := 1, 2, 3
	addedItem := &dto.ResponsesOutput{
		Type:   dto.ResponsesOutputTypeImageGenerationCall,
		ID:     itemID,
		Status: "in_progress",
	}
	doneItem := dto.ResponsesOutput{
		Type:         dto.ResponsesOutputTypeImageGenerationCall,
		ID:           itemID,
		Status:       "completed",
		Result:       result,
		OutputFormat: outputFormat,
	}

	events := make([]responsesStreamForwardEvent, 0, 4)
	if n.created != nil {
		events = append(events, *n.created)
	}
	added := dto.ResponsesStreamResponse{
		Type:           dto.ResponsesOutputTypeItemAdded,
		Item:           addedItem,
		SequenceNumber: &addedSequence,
		OutputIndex:    &outputIndex,
	}
	addedEvent, err := marshalResponsesForwardEvent(added)
	if err != nil {
		return nil, true, err
	}
	events = append(events, addedEvent)

	done := dto.ResponsesStreamResponse{
		Type:           dto.ResponsesOutputTypeItemDone,
		Item:           &doneItem,
		SequenceNumber: &doneSequence,
		OutputIndex:    &outputIndex,
	}
	doneEvent, err := marshalResponsesForwardEvent(done)
	if err != nil {
		return nil, true, err
	}
	events = append(events, doneEvent)

	completedResponse := *response
	completedResponse.Output = []dto.ResponsesOutput{doneItem}
	completed := dto.ResponsesStreamResponse{
		Type:           "response.completed",
		Response:       &completedResponse,
		SequenceNumber: &completedSequence,
	}
	completedEvent, err := marshalResponsesForwardEvent(completed)
	if err != nil {
		return nil, true, err
	}
	events = append(events, completedEvent)
	return events, true, nil
}

func (n *legacyResponsesImageStreamNormalizer) buildCodexVisibleTerminalEvents(
	response *dto.OpenAIResponsesResponse,
	result string,
	outputFormat string,
) ([]responsesStreamForwardEvent, bool, error) {
	markdown, err := cacheResponsesImageMarkdown(result, outputFormat)
	if err != nil {
		return nil, true, err
	}

	itemID := strings.TrimSpace(n.itemID)
	if itemID == "" || strings.HasPrefix(itemID, "ig_") {
		itemID = legacyResponsesMessageItemID(response.ID, n.outputIndex)
	}
	outputIndex := n.outputIndex
	addedSequence, deltaSequence, doneSequence, completedSequence := 1, 2, 3, 4
	addedItem := &dto.ResponsesOutput{
		Type:    "message",
		ID:      itemID,
		Status:  "in_progress",
		Role:    "assistant",
		Content: []dto.ResponsesOutputContent{},
	}
	doneItem := dto.ResponsesOutput{
		Type:   "message",
		ID:     itemID,
		Status: "completed",
		Role:   "assistant",
		Content: []dto.ResponsesOutputContent{{
			Type:        "output_text",
			Text:        markdown,
			Annotations: []interface{}{},
		}},
	}

	events := make([]responsesStreamForwardEvent, 0, 5)
	if n.created != nil {
		events = append(events, *n.created)
	}
	for _, streamResponse := range []dto.ResponsesStreamResponse{
		{
			Type:           dto.ResponsesOutputTypeItemAdded,
			Item:           addedItem,
			SequenceNumber: &addedSequence,
			OutputIndex:    &outputIndex,
		},
		{
			Type:           "response.output_text.delta",
			Delta:          markdown,
			ItemID:         itemID,
			SequenceNumber: &deltaSequence,
			OutputIndex:    &outputIndex,
		},
		{
			Type:           dto.ResponsesOutputTypeItemDone,
			Item:           &doneItem,
			SequenceNumber: &doneSequence,
			OutputIndex:    &outputIndex,
		},
	} {
		forwardEvent, marshalErr := marshalResponsesForwardEvent(streamResponse)
		if marshalErr != nil {
			return nil, true, marshalErr
		}
		events = append(events, forwardEvent)
	}

	completedResponse := *response
	completedResponse.Output = []dto.ResponsesOutput{doneItem}
	completed := dto.ResponsesStreamResponse{
		Type:           "response.completed",
		Response:       &completedResponse,
		SequenceNumber: &completedSequence,
	}
	completedEvent, err := marshalResponsesForwardEvent(completed)
	if err != nil {
		return nil, true, err
	}
	events = append(events, completedEvent)
	return events, true, nil
}

func marshalResponsesForwardEvent(streamResponse dto.ResponsesStreamResponse) (responsesStreamForwardEvent, error) {
	data, err := common.Marshal(streamResponse)
	if err != nil {
		return responsesStreamForwardEvent{}, err
	}
	return responsesStreamForwardEvent{response: streamResponse, data: string(data)}, nil
}

func normalizeLegacyResponsesImageText(
	info *relaycommon.RelayInfo,
	response *dto.OpenAIResponsesResponse,
) (bool, error) {
	if response == nil || !isDirectGPTImageResponsesModel(info) {
		return false, nil
	}
	if isCodexResponsesClient(info) {
		if output, ok := directImageOutputFromResponse(response); ok {
			if err := validateResponsesImageResult(output.Result, output.OutputFormat); err != nil {
				return false, err
			}
			markdown, err := cacheResponsesImageMarkdown(output.Result, output.OutputFormat)
			if err != nil {
				return false, err
			}
			response.Output = []dto.ResponsesOutput{codexVisibleImageMessage(response.ID, 0, markdown)}
			return true, nil
		}
	}
	if response.HasImageGenerationCall() {
		return false, nil
	}

	normalized := make([]dto.ResponsesOutput, 0, len(response.Output))
	converted := false
	for outputIndex, output := range response.Output {
		dataURL, ok := legacyImageDataURLFromOutput(output)
		if !ok {
			normalized = append(normalized, output)
			continue
		}
		result, outputFormat, err := parseLegacyResponsesImageDataURL(dataURL)
		if err != nil {
			return false, err
		}
		if isCodexResponsesClient(info) {
			markdown, cacheErr := cacheResponsesImageMarkdown(result, outputFormat)
			if cacheErr != nil {
				return false, cacheErr
			}
			normalized = append(normalized, codexVisibleImageMessage(response.ID, outputIndex, markdown))
			converted = true
			continue
		}
		itemID := strings.TrimSpace(output.ID)
		if itemID == "" {
			itemID = legacyResponsesImageItemID(response.ID, outputIndex)
		}
		normalized = append(normalized, dto.ResponsesOutput{
			Type:         dto.ResponsesOutputTypeImageGenerationCall,
			ID:           itemID,
			Status:       "completed",
			Result:       result,
			OutputFormat: outputFormat,
		})
		converted = true
	}
	if converted {
		response.Output = normalized
	}
	return converted, nil
}

func directImageOutputFromResponse(response *dto.OpenAIResponsesResponse) (dto.ResponsesOutput, bool) {
	if response == nil {
		return dto.ResponsesOutput{}, false
	}
	for _, output := range response.Output {
		if output.Type == dto.ResponsesOutputTypeImageGenerationCall && strings.TrimSpace(output.Result) != "" {
			return output, true
		}
	}
	return dto.ResponsesOutput{}, false
}

func codexVisibleImageMessage(responseID string, outputIndex int, markdown string) dto.ResponsesOutput {
	return dto.ResponsesOutput{
		Type:   "message",
		ID:     legacyResponsesMessageItemID(responseID, outputIndex),
		Status: "completed",
		Role:   "assistant",
		Content: []dto.ResponsesOutputContent{{
			Type:        "output_text",
			Text:        markdown,
			Annotations: []interface{}{},
		}},
	}
}

func legacyResponsesMessageItemID(responseID string, outputIndex int) string {
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		responseID = "legacy"
	}
	return fmt.Sprintf("msg_%s_%d", responseID, outputIndex)
}

func cacheResponsesImageMarkdown(result string, outputFormat string) (string, error) {
	if err := validateResponsesImageResult(result, outputFormat); err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(result))
	if err != nil {
		return "", fmt.Errorf("direct image response returned invalid base64: %w", err)
	}
	mimeType := responsesImageMIMEType(outputFormat)
	token, err := gptimage.CacheImage(raw, mimeType)
	if err != nil {
		return "", fmt.Errorf("cache direct image response: %w", err)
	}
	publicBase := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/")
	if publicBase == "" {
		return "", fmt.Errorf("direct image response requires ServerAddress for Codex rendering")
	}
	proxyURL := publicBase + "/v1/images/proxy?t=" + token
	return fmt.Sprintf("![Generated image](%s)\n\n[Open image](%s)", proxyURL, proxyURL), nil
}

func validateResponsesImageResult(result string, outputFormat string) error {
	mimeType := responsesImageMIMEType(outputFormat)
	if mimeType == "" {
		return fmt.Errorf("direct image response returned unsupported output format %q", outputFormat)
	}
	_, _, err := parseLegacyResponsesImageDataURL(
		"data:" + mimeType + ";base64," + strings.TrimSpace(result),
	)
	return err
}

func responsesImageMIMEType(outputFormat string) string {
	switch strings.ToLower(strings.TrimSpace(outputFormat)) {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	case "webp":
		return "image/webp"
	default:
		return ""
	}
}

func isCodexResponsesClient(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	for key, value := range info.RequestHeaders {
		lowerKey := strings.ToLower(strings.TrimSpace(key))
		lowerValue := strings.ToLower(strings.TrimSpace(value))
		if (lowerKey == "originator" || lowerKey == "user-agent") && strings.Contains(lowerValue, "codex") {
			return true
		}
	}
	request, ok := info.Request.(*dto.OpenAIResponsesRequest)
	if !ok || len(request.ClientMetadata) == 0 {
		return false
	}
	var metadata map[string]any
	if err := common.Unmarshal(request.ClientMetadata, &metadata); err != nil {
		return false
	}
	for _, key := range []string{"type", "originator", "client", "name"} {
		if strings.Contains(strings.ToLower(strings.TrimSpace(common.Interface2String(metadata[key]))), "codex") {
			return true
		}
	}
	return false
}

func legacyImageDataURLFromResponse(response *dto.OpenAIResponsesResponse) (string, bool) {
	if response == nil {
		return "", false
	}
	for _, output := range response.Output {
		if text, ok := legacyImageDataURLFromOutput(output); ok {
			return text, true
		}
	}
	return "", false
}

func legacyImageDataURLFromOutput(output dto.ResponsesOutput) (string, bool) {
	if output.Type != "message" {
		return "", false
	}
	for _, content := range output.Content {
		if content.Type != "output_text" && content.Type != "text" {
			continue
		}
		text := strings.TrimSpace(content.Text)
		if strings.HasPrefix(text, legacyResponsesImageDataPrefix) {
			return text, true
		}
	}
	return "", false
}

func isDirectGPTImageResponsesModel(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	models := []string{info.OriginModelName, info.UpstreamModelName}
	if info.ChannelMeta != nil {
		models = append(models, info.ChannelMeta.UpstreamModelName)
	}
	for _, model := range models {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gpt-image-") {
			return true
		}
	}
	return false
}

func legacyResponsesImageItemID(responseID string, outputIndex int) string {
	responseID = strings.TrimSpace(responseID)
	if responseID == "" {
		responseID = "legacy"
	}
	return fmt.Sprintf("ig_%s_%d", responseID, outputIndex)
}

func parseLegacyResponsesImageDataURL(dataURL string) (string, string, error) {
	dataURL = strings.TrimSpace(dataURL)
	comma := strings.IndexByte(dataURL, ',')
	if comma <= 0 {
		return "", "", fmt.Errorf("direct image response returned an invalid data URL")
	}
	metadata := strings.ToLower(strings.TrimSpace(dataURL[:comma]))
	if !strings.HasPrefix(metadata, legacyResponsesImageDataPrefix) || !strings.Contains(metadata, ";base64") {
		return "", "", fmt.Errorf("direct image response returned a non-base64 image data URL")
	}
	mimeType := strings.TrimPrefix(strings.SplitN(metadata, ";", 2)[0], "data:")
	var outputFormat string
	switch mimeType {
	case "image/png":
		outputFormat = "png"
	case "image/jpeg", "image/jpg":
		outputFormat = "jpeg"
	case "image/webp":
		outputFormat = "webp"
	default:
		return "", "", fmt.Errorf("direct image response returned unsupported mime type %q", mimeType)
	}

	result := strings.TrimSpace(dataURL[comma+1:])
	if result == "" {
		return "", "", fmt.Errorf("direct image response returned empty image data")
	}
	collector := &imageSignatureCollector{}
	decodedBytes, err := io.Copy(collector, base64.NewDecoder(base64.StdEncoding, strings.NewReader(result)))
	if err != nil {
		return "", "", fmt.Errorf("direct image response returned invalid base64: %w", err)
	}
	if decodedBytes == 0 || !collector.matches(outputFormat) {
		return "", "", fmt.Errorf("direct image response data does not match %s format", outputFormat)
	}
	return result, outputFormat, nil
}

type imageSignatureCollector struct {
	head [12]byte
	n    int
}

func (c *imageSignatureCollector) Write(p []byte) (int, error) {
	written := len(p)
	if c.n < len(c.head) {
		c.n += copy(c.head[c.n:], p)
	}
	return written, nil
}

func (c *imageSignatureCollector) matches(outputFormat string) bool {
	head := c.head[:c.n]
	switch outputFormat {
	case "png":
		return len(head) >= 8 && bytes.Equal(head[:8], []byte{'\x89', 'P', 'N', 'G', '\r', '\n', '\x1a', '\n'})
	case "jpeg":
		return len(head) >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff
	case "webp":
		return len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP"))
	default:
		return false
	}
}
