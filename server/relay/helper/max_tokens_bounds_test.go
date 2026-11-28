package helper

import (
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func jsonRequestContext(path string, body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.Request = req
	return c
}

func TestRejectsOversizedMaxTokenFields(t *testing.T) {
	const tooLarge = 1073741824

	cases := []struct {
		name string
		run  func() error
	}{
		{
			name: "chat max_completion_tokens",
			run: func() error {
				c := jsonRequestContext("/v1/chat/completions", `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":1073741824}`)
				_, err := GetAndValidateTextRequest(c, relayconstant.RelayModeChatCompletions)
				return err
			},
		},
		{
			name: "responses max_output_tokens",
			run: func() error {
				c := jsonRequestContext("/v1/responses", `{"model":"gpt-4.1","input":"hi","max_output_tokens":1073741824}`)
				_, err := GetAndValidateResponsesRequest(c)
				return err
			},
		},
		{
			name: "claude max_tokens_to_sample",
			run: func() error {
				c := jsonRequestContext("/v1/messages", `{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}],"max_tokens_to_sample":1073741824}`)
				_, err := GetAndValidateClaudeRequest(c)
				return err
			},
		},
		{
			name: "gemini maxOutputTokens",
			run: func() error {
				c := jsonRequestContext("/v1beta/models/gemini:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"maxOutputTokens":1073741824}}`)
				_, err := GetAndValidateGeminiRequest(c)
				return err
			},
		},
	}

	require.Greater(t, tooLarge, maxTokensLimit)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.run())
		})
	}
}

func TestRejectsOversizedImageN(t *testing.T) {
	c := jsonRequestContext("/v1/images/generations", `{"model":"gpt-image-1","prompt":"hi","n":129}`)
	_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesGenerations)
	require.Error(t, err)
	require.Contains(t, err.Error(), "n must be an integer")
}

func TestRejectsNegativeMultipartImageN(t *testing.T) {
	var body strings.Builder
	writer := multipart.NewWriter(&body)
	require.NoError(t, writer.WriteField("model", "gpt-image-1"))
	require.NoError(t, writer.WriteField("prompt", "hi"))
	require.NoError(t, writer.WriteField("n", "-1"))
	require.NoError(t, writer.Close())

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", strings.NewReader(body.String()))
	req.Header.Set("Content-Type", writer.FormDataContentType())
	c.Request = req

	_, err := GetAndValidOpenAIImageRequest(c, relayconstant.RelayModeImagesEdits)
	require.Error(t, err)
	require.Contains(t, err.Error(), "n must be an integer")
}
