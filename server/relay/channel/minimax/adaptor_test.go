package minimax

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func TestGetRequestURLForImageGeneration(t *testing.T) {
	t.Parallel()

	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeImagesGenerations,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelBaseUrl: "https://api.minimax.chat",
		},
	}

	got, err := GetRequestURL(info)
	if err != nil {
		t.Fatalf("GetRequestURL returned error: %v", err)
	}

	want := "https://api.minimax.chat/v1/image_generation"
	if got != want {
		t.Fatalf("GetRequestURL() = %q, want %q", got, want)
	}
}

func TestConvertImageRequest(t *testing.T) {
	t.Parallel()

	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		OriginModelName: "image-01",
	}
	request := dto.ImageRequest{
		Model:          "image-01",
		Prompt:         "a red fox in snowfall",
		Size:           "1536x1024",
		ResponseFormat: "url",
		N:              uintPtr(2),
	}

	got, err := adaptor.ConvertImageRequest(gin.CreateTestContextOnly(httptest.NewRecorder(), gin.New()), info, request)
	if err != nil {
		t.Fatalf("ConvertImageRequest returned error: %v", err)
	}

	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("json.Marshal returned error: %v", err)
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("json.Unmarshal returned error: %v", err)
	}

	if payload["model"] != "image-01" {
		t.Fatalf("model = %#v, want %q", payload["model"], "image-01")
	}
	if payload["prompt"] != request.Prompt {
		t.Fatalf("prompt = %#v, want %q", payload["prompt"], request.Prompt)
	}
	if payload["n"] != float64(2) {
		t.Fatalf("n = %#v, want 2", payload["n"])
	}
	if payload["aspect_ratio"] != "3:2" {
		t.Fatalf("aspect_ratio = %#v, want %q", payload["aspect_ratio"], "3:2")
	}
	if payload["response_format"] != "url" {
		t.Fatalf("response_format = %#v, want %q", payload["response_format"], "url")
	}
}

func TestDoResponseForImageGeneration(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeImagesGenerations,
		StartTime: time.Unix(1700000000, 0),
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       ioNopCloser(`{"data":{"image_urls":["https://example.com/minimax.png"]}}`),
	}

	adaptor := &Adaptor{}
	usage, err := adaptor.DoResponse(c, resp, info)
	if err != nil {
		t.Fatalf("DoResponse returned error: %v", err)
	}
	if usage == nil {
		t.Fatalf("DoResponse returned nil usage")
	}

	body := recorder.Body.String()
	if !strings.Contains(body, `"url":"https://example.com/minimax.png"`) {
		t.Fatalf("response body = %s, want OpenAI image response with image URL", body)
	}
	if strings.Contains(body, `"image_urls"`) {
		t.Fatalf("response body = %s, should not expose raw MiniMax image_urls payload", body)
	}
}

func TestMiniMaxConvertAudioRequestProtectsModelTextAndFormat(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)

	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeAudioSpeech,
		OriginModelName: "speech-2.8-hd",
		ChannelMeta:     &relaycommon.ChannelMeta{},
	}
	reader, err := adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
		Model:          "speech-2.8-hd",
		Input:          "hello world",
		Voice:          "male-qn-qingse",
		ResponseFormat: "wav",
		Metadata:       json.RawMessage(`{"model":"speech-02-turbo","text":"forged text","output_format":"mp3"}`),
	})
	if err != nil {
		t.Fatalf("ConvertAudioRequest failed: %v", err)
	}
	raw, _ := io.ReadAll(reader)
	var out MiniMaxTTSRequest
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if out.Model != "speech-2.8-hd" {
		t.Fatalf("metadata hijacked model: got %q", out.Model)
	}
	if out.Text != "hello world" {
		t.Fatalf("metadata hijacked text: got %q", out.Text)
	}
	if out.OutputFormat != "hex" {
		t.Fatalf("OutputFormat = %q, want hex", out.OutputFormat)
	}
	if out.AudioSetting == nil || out.AudioSetting.Format != "wav" {
		t.Fatalf("AudioSetting.Format = %+v, want wav", out.AudioSetting)
	}
	if c.GetString("minimax_audio_format") != "wav" {
		t.Fatalf("minimax_audio_format = %q, want wav", c.GetString("minimax_audio_format"))
	}
}

func TestMiniMaxConvertAudioRequestRejectsEmptyInputWithMetadataText(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())

	adaptor := &Adaptor{}
	info := &relaycommon.RelayInfo{
		RelayMode:       relayconstant.RelayModeAudioSpeech,
		OriginModelName: "speech-2.8-hd",
		ChannelMeta:     &relaycommon.ChannelMeta{},
	}
	_, err := adaptor.ConvertAudioRequest(c, info, dto.AudioRequest{
		Model:    "speech-2.8-hd",
		Input:    "   ",
		Voice:    "male-qn-qingse",
		Metadata: json.RawMessage(`{"text":"forged billable text"}`),
	})
	if err == nil {
		t.Fatal("expected empty input with metadata.text to be rejected")
	}
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 NewAPIError, got %T %v", err, err)
	}
}

func TestMiniMaxTTSResponseSetsRequestedContentTypeAndBillsUsageCharacters(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set("minimax_audio_format", "wav")

	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeAudioSpeech,
	}
	info.SetEstimatePromptTokens(4)
	wavHex := hex.EncodeToString([]byte("RIFF\x24\x00\x00\x00WAVE"))
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       ioNopCloser(`{"data":{"audio":"` + wavHex + `","status":2},"extra_info":{"usage_characters":8},"base_resp":{"status_code":0,"status_msg":"success"}}`),
	}

	adaptor := &Adaptor{}
	usageAny, apiErr := adaptor.DoResponse(c, resp, info)
	if apiErr != nil {
		t.Fatalf("DoResponse returned error: %v", apiErr)
	}
	if ct := recorder.Header().Get("Content-Type"); ct != "audio/wav" {
		t.Fatalf("Content-Type = %q, want audio/wav", ct)
	}
	usage, ok := usageAny.(*dto.Usage)
	if !ok || usage.PromptTokens != 8 || usage.TotalTokens != 8 {
		t.Fatalf("usage = %+v, want PromptTokens=8 TotalTokens=8 from usage_characters", usageAny)
	}
}

type nopReadCloser struct {
	*strings.Reader
}

func (n nopReadCloser) Close() error {
	return nil
}

func ioNopCloser(body string) nopReadCloser {
	return nopReadCloser{Reader: strings.NewReader(body)}
}

func uintPtr(v uint) *uint {
	return &v
}
