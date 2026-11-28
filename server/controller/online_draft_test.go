package controller

import (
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

type onlineDraftAPIResponse struct {
	Success bool                   `json:"success"`
	Message string                 `json:"message"`
	Data    map[string]interface{} `json:"data"`
}

func setupOnlineDraftControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	common.UsingSQLite = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.ChatSession{}, &model.ChatMessage{}, &model.OnlineSessionDraft{}, &model.OnlineLegacyHistoryImport{}))
	t.Cleanup(func() {
		model.DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func decodeOnlineDraftAPIResponse(t *testing.T, body []byte) onlineDraftAPIResponse {
	t.Helper()
	var resp onlineDraftAPIResponse
	require.NoError(t, common.Unmarshal(body, &resp))
	return resp
}

func TestOnlineDraftHappyPut(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID, nil, 1)
	getCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetOnlineDraft(getCtx)
	require.Equal(t, http.StatusOK, getRecorder.Code)
	got := decodeOnlineDraftAPIResponse(t, getRecorder.Body.Bytes())
	require.True(t, got.Success)
	require.EqualValues(t, 0, got.Data["version"])

	putCtx, putRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/online/drafts/"+session.PublicID, map[string]any{
		"version":           0,
		"text":              "typed draft",
		"client_updated_at": int64(1700000000),
	}, 1)
	putCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	putCtx.Request.Header.Set("If-Match", "0")
	PutOnlineDraft(putCtx)
	require.Equal(t, http.StatusOK, putRecorder.Code)
	saved := decodeOnlineDraftAPIResponse(t, putRecorder.Body.Bytes())
	require.True(t, saved.Success)
	require.Equal(t, "typed draft", saved.Data["text"])
	require.EqualValues(t, 1, saved.Data["version"])
	require.Equal(t, "1", putRecorder.Header().Get("ETag"))

	reloadCtx, reloadRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID, nil, 1)
	reloadCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetOnlineDraft(reloadCtx)
	reloaded := decodeOnlineDraftAPIResponse(t, reloadRecorder.Body.Bytes())
	require.Equal(t, "typed draft", reloaded.Data["text"])
	require.EqualValues(t, 1, reloaded.Data["version"])
}

func TestOnlineDraftConflictKeepsOriginalAndCreatesCopy(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	firstCtx, firstRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/online/drafts/"+session.PublicID, map[string]any{
		"version": 0,
		"text":    "server wins",
	}, 1)
	firstCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	PutOnlineDraft(firstCtx)
	require.Equal(t, http.StatusOK, firstRecorder.Code)

	conflictCtx, conflictRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/online/drafts/"+session.PublicID, map[string]any{
		"version": 0,
		"text":    "device b draft",
	}, 1)
	conflictCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	PutOnlineDraft(conflictCtx)
	require.Equal(t, http.StatusConflict, conflictRecorder.Code)
	conflict := decodeOnlineDraftAPIResponse(t, conflictRecorder.Body.Bytes())
	require.False(t, conflict.Success)
	require.Equal(t, "草稿已在其他设备更新，当前内容未覆盖。", conflict.Message)
	copyID, _ := conflict.Data["copy_id"].(string)
	require.True(t, strings.HasPrefix(copyID, "dcopy_"))
	require.Equal(t, "device b draft", conflict.Data["text"])

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID, nil, 1)
	getCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetOnlineDraft(getCtx)
	current := decodeOnlineDraftAPIResponse(t, getRecorder.Body.Bytes())
	require.Equal(t, "server wins", current.Data["text"])
	require.EqualValues(t, 1, current.Data["version"])

	copiesCtx, copiesRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID+"/copies", nil, 1)
	copiesCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	ListOnlineDraftCopies(copiesCtx)
	require.Equal(t, http.StatusOK, copiesRecorder.Code)
	listed := decodeOnlineDraftAPIResponse(t, copiesRecorder.Body.Bytes())
	items, ok := listed.Data["items"].([]interface{})
	require.True(t, ok)
	require.Len(t, items, 1)
	item, ok := items[0].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, copyID, item["copy_id"])
	require.Equal(t, "device b draft", item["text"])
	require.Equal(t, model.OnlineDraftStatusConflictCopy, item["status"])
}

func TestOnlineDraftForeignSessionNotFound(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	getCtx, getRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID, nil, 2)
	getCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetOnlineDraft(getCtx)
	require.Equal(t, http.StatusNotFound, getRecorder.Code)
	got := decodeOnlineDraftAPIResponse(t, getRecorder.Body.Bytes())
	require.False(t, got.Success)
	require.Equal(t, "会话不存在", got.Message)

	putCtx, putRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/online/drafts/"+session.PublicID, map[string]any{
		"version": 0,
		"text":    "stolen",
	}, 2)
	putCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	PutOnlineDraft(putCtx)
	require.Equal(t, http.StatusNotFound, putRecorder.Code)

	count, err := model.CountOnlineDraftsByUserAndSession(2, session.PublicID)
	require.NoError(t, err)
	require.EqualValues(t, 0, count)
}

func TestOnlineDraftOwnershipIsolation(t *testing.T) {
	setupOnlineDraftControllerTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)
	putCtx, putRecorder := newAuthenticatedContext(t, http.MethodPut, "/api/online/drafts/"+session.PublicID, map[string]any{
		"version": 0,
		"text":    "owner draft",
	}, 1)
	putCtx.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	PutOnlineDraft(putCtx)
	require.Equal(t, http.StatusOK, putRecorder.Code)

	otherGet, otherRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/"+session.PublicID, nil, 2)
	otherGet.Params = gin.Params{{Key: "session_id", Value: session.PublicID}}
	GetOnlineDraft(otherGet)
	require.Equal(t, http.StatusNotFound, otherRecorder.Code)

	missingCtx, missingRecorder := newAuthenticatedContext(t, http.MethodGet, "/api/online/drafts/chat_missing", nil, 1)
	missingCtx.Params = gin.Params{{Key: "session_id", Value: "chat_missing"}}
	GetOnlineDraft(missingCtx)
	require.Equal(t, http.StatusNotFound, missingRecorder.Code)
}
