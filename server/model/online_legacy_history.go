package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

type OnlineLegacyHistoryImport struct {
	ID              int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	UserId          int    `json:"user_id" gorm:"not null;uniqueIndex:ux_oe_legacy_src,priority:1"`
	SourceID        string `json:"source_id" gorm:"type:varchar(191);not null;uniqueIndex:ux_oe_legacy_src,priority:2"`
	SessionPublicID string `json:"session_id" gorm:"type:varchar(64);not null;index"`
	CreatedAt       int64  `json:"created_at" gorm:"type:bigint;not null"`
}

func (OnlineLegacyHistoryImport) TableName() string {
	return "online_legacy_history_imports"
}

type LegacyHistoryMessageInput struct {
	Role    string
	Status  string
	Model   string
	Content string
}

func GetOnlineLegacyHistoryImport(userId int, sourceID string) (*OnlineLegacyHistoryImport, error) {
	return getOnlineLegacyHistoryImport(DB, userId, sourceID)
}

func ImportOnlineLegacyHistoryItem(userId int, sourceID string, title string, modelName string, messages []LegacyHistoryMessageInput) (*ChatSession, bool, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return nil, false, errors.New("source_id is required")
	}

	if existing, err := getOnlineLegacyHistoryImport(DB, userId, sourceID); err == nil {
		session, loadErr := getChatSessionByPublicIDForOwner(DB, userId, existing.SessionPublicID)
		if loadErr != nil {
			return nil, false, loadErr
		}
		return session, true, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	var session *ChatSession
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, err := getOnlineLegacyHistoryImport(tx, userId, sourceID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if existing != nil {
			loaded, loadErr := getChatSessionByPublicIDForOwner(tx, userId, existing.SessionPublicID)
			if loadErr != nil {
				return loadErr
			}
			session = loaded
			return nil
		}

		created, createErr := createImportedChatSession(tx, userId, title, modelName, messages)
		if createErr != nil {
			return createErr
		}
		record := &OnlineLegacyHistoryImport{
			UserId:          userId,
			SourceID:        sourceID,
			SessionPublicID: created.PublicID,
			CreatedAt:       common.GetTimestamp(),
		}
		if err := tx.Create(record).Error; err != nil {
			return err
		}
		session = created
		return nil
	})
	if err != nil {
		if isUniqueConstraintError(err) {
			existing, lookupErr := getOnlineLegacyHistoryImport(DB, userId, sourceID)
			if lookupErr != nil {
				return nil, false, err
			}
			loaded, loadErr := getChatSessionByPublicIDForOwner(DB, userId, existing.SessionPublicID)
			if loadErr != nil {
				return nil, false, loadErr
			}
			return loaded, true, nil
		}
		return nil, false, err
	}
	return session, false, nil
}

func getOnlineLegacyHistoryImport(db *gorm.DB, userId int, sourceID string) (*OnlineLegacyHistoryImport, error) {
	var record OnlineLegacyHistoryImport
	err := db.Where("user_id = ? AND source_id = ?", userId, strings.TrimSpace(sourceID)).First(&record).Error
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func getChatSessionByPublicIDForOwner(db *gorm.DB, userId int, publicID string) (*ChatSession, error) {
	var session ChatSession
	err := db.Where("user_id = ? AND public_id = ?", userId, publicID).First(&session).Error
	if err != nil {
		return nil, err
	}
	return &session, nil
}

func createImportedChatSession(tx *gorm.DB, userId int, title string, modelName string, messages []LegacyHistoryMessageInput) (*ChatSession, error) {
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
		session.Title = "新对话"
	}
	if err := tx.Create(session).Error; err != nil {
		return nil, err
	}

	for _, item := range messages {
		message := &ChatMessage{
			PublicID:        GenerateChatMessageID(),
			SessionPublicID: session.PublicID,
			UserId:          userId,
			Role:            normalizeImportedMessageRole(item.Role),
			Status:          normalizeChatMessageStatus(item.Status),
			Model:           strings.TrimSpace(item.Model),
			Content:         item.Content,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if message.Model == "" {
			message.Model = session.Model
		}
		if err := tx.Create(message).Error; err != nil {
			return nil, err
		}
	}
	return session, nil
}

func normalizeImportedMessageRole(role string) string {
	switch strings.TrimSpace(role) {
	case "system", "user", "assistant", "tool":
		return strings.TrimSpace(role)
	default:
		return "user"
	}
}

func CountChatSessionsByUser(userId int) (int64, error) {
	var total int64
	err := DB.Model(&ChatSession{}).Where("user_id = ?", userId).Count(&total).Error
	return total, err
}

func CountChatMessagesByUserAndSession(userId int, sessionPublicID string) (int64, error) {
	var total int64
	err := DB.Model(&ChatMessage{}).
		Where("user_id = ? AND session_public_id = ?", userId, strings.TrimSpace(sessionPublicID)).
		Count(&total).Error
	return total, err
}
