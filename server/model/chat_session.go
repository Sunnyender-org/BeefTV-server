package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	ChatSessionStatusActive   = "active"
	ChatSessionStatusArchived = "archived"
	ChatSessionStatusDeleted  = "deleted"

	ChatMessageStatusStreaming = "streaming"
	ChatMessageStatusCompleted = "completed"
	ChatMessageStatusFailed    = "failed"
	ChatMessageStatusAborted   = "aborted"

	DefaultChatSessionTitle  = "新对话"
	maxChatSessionTitleRunes = 60
)

type ChatSession struct {
	ID        int64  `json:"-" gorm:"primary_key;AUTO_INCREMENT"`
	PublicID  string `json:"id" gorm:"type:varchar(64);uniqueIndex"`
	UserId    int    `json:"user_id" gorm:"index"`
	Title     string `json:"title" gorm:"type:varchar(191)"`
	Model     string `json:"model" gorm:"type:varchar(191)"`
	Status    string `json:"status" gorm:"type:varchar(32);index"`
	CreatedAt int64  `json:"created_at" gorm:"index"`
	UpdatedAt int64  `json:"updated_at" gorm:"index"`
}

type ChatMessage struct {
	ID              int64  `json:"-" gorm:"primary_key;AUTO_INCREMENT"`
	PublicID        string `json:"id" gorm:"type:varchar(64);uniqueIndex"`
	SessionPublicID string `json:"session_id" gorm:"type:varchar(64);index"`
	UserId          int    `json:"user_id" gorm:"index"`
	Role            string `json:"role" gorm:"type:varchar(32);index"`
	Status          string `json:"status" gorm:"type:varchar(32);index"`
	Model           string `json:"model" gorm:"type:varchar(191)"`
	Content         string `json:"content" gorm:"type:text"`
	ToolCallsJSON   string `json:"tool_calls_json" gorm:"type:text"`
	MetadataJSON    string `json:"metadata_json" gorm:"type:text"`
	CreatedAt       int64  `json:"created_at" gorm:"index"`
	UpdatedAt       int64  `json:"updated_at" gorm:"index"`
}

func GenerateChatSessionID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "chat_" + key
}

func GenerateChatMessageID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "msg_" + key
}

func normalizeChatSessionStatus(status string) string {
	status = strings.TrimSpace(status)
	switch status {
	case ChatSessionStatusArchived, ChatSessionStatusDeleted:
		return status
	default:
		return ChatSessionStatusActive
	}
}

func normalizeChatMessageStatus(status string) string {
	status = strings.TrimSpace(status)
	switch status {
	case ChatMessageStatusStreaming, ChatMessageStatusFailed, ChatMessageStatusAborted:
		return status
	default:
		return ChatMessageStatusCompleted
	}
}

func NormalizeChatMessageStatusForUpdate(status string) string {
	return normalizeChatMessageStatus(status)
}

