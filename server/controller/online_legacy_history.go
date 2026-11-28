package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type onlineLegacyHistoryImportRequest struct {
	Items []onlineLegacyHistoryItemRequest `json:"items"`
}

type onlineLegacyHistoryItemRequest struct {
	SourceID           string                              `json:"source_id"`
	ClaimedUserID      json.RawMessage                     `json:"claimed_user_id"`
	ClaimedUserIDCamel json.RawMessage                     `json:"claimedUserId"`
	OwnerUserID        json.RawMessage                     `json:"owner_user_id"`
	OwnerUserIDCamel   json.RawMessage                     `json:"ownerUserId"`
	UserID             json.RawMessage                     `json:"user_id"`
	UserIDCamel        json.RawMessage                     `json:"userId"`
	Title              string                              `json:"title"`
	Model              string                              `json:"model"`
	Messages           []onlineLegacyHistoryMessageRequest `json:"messages"`
}

type onlineLegacyHistoryMessageRequest struct {
	Role    string `json:"role"`
	Status  string `json:"status"`
	Model   string `json:"model"`
	Content string `json:"content"`
}

func ImportOnlineLegacyHistory(c *gin.Context) {
	var req onlineLegacyHistoryImportRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		writeOnlineAPIError(c, http.StatusBadRequest, "请求格式不正确", nil)
		return
	}
	userID := c.GetInt("id")
	items := make([]service.LegacyHistoryItemInput, 0, len(req.Items))
	for _, item := range req.Items {
		input := service.LegacyHistoryItemInput{
			SourceID:      item.SourceID,
			ClaimedUserID: firstPresentUserID(item.ClaimedUserID, item.ClaimedUserIDCamel, item.OwnerUserID, item.OwnerUserIDCamel, item.UserID, item.UserIDCamel),
			Title:         item.Title,
			Model:         item.Model,
		}
		for _, message := range item.Messages {
			input.Messages = append(input.Messages, service.LegacyHistoryMessageInput{
				Role:    message.Role,
				Status:  message.Status,
				Model:   message.Model,
				Content: message.Content,
			})
		}
		items = append(items, input)
	}
	result := service.ImportOnlineLegacyHistory(userID, items)
	common.ApiSuccess(c, result)
}

func firstPresentUserID(values ...json.RawMessage) *int {
	for _, raw := range values {
		if value, present := parseOptionalUserID(raw); present {
			return &value
		}
	}
	return nil
}

func parseOptionalUserID(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false
	}
	var asInt int64
	if err := common.Unmarshal(trimmed, &asInt); err == nil {
		return int(asInt), true
	}
	var asFloat float64
	if err := common.Unmarshal(trimmed, &asFloat); err == nil {
		return int(asFloat), true
	}
	var asString string
	if err := common.Unmarshal(trimmed, &asString); err != nil {
		return 0, true
	}
	asString = strings.TrimSpace(asString)
	if asString == "" {
		return 0, false
	}
	parsed, err := strconv.Atoi(asString)
	if err != nil {
		return 0, true
	}
	return parsed, true
}
