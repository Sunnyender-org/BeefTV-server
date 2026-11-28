package helper

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const responsesStreamIdentityKey = "responses_stream_identity"

type responsesStreamIdentity struct {
	ID           string
	HasCreatedAt bool
	CreatedAt    int
	Model        string
}

// Sparse lifecycle events must not erase identity already delivered to the client.
func rememberResponsesStreamIdentity(c *gin.Context, response *dto.OpenAIResponsesResponse, data string) {
	value, _ := c.Get(responsesStreamIdentityKey)
	meta, _ := value.(responsesStreamIdentity)
	if response.ID != "" {
		meta.ID = response.ID
	}
	if response.Model != "" {
		meta.Model = response.Model
	}
	if gjson.Get(data, "response.created_at").Exists() && (!meta.HasCreatedAt || response.CreatedAt != 0) {
		meta.CreatedAt = response.CreatedAt
		meta.HasCreatedAt = true
	}
	c.Set(responsesStreamIdentityKey, meta)
}

// WriteResponsesStreamError emits one complete failure response for strict
// Responses clients, preserving the identity of an already-started response.
func WriteResponsesStreamError(c *gin.Context, apiErr *types.NewAPIError) error {
	const writtenKey = "responses_stream_failure_written"
	if c.GetBool(writtenKey) {
		return nil
	}
	identity, _ := c.Get(responsesStreamIdentityKey)
	meta, _ := identity.(responsesStreamIdentity)
	if meta.ID == "" {
		meta.ID = "resp_" + common.GetUUID()
	}
	if !meta.HasCreatedAt {
		meta.CreatedAt = int(time.Now().Unix())
	}
	if meta.Model == "" {
		meta.Model = c.GetString("original_model")
	}
	data, err := common.Marshal(gin.H{
		"type":            "response.failed",
		"sequence_number": c.GetInt("responses_stream_next_sequence"),
		"response": gin.H{
			"id": meta.ID, "created_at": meta.CreatedAt, "model": meta.Model,
			"object": "response", "status": "failed", "error": apiErr.ToOpenAIError(),
			"output": []any{}, "usage": nil, "incomplete_details": nil,
		},
	})
	if err != nil {
		return err
	}
	SetEventStreamHeaders(c)
	if err = ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(data)); err != nil {
		return err
	}
	c.Set(writtenKey, true)
	return nil
}
