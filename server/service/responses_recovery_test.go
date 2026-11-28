package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTryStartResponsesEncryptedContextFreshRetry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)

	err := NewResponsesEncryptedContextMismatchError("encrypted content mismatch", http.StatusBadRequest)

	require.True(t, TryStartResponsesEncryptedContextFreshRetry(c, err, replayableResponsesHistory()))
	require.True(t, ShouldForceResponsesFreshSession(c))
	require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, err, replayableResponsesHistory()), "fresh retry should only be armed once")
}

func TestTryStartResponsesEncryptedContextFreshRetrySkipsCommittedResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.String(http.StatusOK, "already streamed")

	err := NewResponsesEncryptedContextMismatchError("encrypted content mismatch", http.StatusBadRequest)

	require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, err, replayableResponsesHistory()))
	require.False(t, ShouldForceResponsesFreshSession(c))
}

func TestTryStartResponsesEncryptedContextFreshRetrySkipsOtherErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	err := types.NewOpenAIError(errFromString("other"), types.ErrorCodeBadResponse, http.StatusBadGateway)

	require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, err, replayableResponsesHistory()))
	require.False(t, ShouldForceResponsesFreshSession(c))
}

func replayableResponsesHistory() *dto.OpenAIResponsesRequest {
	return &dto.OpenAIResponsesRequest{Input: []byte(`[
		{"role":"user","content":"Remember CEDAR-719"},
		{"type":"reasoning","encrypted_content":"foreign-ciphertext"},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ACK"}]},
		{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"50 CNY"},
		{"role":"user","content":"Continue"}
	]`)}
}

func TestResponsesSessionGroupRecoveryPreservesVisibleHistory(t *testing.T) {
	for _, code := range []string{"SESSION_GROUP_UNKNOWN", "SESSION_GROUP_AMBIGUOUS"} {
		t.Run(code, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			upstream := types.WithOpenAIError(types.OpenAIError{Code: code, Message: "provider session unavailable", Type: "upstream_error"}, http.StatusBadRequest)
			apiErr := NormalizeResponsesEncryptedContextMismatch(c, upstream)
			request := replayableResponsesHistory()
			require.True(t, TryStartResponsesEncryptedContextFreshRetry(c, apiErr, request))
			body, err := common.Marshal(request)
			require.NoError(t, err)
			body, err = SanitizeOpenAIResponsesFreshSessionPayload(body)
			require.NoError(t, err)
			var replay dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal(body, &replay))
			var original, actual []map[string]any
			require.NoError(t, common.Unmarshal(request.Input, &original))
			require.NoError(t, common.Unmarshal(replay.Input, &actual))
			want := append(original[:1:1], original[2:]...)
			require.Equal(t, want, actual, "messages, calls and tool results must retain content and order")
			require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, apiErr, request))
		})
	}
}

