package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOaiResponsesHandlerPreservesAudioImageAndReasoningUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	body := `{
		"id": "resp_123",
		"object": "response",
		"status": "completed",
		"model": "coze-2-2-turbo-261215",
		"output": [{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],
		"usage": {
			"input_tokens": 3700,
			"output_tokens": 519,
			"total_tokens": 4219,
			"input_tokens_details": {"cached_tokens": 100, "image_tokens": 200, "audio_tokens": 48},
			"output_tokens_details": {"reasoning_tokens": 343}
		}
	}`
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}

	info := &relaycommon.RelayInfo{
		OriginModelName: "coze-2-2-turbo-261215",
		ChannelMeta:     &relaycommon.ChannelMeta{},
	}
	usage, apiErr := OaiResponsesHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 3700, usage.PromptTokens)
	require.Equal(t, 519, usage.CompletionTokens)
	require.Equal(t, 4219, usage.TotalTokens)
	require.Equal(t, 100, usage.PromptTokensDetails.CachedTokens)
	require.Equal(t, 200, usage.PromptTokensDetails.ImageTokens)
	require.Equal(t, 48, usage.PromptTokensDetails.AudioTokens)
	require.Equal(t, 343, usage.CompletionTokenDetails.ReasoningTokens)

	// Parity check with streaming mergeResponsesUsage.
	var streamed dto.Usage
	mergeResponsesUsage(&streamed, &dto.Usage{
		InputTokens:  3700,
		OutputTokens: 519,
		TotalTokens:  4219,
		InputTokensDetails: &dto.InputTokenDetails{
			CachedTokens: 100,
			ImageTokens:  200,
			AudioTokens:  48,
		},
		CompletionTokenDetails: dto.OutputTokenDetails{
			ReasoningTokens: 343,
		},
	})
	require.Equal(t, streamed.PromptTokens, usage.PromptTokens)
	require.Equal(t, streamed.CompletionTokens, usage.CompletionTokens)
	require.Equal(t, streamed.PromptTokensDetails.AudioTokens, usage.PromptTokensDetails.AudioTokens)
	require.Equal(t, streamed.PromptTokensDetails.ImageTokens, usage.PromptTokensDetails.ImageTokens)
	require.Equal(t, streamed.CompletionTokenDetails.ReasoningTokens, usage.CompletionTokenDetails.ReasoningTokens)
}
