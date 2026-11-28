package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelaySensitiveWordsReturnsFriendlyBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldCheckSensitiveEnabled := setting.CheckSensitiveEnabled
	oldCheckSensitiveOnPromptEnabled := setting.CheckSensitiveOnPromptEnabled
	oldSensitiveWords := append([]string(nil), setting.SensitiveWords...)
	t.Cleanup(func() {
		setting.CheckSensitiveEnabled = oldCheckSensitiveEnabled
		setting.CheckSensitiveOnPromptEnabled = oldCheckSensitiveOnPromptEnabled
		setting.SensitiveWords = oldSensitiveWords
	})

	setting.CheckSensitiveEnabled = true
	setting.CheckSensitiveOnPromptEnabled = true
	setting.SensitiveWords = []string{"blockedword"}

	body := []byte(`{
		"model": "gpt-5.5",
		"messages": [
			{"role": "user", "content": "please handle blockedword carefully"}
		]
	}`)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set(common.RequestIdKey, "req-sensitive")

	Relay(ctx, types.RelayFormatOpenAI)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	require.Contains(t, recorder.Body.String(), string(types.ErrorCodeSensitiveWordsDetected))
	require.Contains(t, recorder.Body.String(), service.SensitiveWordsUserMessage)
	require.Contains(t, recorder.Body.String(), "req-sensitive")
	require.NotContains(t, strings.ToLower(recorder.Body.String()), "blockedword")
}

func TestRelaySensitiveWordsStreamingReturnsSSEErrorEvent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldCheckSensitiveEnabled := setting.CheckSensitiveEnabled
	oldCheckSensitiveOnPromptEnabled := setting.CheckSensitiveOnPromptEnabled
	oldSensitiveWords := append([]string(nil), setting.SensitiveWords...)
	t.Cleanup(func() {
		setting.CheckSensitiveEnabled = oldCheckSensitiveEnabled
		setting.CheckSensitiveOnPromptEnabled = oldCheckSensitiveOnPromptEnabled
		setting.SensitiveWords = oldSensitiveWords
	})

	setting.CheckSensitiveEnabled = true
	setting.CheckSensitiveOnPromptEnabled = true
	setting.SensitiveWords = []string{"blockedword"}

	body := []byte(`{
		"model": "gpt-5.5",
		"stream": true,
		"messages": [
			{"role": "user", "content": "please handle blockedword carefully"}
		]
	}`)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set(common.RequestIdKey, "req-sensitive-stream")

	Relay(ctx, types.RelayFormatOpenAI)

	require.Contains(t, recorder.Header().Get("Content-Type"), "text/event-stream")
	require.Contains(t, recorder.Body.String(), "event: error")
	require.Contains(t, recorder.Body.String(), "data:")
	require.Contains(t, recorder.Body.String(), string(types.ErrorCodeSensitiveWordsDetected))
	require.Contains(t, recorder.Body.String(), service.SensitiveWordsUserMessage)
	require.Contains(t, recorder.Body.String(), "req-sensitive-stream")
	require.NotContains(t, strings.ToLower(recorder.Body.String()), "blockedword")
	require.NotContains(t, recorder.Body.String(), `"success"`)
}

func TestClaudeCodeAutoModeClassifierScansDynamicTextNotStaticPolicy(t *testing.T) {
	for _, entrypoint := range []string{"cc_entrypoint=sdk-cli;", "cc_entrypoint=cli;"} {
		t.Run(entrypoint, func(t *testing.T) {
			system := "x-anthropic-billing-header: cc_version=2.1.233.295; " + entrypoint +
				"You are a security monitor for autonomous AI coding agents." + strings.Repeat(" security policy", 5000)
			classifier := &dto.ClaudeRequest{
				System: system,
				Messages: []dto.ClaudeMessage{{
					Role: "user", Content: "<transcript>\nUser: run pwd\n</transcript>\n\nEvaluate the latest action.",
				}},
			}
			text := relaySensitiveText(classifier, "static security policy blockedword")
			require.Contains(t, text, "run pwd")
			require.NotContains(t, text, "blockedword")

			classifier.Messages[0].Content = "<transcript>\nUser: blockedword\n</transcript>"
			require.Contains(t, relaySensitiveText(classifier, "ignored"), "blockedword")
		})
	}

	ordinary := &dto.ClaudeRequest{System: "ordinary", Messages: []dto.ClaudeMessage{{Role: "user", Content: "blockedword"}}}
	require.Equal(t, "blockedword", relaySensitiveText(ordinary, "blockedword"))
	require.Equal(t, "blockedword", relaySensitiveText(dto.ClaudeRequest{}, "blockedword"))

}
