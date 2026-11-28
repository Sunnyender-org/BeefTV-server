package controller

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type chatSessionCreateRequest struct {
	Title string `json:"title"`
	Model string `json:"model"`
}

type chatSessionUpdateRequest struct {
	Title  *string `json:"title"`
	Model  *string `json:"model"`
	Status *string `json:"status"`
}

type chatMessageCreateRequest struct {
	ID            string `json:"id"`
	Role          string `json:"role"`
	Status        string `json:"status"`
	Model         string `json:"model"`
	Content       string `json:"content"`
	ToolCallsJSON string `json:"tool_calls_json"`
	MetadataJSON  string `json:"metadata_json"`
}

type chatMessageUpdateRequest struct {
	Status        *string `json:"status"`
	Model         *string `json:"model"`
	Content       *string `json:"content"`
	ToolCallsJSON *string `json:"tool_calls_json"`
	MetadataJSON  *string `json:"metadata_json"`
}

func handleChatNotFound(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	if err == gorm.ErrRecordNotFound {
		common.ApiErrorMsg(c, "记录不存在")
		return true
	}
	common.ApiError(c, err)
	return true
}

func GetChatSessions(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	userId := c.GetInt("id")

	sessions, total, err := model.ListChatSessions(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(sessions)
	common.ApiSuccess(c, pageInfo)
}

func CreateChatSession(c *gin.Context) {
	userId := c.GetInt("id")
	var req chatSessionCreateRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	session, err := model.CreateChatSession(userId, req.Title, req.Model)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, session)
}

func GetChatSession(c *gin.Context) {
	session, err := model.GetChatSessionByPublicID(c.GetInt("id"), c.Param("session_id"))
	if handleChatNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, session)
}

func UpdateChatSession(c *gin.Context) {
	var req chatSessionUpdateRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	updates := map[string]any{}
	if req.Title != nil {
		updates["title"] = strings.TrimSpace(*req.Title)
	}
	if req.Model != nil {
		updates["model"] = strings.TrimSpace(*req.Model)
	}
	if req.Status != nil {
		status := strings.TrimSpace(*req.Status)
		switch status {
		case model.ChatSessionStatusActive, model.ChatSessionStatusArchived:
			updates["status"] = status
		default:
			common.ApiError(c, fmt.Errorf("invalid session status: %s", status))
			return
		}
	}
	session, err := model.UpdateChatSession(c.GetInt("id"), c.Param("session_id"), updates)
	if handleChatNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, session)
}

func DeleteChatSession(c *gin.Context) {
	if err := model.DeleteChatSession(c.GetInt("id"), c.Param("session_id")); handleChatNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, gin.H{"id": c.Param("session_id")})
}

func GetChatMessages(c *gin.Context) {
	userId := c.GetInt("id")
	sessionID := c.Param("session_id")
	if _, err := model.GetChatSessionByPublicID(userId, sessionID); handleChatNotFound(c, err) {
		return
	}
	pageInfo := common.GetPageQuery(c)
	var messages []*model.ChatMessage
	var total int64
	var err error
	if c.Query("order") == "latest" {
		messages, total, err = model.ListLatestChatMessages(userId, sessionID, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	} else {
		messages, total, err = model.ListChatMessages(userId, sessionID, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(messages)
	common.ApiSuccess(c, pageInfo)
}

func CreateChatMessage(c *gin.Context) {
	userId := c.GetInt("id")
	sessionID := c.Param("session_id")
	if _, err := model.GetChatSessionByPublicID(userId, sessionID); handleChatNotFound(c, err) {
		return
	}
	var req chatMessageCreateRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	role := strings.TrimSpace(req.Role)
	switch role {
	case "system", "user", "assistant", "tool":
	default:
		common.ApiError(c, fmt.Errorf("invalid message role: %s", role))
		return
	}
	message, err := model.CreateChatMessage(&model.ChatMessage{
		PublicID:        req.ID,
		SessionPublicID: sessionID,
		UserId:          userId,
		Role:            role,
		Status:          req.Status,
		Model:           req.Model,
		Content:         req.Content,
		ToolCallsJSON:   req.ToolCallsJSON,
		MetadataJSON:    req.MetadataJSON,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, message)
}

func UpdateChatMessage(c *gin.Context) {
	var req chatMessageUpdateRequest
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiError(c, err)
		return
	}
	updates := map[string]any{}
	if req.Status != nil {
		updates["status"] = model.NormalizeChatMessageStatusForUpdate(*req.Status)
	}
	if req.Model != nil {
		updates["model"] = strings.TrimSpace(*req.Model)
	}
	if req.Content != nil {
		updates["content"] = *req.Content
	}
	if req.ToolCallsJSON != nil {
		updates["tool_calls_json"] = *req.ToolCallsJSON
	}
	if req.MetadataJSON != nil {
		updates["metadata_json"] = *req.MetadataJSON
	}
	message, err := model.UpdateChatMessage(c.GetInt("id"), c.Param("message_id"), updates)
	if handleChatNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, message)
}

func DeleteChatMessage(c *gin.Context) {
	if err := model.DeleteChatMessage(c.GetInt("id"), c.Param("message_id")); handleChatNotFound(c, err) {
		return
	}
	common.ApiSuccess(c, gin.H{"id": c.Param("message_id")})
}
