package controller

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type chatAPIResponse struct {
	Success bool                   `json:"success"`
	Message string                 `json:"message"`
	Data    map[string]interface{} `json:"data"`
}

func setupChatSessionControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.ChatSession{}, &model.ChatMessage{}))
	t.Cleanup(func() {
		model.DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func decodeChatAPIResponse(t *testing.T, body []byte) chatAPIResponse {
	t.Helper()
	var resp chatAPIResponse
	require.NoError(t, common.Unmarshal(body, &resp))
	return resp
}

func TestChatSessionControllerCreatesAndListsUserSessions(t *testing.T) {
	setupChatSessionControllerTestDB(t)

	createCtx, createRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/chat/sessions", map[string]any{
		"title": "Demo",
		"model": "claude-sonnet-4-6",
	}, 1)
	CreateChatSession(createCtx)
	require.Equal(t, http.StatusOK, createRecorder.Code)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	sessionID, _ := created.Data["id"].(string)
	require.True(t, strings.HasPrefix(sessionID, "chat_"))

	listCtx, listRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/chat/sessions", nil, 1)
	GetChatSessions(listCtx)
	listed := decodeChatAPIResponse(t, listRecorder.Body.Bytes())
	require.True(t, listed.Success)
	require.EqualValues(t, 1, listed.Data["total"])

	otherCtx, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/chat/sessions/"+sessionID, nil, 2)
	otherCtx.Params = gin.Params{{Key: "session_id", Value: sessionID}}
	GetChatSession(otherCtx)
	other := decodeChatAPIResponse(t, otherRecorder.Body.Bytes())
	require.False(t, other.Success)
}

func TestChatMessageControllerPersistsMessagesUnderSession(t *testing.T) {
	setupChatSessionControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	createCtx, createRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/chat/sessions/"+session.PublicID+"/messages", map[string]any{
		"id":      "msg_from_browser",
		"role":    "assistant",
		"status":  "completed",
		"model":   "gpt-5.5",
		"content": "hello",
	}, 1)
	createCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	CreateChatMessage(createCtx)
	created := decodeChatAPIResponse(t, createRecorder.Body.Bytes())
	require.True(t, created.Success)
	require.Equal(t, "msg_from_browser", created.Data["id"])

	retryCtx, retryRecorder := newAuthenticatedContext(t, http.MethodPost, "/api/chat/sessions/"+session.PublicID+"/messages", map[string]any{
		"id":      "msg_from_browser",
		"role":    "assistant",
		"status":  "completed",
		"model":   "gpt-5.5",
		"content": "hello after stream",
	}, 1)
	retryCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	CreateChatMessage(retryCtx)
	retry := decodeChatAPIResponse(t, retryRecorder.Body.Bytes())
	require.True(t, retry.Success)
	require.Equal(t, "hello after stream", retry.Data["content"])

	listCtx, listRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/chat/sessions/"+session.PublicID+"/messages", nil, 1)
	listCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetChatMessages(listCtx)
	listed := decodeChatAPIResponse(t, listRecorder.Body.Bytes())
	require.True(t, listed.Success)
	require.EqualValues(t, 1, listed.Data["total"])
}

func TestChatMessageControllerListsNewestPageInDisplayOrder(t *testing.T) {
	setupChatSessionControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Long chat", "gpt-5.5")
	require.NoError(t, err)

	for index := 1; index <= 105; index++ {
		message := &model.ChatMessage{
			PublicID:        fmt.Sprintf("msg_%03d", index),
			SessionPublicID: session.PublicID,
			UserId:          1,
			Role:            "assistant",
			Status:          model.ChatMessageStatusCompleted,
			Content:         fmt.Sprintf("message %03d", index),
			CreatedAt:       int64(index),
			UpdatedAt:       int64(index),
		}
		require.NoError(t, model.DB.Create(message).Error)
	}

	listCtx, listRecorder := newAuthenticatedContext(
		t,
		http.MethodGet,
		"/api/chat/sessions/"+session.PublicID+"/messages?order=latest&p=1&page_size=100",
		nil,
		1,
	)
	listCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetChatMessages(listCtx)

	listed := decodeChatAPIResponse(t, listRecorder.Body.Bytes())
	require.True(t, listed.Success)
	require.EqualValues(t, 105, listed.Data["total"])
	items, ok := listed.Data["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 100)
	first, ok := items[0].(map[string]interface{})
	require.True(t, ok)
	last, ok := items[len(items)-1].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "msg_006", first["id"])
	require.Equal(t, "msg_105", last["id"])
}