func TestResponsesEncryptedContextRecoveryRejectsIncompleteHistory(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{"compaction", `{"input":[{"role":"user","content":"continue"},{"type":"reasoning","encrypted_content":"r"},{"type":"compaction","encrypted_content":"only-copy"}]}`},
		{"compaction_summary", `{"input":[{"role":"user","content":"continue"},{"type":"reasoning"},{"type":"compaction_summary"}]}`},
		{"compaction_trigger", `{"input":[{"role":"user","content":"continue"},{"type":"reasoning"},{"type":"compaction_trigger"}]}`},
		{"item_reference", `{"input":[{"role":"user","content":"continue"},{"type":"reasoning"},{"type":"item_reference","id":"msg_old"}]}`},
		{"previous_response", `{"previous_response_id":"resp_old","input":[{"role":"user","content":"continue"},{"type":"reasoning"}]}`},
		{"conversation", `{"conversation":{"id":"conv_old"},"input":[{"role":"user","content":"continue"},{"type":"reasoning"}]}`},
		{"unknown_ciphertext", `{"input":[{"role":"user","content":[{"type":"extension","encrypted_content":"only-copy"}]},{"type":"reasoning"}]}`},
		{"no_reasoning", `{"input":[{"role":"user","content":"continue"}]}`},
		{"no_visible_history", `{"input":[{"type":"reasoning","encrypted_content":"r"}]}`},
		{"string_input", `{"input":"continue"}`},
		{"null_item", `{"input":[null,{"type":"reasoning"}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var request dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal([]byte(test.body), &request))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			err := NewResponsesEncryptedContextMismatchError("SESSION_GROUP_UNKNOWN", http.StatusBadRequest)
			require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, err, &request))
			require.False(t, ShouldForceResponsesFreshSession(c))
		})
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	err := NewResponsesEncryptedContextMismatchError("SESSION_GROUP_UNKNOWN", http.StatusBadRequest)
	require.False(t, TryStartResponsesEncryptedContextFreshRetry(c, err, &dto.OpenAIResponsesCompactionRequest{}))
}

func TestSanitizeOpenAIResponsesFreshSessionPayload(t *testing.T) {
	input := []byte(`{
		"model":"gpt-5.5",
		"previous_response_id":"resp_old",
		"prompt_cache_retention":{"type":"24h"},
		"safety_identifier":"user_1",
		"stream_options":{"include_usage":true},
		"input":[
			{"type":"reasoning","encrypted_content":"valid-looking-token","summary":[]},
			{"type":"message","encrypted_content":"leave-me","content":"hello"}
		]
	}`)

	output, err := SanitizeOpenAIResponsesFreshSessionPayload(input)
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, common.Unmarshal(output, &payload))
	require.NotContains(t, payload, "previous_response_id")
	require.NotContains(t, payload, "prompt_cache_retention")
	require.NotContains(t, payload, "safety_identifier")
	require.NotContains(t, payload, "stream_options")

	items := payload["input"].([]any)
	require.Len(t, items, 1)
	message := items[0].(map[string]any)
	require.Equal(t, "leave-me", message["encrypted_content"])
}

func TestSanitizeOpenAIResponsesContinuityPayloadKeepsOnlyPinnedBinding(t *testing.T) {
	c := newResponsesContinuityTestContext(167, "acct-1")
	encryptedContent := "valid-looking-token"
	RecordResponsesEncryptedContinuity(c, "rs_1", encryptedContent)

	input := []byte(`{
		"model":"gpt-5.5",
		"previous_response_id":"resp_old",
		"input":[
			{"type":"reasoning","id":"rs_1","encrypted_content":"valid-looking-token","summary":[]},
			{"type":"reasoning","id":"rs_2","encrypted_content":"valid-looking-token","summary":[]},
			{"type":"message","encrypted_content":"leave-me","content":"hello"}
		]
	}`)

	output, err := SanitizeOpenAIResponsesContinuityPayload(c, input)
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, common.Unmarshal(output, &payload))
	require.NotContains(t, payload, "previous_response_id")
	items := payload["input"].([]any)
	pinned := items[0].(map[string]any)
	message := items[1].(map[string]any)
	require.Len(t, items, 2)
	require.Equal(t, encryptedContent, pinned["encrypted_content"])
	require.Equal(t, "leave-me", message["encrypted_content"])
}

func TestSanitizeOpenAIResponsesContinuityPayloadDropsDifferentAccount(t *testing.T) {
	recordContext := newResponsesContinuityTestContext(167, "acct-1")
	RecordResponsesEncryptedContinuity(recordContext, "rs_1", "valid-looking-token")

	sendContext := newResponsesContinuityTestContext(167, "acct-2")
	output, err := SanitizeOpenAIResponsesContinuityPayload(sendContext, []byte(`{
		"input":[{"type":"reasoning","id":"rs_1","encrypted_content":"valid-looking-token"}]
	}`))
	require.NoError(t, err)

	var payload map[string]any
	require.NoError(t, common.Unmarshal(output, &payload))
	require.Empty(t, payload["input"].([]any))
}

func newResponsesContinuityTestContext(channelID int, accountID string) *gin.Context {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	common.SetContextKey(c, constant.ContextKeyChannelId, channelID)
	c.Set("codex_account_id", accountID)
	return c
}
