package tencent

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// TokenHub serves synchronous ASR from its own /v1/wand surface:
//
//	POST /v1/wand/asrproxy/sync_transcribe
//	{model, input_url | data(base64), source, voice_encode_format}
//	-> {id, object:"asr.task", status:"completed", output:{source, duration_ms, text, sentences[]}, usage:{total_token}}
//
// A client of BeefAPI still speaks the OpenAI /v1/audio/transcriptions shape
// (multipart `file`), so the uploaded audio is re-encoded as Base64 for the
// upstream and the result is rendered back into the requested
// response_format.
const (
	wandASRPath         = "/v1/wand/asrproxy/sync_transcribe"
	wandASRModel        = "hy-asr-3.0-preview"
	tokenHubASRMaxBytes = 25 << 20
)

func isTokenHubASRModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), wandASRModel)
}

type tokenHubASRRequest struct {
	Model             string `json:"model"`
	InputURL          string `json:"input_url,omitempty"`
	Data              string `json:"data,omitempty"`
	Source            string `json:"source,omitempty"`
	VoiceEncodeFormat string `json:"voice_encode_format,omitempty"`
}

type tokenHubASRSentence struct {
	BeginMS int64  `json:"begin_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

type tokenHubASRResponse struct {
	ID     string `json:"id"`
	Object string `json:"object"`
	Status string `json:"status"`
	Output struct {
		Source     string                `json:"source"`
		DurationMS int64                 `json:"duration_ms"`
		Text       string                `json:"text"`
		Sentences  []tokenHubASRSentence `json:"sentences"`
	} `json:"output"`
	Usage struct {
		TotalToken int `json:"total_token"`
	} `json:"usage"`
	Error *tokenHubUpstreamError `json:"error"`
}

// tokenHubASRRequestBody converts the OpenAI transcription request into the
// TokenHub ASR body. Either metadata.input_url or an uploaded file is required.
func tokenHubASRRequestBody(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	model := firstNonEmpty(request.Model, tokenHubEffectiveModel(info))
	if !isTokenHubASRModel(model) {
		return nil, fmt.Errorf("model %q is not the TokenHub ASR model", model)
	}
	out := &tokenHubASRRequest{Model: model}
	if len(request.Metadata) > 0 {
		if err := common.Unmarshal(request.Metadata, out); err != nil {
			return nil, fmt.Errorf("metadata must be a JSON object matching the TokenHub ASR body: %w", err)
		}
		out.Model = model
	}
	format, err := normaliseTokenHubASRResponseFormat(request.ResponseFormat)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.InputURL) == "" {
		encoded, encodeFormat, readErr := readTokenHubASRAudio(c)
		if readErr != nil {
			return nil, readErr
		}
		out.Data = encoded
		if strings.TrimSpace(out.VoiceEncodeFormat) == "" {
			out.VoiceEncodeFormat = encodeFormat
		}
	}
	c.Set("tokenhub_asr_response_format", format)
	payload, err := common.Marshal(out)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(payload), nil
}

// readTokenHubASRAudio pulls the uploaded file out of the multipart body and
// returns it Base64 encoded, which is what the upstream accepts.
func readTokenHubASRAudio(c *gin.Context) (string, string, error) {
	form, err := common.ParseMultipartFormReusable(c)
	if err != nil {
		return "", "", fmt.Errorf("audio upload is required: %w", err)
	}
	files := form.File["file"]
	if len(files) == 0 {
		files = form.File["audio_file"]
	}
	if len(files) == 0 {
		return "", "", errors.New("file is required")
	}
	header := files[0]
	if header.Size > tokenHubASRMaxBytes {
		return "", "", fmt.Errorf("audio file must not exceed %d bytes", tokenHubASRMaxBytes)
	}
	file, err := header.Open()
	if err != nil {
		return "", "", fmt.Errorf("failed to open audio file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, tokenHubASRMaxBytes+1))
	if err != nil {
		return "", "", fmt.Errorf("failed to read audio file: %w", err)
	}
	if len(data) > tokenHubASRMaxBytes {
		return "", "", fmt.Errorf("audio file must not exceed %d bytes", tokenHubASRMaxBytes)
	}
	if len(data) == 0 {
		return "", "", errors.New("audio file is empty")
	}
	return base64.StdEncoding.EncodeToString(data), tokenHubASRFormatFromExtension(header.Filename), nil
}

func tokenHubASRFormatFromExtension(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp3":
		return "mp3"
	case ".wav":
		return "wav"
	case ".ogg", ".oga", ".opus":
		return "ogg"
	case ".pcm":
		return "pcm"
	default:
		return ""
	}
}

func normaliseTokenHubASRResponseFormat(format string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		return "json", nil
	case "text":
		return "text", nil
	case "verbose_json":
		return "verbose_json", nil
	case "srt":
		return "srt", nil
	case "vtt":
		return "vtt", nil
	default:
		return "", fmt.Errorf("response_format %q is not supported by TokenHub ASR", format)
	}
}

// handleTokenHubASRResponse renders the TokenHub ASR result into the requested
// OpenAI-compatible response shape.
//
// Billing deliberately keeps the platform's own audio-duration token estimate
// (1000 tokens per minute, see service/token_counter.go) rather than the
// upstream token count, so a CNY price of 13.2 元/1M tokens reproduces
// TokenHub's published 0.00022 元/秒 rate.
func handleTokenHubASRResponse(
	c *gin.Context,
	resp *http.Response,
	info *relaycommon.RelayInfo,
	responseFormat string,
) (any, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	var upstream tokenHubASRResponse
	if err := common.Unmarshal(body, &upstream); err != nil {
		return nil, types.NewOpenAIError(
			fmt.Errorf("failed to decode TokenHub ASR response: %w", err),
			types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if upstream.Error.isSet() {
		return nil, types.NewOpenAIError(errors.New(upstream.Error.text()),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	status := strings.ToLower(strings.TrimSpace(upstream.Status))
	if status != "" && status != "completed" {
		return nil, types.NewOpenAIError(
			fmt.Errorf("TokenHub ASR task did not complete: %s", status),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	format, err := normaliseTokenHubASRResponseFormat(responseFormat)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	switch format {
	case "text":
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(upstream.Output.Text))
	case "verbose_json":
		sentences := effectiveTokenHubASRSentences(upstream.Output.Sentences, upstream.Output.Text, upstream.Output.DurationMS)
		rendered := dto.WhisperVerboseJSONResponse{
			Task:     "transcribe",
			Language: upstream.Output.Source,
			Duration: float64(upstream.Output.DurationMS) / 1000,
			Text:     upstream.Output.Text,
		}
		for index, sentence := range sentences {
			rendered.Segments = append(rendered.Segments, dto.Segment{
				Id:    index,
				Start: float64(sentence.BeginMS) / 1000,
				End:   float64(sentence.EndMS) / 1000,
				Text:  sentence.Text,
			})
		}
		payload, marshalErr := common.Marshal(rendered)
		if marshalErr != nil {
			return nil, types.NewOpenAIError(marshalErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		c.Data(http.StatusOK, "application/json", payload)
	case "srt", "vtt":
		sentences := effectiveTokenHubASRSentences(upstream.Output.Sentences, upstream.Output.Text, upstream.Output.DurationMS)
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(renderTokenHubSubtitles(sentences, format)))
	default:
		payload, marshalErr := common.Marshal(dto.AudioResponse{Text: upstream.Output.Text})
		if marshalErr != nil {
			return nil, types.NewOpenAIError(marshalErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		c.Data(http.StatusOK, "application/json", payload)
	}

	usage := &dto.Usage{PromptTokens: info.GetEstimatePromptTokens()}
	usage.TotalTokens = usage.PromptTokens
	if usage.TotalTokens == 0 {
		usage.TotalTokens = upstream.Usage.TotalToken
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = 1
	}
	if usage.PromptTokens == 0 {
		usage.PromptTokens = usage.TotalTokens
	}
	return usage, nil
}

func effectiveTokenHubASRSentences(sentences []tokenHubASRSentence, text string, durationMS int64) []tokenHubASRSentence {
	if len(sentences) > 0 {
		return sentences
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	endMS := durationMS
	if endMS <= 0 {
		endMS = 1000
	}
	return []tokenHubASRSentence{{
		BeginMS: 0,
		EndMS:   endMS,
		Text:    trimmed,
	}}
}

func renderTokenHubSubtitles(sentences []tokenHubASRSentence, format string) string {
	var builder strings.Builder
	if format == "vtt" {
		builder.WriteString("WEBVTT\n\n")
	}
	for index, sentence := range sentences {
		if format == "srt" {
			builder.WriteString(fmt.Sprintf("%d\n", index+1))
		}
		builder.WriteString(fmt.Sprintf("%s --> %s\n%s\n\n",
			formatSubtitleTimestamp(sentence.BeginMS, format == "vtt"),
			formatSubtitleTimestamp(sentence.EndMS, format == "vtt"),
			sentence.Text))
	}
	return builder.String()
}

func formatSubtitleTimestamp(ms int64, vtt bool) string {
	if ms < 0 {
		ms = 0
	}
	hours := ms / 3600000
	minutes := (ms % 3600000) / 60000
	seconds := (ms % 60000) / 1000
	millis := ms % 1000
	separator := ","
	if vtt {
		separator = "."
	}
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", hours, minutes, seconds, separator, millis)
}
