package helper

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponsesFailurePreservesStartedResponseIdentity(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set("original_model", "grok-alias")
	sequence := 17
	created := dto.ResponsesStreamResponse{SequenceNumber: &sequence, Type: "response.created", Response: &dto.OpenAIResponsesResponse{
		ID: "resp_existing", CreatedAt: 1789100000, Model: "grok-4.6",
	}}
	data, err := common.Marshal(created)
	require.NoError(t, err)
	require.NoError(t, ResponseChunkData(c, created, string(data)))
	var sparse dto.ResponsesStreamResponse
	sparseData := `{"type":"response.in_progress","sequence_number":18,"response":{"id":"resp_existing","status":"in_progress"}}`
	require.NoError(t, common.UnmarshalJsonStr(sparseData, &sparse))
	require.NoError(t, ResponseChunkData(c, sparse, sparseData))
	sequence = 19
	delta := dto.ResponsesStreamResponse{Type: "response.output_text.delta", SequenceNumber: &sequence, Delta: "partial"}
	data, err = common.Marshal(delta)
	require.NoError(t, err)
	require.NoError(t, ResponseChunkData(c, delta, string(data)))
	recorder.Body.Reset()
	err = WriteResponsesStreamError(c, types.WithOpenAIError(types.OpenAIError{
		Type: "server_error", Code: "upstream_error", Message: "temporary upstream failure",
	}, http.StatusInternalServerError))
	require.NoError(t, err)
	_, failure := parseSingleSSEEvent(t, recorder.Body.String())
	require.Equal(t, "resp_existing", gjson.Get(failure, "response.id").String())
	require.Equal(t, int64(1789100000), gjson.Get(failure, "response.created_at").Int())
	require.Equal(t, "grok-4.6", gjson.Get(failure, "response.model").String())
	require.True(t, gjson.Get(failure, "response.output").IsArray())
	require.Equal(t, int64(20), gjson.Get(failure, "sequence_number").Int())
}

func TestResponsesFailurePreservesExplicitZeroTimestamp(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	var created dto.ResponsesStreamResponse
	data := `{"type":"response.created","sequence_number":0,"response":{"id":"resp_zero","created_at":0,"model":"grok-4.6"}}`
	require.NoError(t, common.UnmarshalJsonStr(data, &created))
	require.NoError(t, ResponseChunkData(c, created, data))
	var sparse dto.ResponsesStreamResponse
	data = `{"type":"response.in_progress","sequence_number":1,"response":{}}`
	require.NoError(t, common.UnmarshalJsonStr(data, &sparse))
	require.NoError(t, ResponseChunkData(c, sparse, data))
	recorder.Body.Reset()
	require.NoError(t, WriteResponsesStreamError(c, types.WithOpenAIError(types.OpenAIError{Type: "server_error", Message: "temporary failure"}, http.StatusInternalServerError)))
	_, failure := parseSingleSSEEvent(t, recorder.Body.String())
	require.Equal(t, "resp_zero", gjson.Get(failure, "response.id").String())
	require.Equal(t, "grok-4.6", gjson.Get(failure, "response.model").String())
	require.True(t, gjson.Get(failure, "response.created_at").Exists())
	require.Zero(t, gjson.Get(failure, "response.created_at").Int())
	require.Equal(t, int64(2), gjson.Get(failure, "sequence_number").Int())
}
