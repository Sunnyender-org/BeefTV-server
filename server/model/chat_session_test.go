package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChatSessionModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.UsingSQLite = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := DB
	DB = db
	require.NoError(t, db.AutoMigrate(&ChatSession{}, &ChatMessage{}))
	t.Cleanup(func() {
		DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestChatSessionLifecycleIsUserScoped(t *testing.T) {
	setupChatSessionModelTestDB(t)

	session, err := CreateChatSession(1, "  Demo  ", "claude-sonnet-4-6")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(session.PublicID, "chat_"))
	require.Equal(t, "Demo", session.Title)
	require.Equal(t, ChatSessionStatusActive, session.Status)

	_, err = GetChatSessionByPublicID(2, session.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	updated, err := UpdateChatSession(1, session.PublicID, map[string]any{
		"title":  "Renamed",
		"status": ChatSessionStatusArchived,
	})
	require.NoError(t, err)
	require.Equal(t, "Renamed", updated.Title)
	require.Equal(t, ChatSessionStatusArchived, updated.Status)

	sessions, total, err := ListChatSessions(1, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, sessions, 1)

	require.NoError(t, DeleteChatSession(1, session.PublicID))
	_, err = GetChatSessionByPublicID(1, session.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestChatMessageLifecycleAndIdempotentCreate(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	message, err := CreateChatMessage(&ChatMessage{
		PublicID:        "msg_client_retry",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "assistant",
		Status:          ChatMessageStatusStreaming,
		Model:           "gpt-5.5",
		Content:         "",
	})
	require.NoError(t, err)
	require.Equal(t, "msg_client_retry", message.PublicID)

	retry, err := CreateChatMessage(&ChatMessage{
		PublicID:        "msg_client_retry",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "assistant",
		Status:          ChatMessageStatusCompleted,
		Model:           "gpt-5.5",
		Content:         "hello",
	})
	require.NoError(t, err)
	require.Equal(t, message.ID, retry.ID)
	require.Equal(t, "hello", retry.Content)
	require.Equal(t, ChatMessageStatusCompleted, retry.Status)

	require.NoError(t, DB.Model(&ChatMessage{}).Where("id = ?", retry.ID).Update("updated_at", int64(100)).Error)
	require.NoError(t, DB.Model(&ChatSession{}).Where("public_id = ?", session.PublicID).Update("updated_at", int64(200)).Error)
	duplicate, err := CreateChatMessage(&ChatMessage{
		PublicID:        "msg_client_retry",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "assistant",
		Status:          ChatMessageStatusCompleted,
		Model:           "gpt-5.5",
		Content:         "hello",
	})
	require.NoError(t, err)
	require.Equal(t, retry.ID, duplicate.ID)
	require.EqualValues(t, 100, duplicate.UpdatedAt)
	sessionAfterDuplicate, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.EqualValues(t, 200, sessionAfterDuplicate.UpdatedAt)

	messages, total, err := ListChatMessages(1, session.PublicID, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, messages, 1)

	updated, err := UpdateChatMessage(1, message.PublicID, map[string]any{
		"status":  ChatMessageStatusAborted,
		"content": "partial",
	})
	require.NoError(t, err)
	require.Equal(t, ChatMessageStatusAborted, updated.Status)
	require.Equal(t, "partial", updated.Content)

	require.NoError(t, DeleteChatMessage(1, message.PublicID))
	_, err = GetChatMessageByPublicID(1, message.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestChatSessionTitleFillsFromFirstUserMessage(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "", "gpt-5.5")
	require.NoError(t, err)
	require.Equal(t, DefaultChatSessionTitle, session.Title)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_cat",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         "  一只橘猫坐在白色窗台上，窗外是雨后的绿色花园  ",
	})
	require.NoError(t, err)

	named, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "一只橘猫坐在白色窗台上，窗外是雨后的绿色花园", named.Title)
}

func TestChatSessionTitleCapsFirstUserText(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "", "gpt-5.5")
	require.NoError(t, err)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_long",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         strings.Repeat("湖", 80),
	})
	require.NoError(t, err)

	named, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("湖", 60), named.Title)
}

func TestChatSessionTitleDoesNotOverwriteExplicitCreateTitle(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "项目讨论", "gpt-5.5")
	require.NoError(t, err)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_project",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         "一只橘猫坐在白色窗台上",
	})
	require.NoError(t, err)

	after, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "项目讨论", after.Title)
}

func TestChatSessionTitlePreservesManualRename(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "", "gpt-5.5")
	require.NoError(t, err)

	renamed, err := UpdateChatSession(1, session.PublicID, map[string]any{
		"title": "工作笔记",
	})
	require.NoError(t, err)
	require.Equal(t, "工作笔记", renamed.Title)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_after_rename",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         "一只橘猫坐在白色窗台上",
	})
	require.NoError(t, err)

	after, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "工作笔记", after.Title)
}

func TestChatSessionTitleIgnoresLaterMessageUpdates(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "", "gpt-5.5")
	require.NoError(t, err)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_first",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         "清晨湖边，一只白色小船轻轻漂动",
	})
	require.NoError(t, err)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_second",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusCompleted,
		Content:         "自然风景，不要改标题",
	})
	require.NoError(t, err)

	_, err = UpdateChatMessage(1, "msg_user_first", map[string]any{
		"content": "编辑后的第一句，也不该改标题",
	})
	require.NoError(t, err)

	after, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "清晨湖边，一只白色小船轻轻漂动", after.Title)
}

func TestChatSessionTitleFillOnUserContentUpdateAndSkipsAssistant(t *testing.T) {
	setupChatSessionModelTestDB(t)
	session, err := CreateChatSession(1, "", "gpt-5.5")
	require.NoError(t, err)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_assistant",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "assistant",
		Status:          ChatMessageStatusStreaming,
		Content:         "正在生成图片 (1%)",
	})
	require.NoError(t, err)
	stillDefault, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, DefaultChatSessionTitle, stillDefault.Title)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_user_empty",
		SessionPublicID: session.PublicID,
		UserId:          1,
		Role:            "user",
		Status:          ChatMessageStatusStreaming,
		Content:         "   ",
	})
	require.NoError(t, err)
	stillDefault, err = GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, DefaultChatSessionTitle, stillDefault.Title)

	_, err = UpdateChatMessage(1, "msg_user_empty", map[string]any{
		"status":  ChatMessageStatusCompleted,
		"content": "一只橘猫坐在白色窗台上",
	})
	require.NoError(t, err)
	named, err := GetChatSessionByPublicID(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "一只橘猫坐在白色窗台上", named.Title)
}

func TestFillPlaceholderChatSessionTitleSQLIsCrossDialect(t *testing.T) {
	db := setupChatSessionModelTestDB(t)
	stmt := db.Session(&gorm.Session{DryRun: true}).Model(&ChatSession{}).
		Where("user_id = ? AND public_id = ? AND status != ?", 1, "chat_x", ChatSessionStatusDeleted).
		Where("title = ? OR title = ? OR title IS NULL", DefaultChatSessionTitle, "").
		Updates(map[string]any{
			"title":      "一只橘猫",
			"updated_at": int64(1),
		}).Statement
	sql := strings.ToLower(stmt.SQL.String())
	require.Contains(t, sql, "title")
	require.Contains(t, sql, " is null")
	require.NotContains(t, sql, "@>")
	require.NotContains(t, sql, "ilike")
	require.NotContains(t, sql, "jsonb")
	require.NotContains(t, sql, "group_concat")
}