func CreateChatSession(userId int, title string, modelName string) (*ChatSession, error) {
	now := common.GetTimestamp()
	session := &ChatSession{
		PublicID:  GenerateChatSessionID(),
		UserId:    userId,
		Title:     strings.TrimSpace(title),
		Model:     strings.TrimSpace(modelName),
		Status:    ChatSessionStatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if session.Title == "" {
		session.Title = DefaultChatSessionTitle
	}
	if err := DB.Create(session).Error; err != nil {
		return nil, err
	}
	return session, nil
}

func GetChatSessionByPublicID(userId int, publicID string) (*ChatSession, error) {
	var session ChatSession
	err := DB.Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ChatSessionStatusDeleted).
		First(&session).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

func ListChatSessions(userId int, startIdx int, num int) ([]*ChatSession, int64, error) {
	var sessions []*ChatSession
	var total int64
	query := DB.Model(&ChatSession{}).Where("user_id = ? AND status != ?", userId, ChatSessionStatusDeleted)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := query.Order("updated_at DESC, id DESC").Limit(num).Offset(startIdx).Find(&sessions).Error; err != nil {
		return nil, 0, err
	}
	return sessions, total, nil
}

func UpdateChatSession(userId int, publicID string, updates map[string]any) (*ChatSession, error) {
	if len(updates) == 0 {
		return GetChatSessionByPublicID(userId, publicID)
	}
	updates["updated_at"] = common.GetTimestamp()
	result := DB.Model(&ChatSession{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ChatSessionStatusDeleted).
		Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return GetChatSessionByPublicID(userId, publicID)
}

func DeleteChatSession(userId int, publicID string) error {
	result := DB.Model(&ChatSession{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ChatSessionStatusDeleted).
		Updates(map[string]any{
			"status":     ChatSessionStatusDeleted,
			"updated_at": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func CreateChatMessage(message *ChatMessage) (*ChatMessage, error) {
	if message == nil {
		return nil, errors.New("message is nil")
	}
	now := common.GetTimestamp()
	message.PublicID = strings.TrimSpace(message.PublicID)
	if message.PublicID == "" {
		message.PublicID = GenerateChatMessageID()
	} else {
		if existing, err := GetChatMessageByPublicID(message.UserId, message.PublicID); err == nil {
			if existing.SessionPublicID != message.SessionPublicID {
				return nil, errors.New("message public_id already exists in another session")
			}
			return UpdateChatMessage(message.UserId, message.PublicID, map[string]any{
				"role":            strings.TrimSpace(message.Role),
				"status":          normalizeChatMessageStatus(message.Status),
				"model":           strings.TrimSpace(message.Model),
				"content":         message.Content,
				"tool_calls_json": message.ToolCallsJSON,
				"metadata_json":   message.MetadataJSON,
			})
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	message.Status = normalizeChatMessageStatus(message.Status)
	message.Role = strings.TrimSpace(message.Role)
	message.Model = strings.TrimSpace(message.Model)
	message.CreatedAt = now
	message.UpdatedAt = now
	if err := DB.Create(message).Error; err != nil {
		return nil, err
	}
	_ = TouchChatSession(message.UserId, message.SessionPublicID)
	_ = fillPlaceholderChatSessionTitle(
		message.UserId,
		message.SessionPublicID,
		message.Role,
		message.Content,
	)
	return message, nil
}

func ListChatMessages(userId int, sessionPublicID string, startIdx int, num int) ([]*ChatMessage, int64, error) {
	var messages []*ChatMessage
	var total int64
	query := DB.Model(&ChatMessage{}).Where("user_id = ? AND session_public_id = ?", userId, sessionPublicID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := query.Order("created_at ASC, id ASC").Limit(num).Offset(startIdx).Find(&messages).Error; err != nil {
		return nil, 0, err
	}
	return messages, total, nil
}

// ListLatestChatMessages selects pages from newest to oldest, then restores
// chronological order inside each page for direct conversation rendering.
// This lets long sessions open on their latest messages without changing the
// legacy oldest-first pagination contract.
func ListLatestChatMessages(userId int, sessionPublicID string, startIdx int, num int) ([]*ChatMessage, int64, error) {
	var messages []*ChatMessage
	var total int64
	query := DB.Model(&ChatMessage{}).Where("user_id = ? AND session_public_id = ?", userId, sessionPublicID)
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := query.Order("created_at DESC, id DESC").Limit(num).Offset(startIdx).Find(&messages).Error; err != nil {
		return nil, 0, err
	}
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
	return messages, total, nil
}

func GetChatMessageByPublicID(userId int, publicID string) (*ChatMessage, error) {
	var message ChatMessage
	err := DB.Where("user_id = ? AND public_id = ?", userId, publicID).First(&message).Error
	if err != nil {
		return nil, err
	}
	return &message, nil
}

func UpdateChatMessage(userId int, publicID string, updates map[string]any) (*ChatMessage, error) {
	if len(updates) == 0 {
		return GetChatMessageByPublicID(userId, publicID)
	}
	existing, err := GetChatMessageByPublicID(userId, publicID)
	if err != nil {
		return nil, err
	}
	if !chatMessageUpdatesChanged(existing, updates) {
		_ = fillPlaceholderChatSessionTitle(
			existing.UserId,
			existing.SessionPublicID,
			existing.Role,
			existing.Content,
		)
		return existing, nil
	}
	updates["updated_at"] = common.GetTimestamp()
	result := DB.Model(&ChatMessage{}).Where("user_id = ? AND public_id = ?", userId, publicID).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	message, err := GetChatMessageByPublicID(userId, publicID)
	if err == nil {
		_ = TouchChatSession(message.UserId, message.SessionPublicID)
		_ = fillPlaceholderChatSessionTitle(
			message.UserId,
			message.SessionPublicID,
			message.Role,
			message.Content,
		)
	}
	return message, err
}

func chatMessageUpdatesChanged(message *ChatMessage, updates map[string]any) bool {
	for key, value := range updates {
		next, ok := value.(string)
		if !ok {
			return true
		}
		switch key {
		case "role":
			if message.Role != next {
				return true
			}
		case "status":
			if message.Status != next {
				return true
			}
		case "model":
			if message.Model != next {
				return true
			}
		case "content":
			if message.Content != next {
				return true
			}
		case "tool_calls_json":
			if message.ToolCallsJSON != next {
				return true
			}
		case "metadata_json":
			if message.MetadataJSON != next {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func DeleteChatMessage(userId int, publicID string) error {
	message, err := GetChatMessageByPublicID(userId, publicID)
	if err != nil {
		return err
	}
	if err := DB.Delete(&ChatMessage{}, message.ID).Error; err != nil {
		return err
	}
	_ = TouchChatSession(userId, message.SessionPublicID)
	return nil
}

func TouchChatSession(userId int, publicID string) error {
	if strings.TrimSpace(publicID) == "" {
		return nil
	}
	return DB.Model(&ChatSession{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, publicID, ChatSessionStatusDeleted).
		Update("updated_at", common.GetTimestamp()).Error
}

func chatSessionTitleFromUserMessage(role, content string) string {
	if strings.TrimSpace(role) != "user" {
		return ""
	}
	title := strings.TrimSpace(content)
	if title == "" {
		return ""
	}
	runes := []rune(title)
	if len(runes) > maxChatSessionTitleRunes {
		return string(runes[:maxChatSessionTitleRunes])
	}
	return title
}

// fillPlaceholderChatSessionTitle names a session from the first user text
// only while the stored title is still empty or the default placeholder.
// A manual rename is a different stored title, so the conditional update
// does not overwrite it. The predicate is portable across SQLite, MySQL,
// and PostgreSQL.
func fillPlaceholderChatSessionTitle(userId int, sessionPublicID, role, content string) error {
	title := chatSessionTitleFromUserMessage(role, content)
	if title == "" || strings.TrimSpace(sessionPublicID) == "" {
		return nil
	}
	return DB.Model(&ChatSession{}).
		Where("user_id = ? AND public_id = ? AND status != ?", userId, sessionPublicID, ChatSessionStatusDeleted).
		Where("title = ? OR title = ? OR title IS NULL", DefaultChatSessionTitle, "").
		Updates(map[string]any{
			"title":      title,
			"updated_at": common.GetTimestamp(),
		}).Error
}
