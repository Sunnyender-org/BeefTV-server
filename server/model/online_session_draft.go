package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	OnlineDraftStatusCurrent      = "current"
	OnlineDraftStatusConflictCopy = "conflict_copy"

	onlineDraftCurrentCopyID = ""
)

type OnlineSessionDraft struct {
	ID              int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	PublicID        string `json:"id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_draft_pub"`
	UserId          int    `json:"user_id" gorm:"not null;uniqueIndex:ux_oe_draft_cur,priority:1;index:idx_oe_draft_sess,priority:1"`
	SessionPublicID string `json:"session_id" gorm:"type:varchar(64);not null;uniqueIndex:ux_oe_draft_cur,priority:2;index:idx_oe_draft_sess,priority:2"`
	CopyID          string `json:"copy_id,omitempty" gorm:"type:varchar(64);not null;default:'';uniqueIndex:ux_oe_draft_cur,priority:3"`
	Status          string `json:"status" gorm:"type:varchar(32);not null;index"`
	Version         int64  `json:"version" gorm:"type:bigint;not null;default:0"`
	BaseVersion     int64  `json:"base_version,omitempty" gorm:"type:bigint;not null;default:0"`
	Text            string `json:"text" gorm:"type:text;not null"`
	ClientUpdatedAt int64  `json:"client_updated_at" gorm:"type:bigint;not null;default:0"`
	CreatedAt       int64  `json:"created_at" gorm:"type:bigint;not null"`
	UpdatedAt       int64  `json:"updated_at" gorm:"type:bigint;not null"`
}

func (OnlineSessionDraft) TableName() string {
	return "online_session_drafts"
}

func GenerateOnlineDraftID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "draft_" + key
}

func GenerateOnlineDraftCopyID() string {
	key, _ := common.GenerateRandomCharsKey(24)
	return "dcopy_" + key
}

func EmptyOnlineDraft(sessionPublicID string) *OnlineSessionDraft {
	return &OnlineSessionDraft{
		SessionPublicID: strings.TrimSpace(sessionPublicID),
		Status:          OnlineDraftStatusCurrent,
		Version:         0,
	}
}

func GetCurrentOnlineDraft(userId int, sessionPublicID string) (*OnlineSessionDraft, error) {
	var draft OnlineSessionDraft
	err := DB.Where(
		"user_id = ? AND session_public_id = ? AND copy_id = ?",
		userId,
		strings.TrimSpace(sessionPublicID),
		onlineDraftCurrentCopyID,
	).First(&draft).Error
	if err != nil {
		return nil, err
	}
	return &draft, nil
}

func ListOnlineDraftConflictCopies(userId int, sessionPublicID string) ([]*OnlineSessionDraft, error) {
	var copies []*OnlineSessionDraft
	err := DB.Where(
		"user_id = ? AND session_public_id = ? AND status = ?",
		userId,
		strings.TrimSpace(sessionPublicID),
		OnlineDraftStatusConflictCopy,
	).Order("created_at DESC, id DESC").Find(&copies).Error
	if err != nil {
		return nil, err
	}
	return copies, nil
}

type OnlineDraftPutResult struct {
	Draft    *OnlineSessionDraft
	Copy     *OnlineSessionDraft
	Conflict bool
}

func PutCurrentOnlineDraft(userId int, sessionPublicID string, expectedVersion int64, text string, clientUpdatedAt int64) (*OnlineDraftPutResult, error) {
	sessionPublicID = strings.TrimSpace(sessionPublicID)
	if sessionPublicID == "" {
		return nil, gorm.ErrRecordNotFound
	}

	var result *OnlineDraftPutResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		current, err := getCurrentOnlineDraftTx(tx, userId, sessionPublicID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		currentVersion := int64(0)
		if current != nil {
			currentVersion = current.Version
		}
		if currentVersion != expectedVersion {
			copyRow, copyErr := createOnlineDraftConflictCopy(tx, userId, sessionPublicID, expectedVersion, text, clientUpdatedAt)
			if copyErr != nil {
				return copyErr
			}
			if current == nil {
				current = EmptyOnlineDraft(sessionPublicID)
			}
			result = &OnlineDraftPutResult{Draft: current, Copy: copyRow, Conflict: true}
			return nil
		}

		now := common.GetTimestamp()
		if current == nil {
			created := &OnlineSessionDraft{
				PublicID:        GenerateOnlineDraftID(),
				UserId:          userId,
				SessionPublicID: sessionPublicID,
				CopyID:          onlineDraftCurrentCopyID,
				Status:          OnlineDraftStatusCurrent,
				Version:         1,
				Text:            text,
				ClientUpdatedAt: clientUpdatedAt,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if err := tx.Create(created).Error; err != nil {
				if !isUniqueConstraintError(err) {
					return err
				}
				copyRow, copyErr := createOnlineDraftConflictCopy(tx, userId, sessionPublicID, expectedVersion, text, clientUpdatedAt)
				if copyErr != nil {
					return copyErr
				}
				winner, loadErr := getCurrentOnlineDraftTx(tx, userId, sessionPublicID)
				if loadErr != nil {
					return loadErr
				}
				result = &OnlineDraftPutResult{Draft: winner, Copy: copyRow, Conflict: true}
				return nil
			}
			result = &OnlineDraftPutResult{Draft: created}
			return nil
		}

		update := tx.Model(&OnlineSessionDraft{}).
			Where("id = ? AND user_id = ? AND copy_id = ? AND version = ?", current.ID, userId, onlineDraftCurrentCopyID, expectedVersion).
			Updates(map[string]any{
				"text":              text,
				"client_updated_at": clientUpdatedAt,
				"version":           gorm.Expr("version + 1"),
				"updated_at":        now,
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			copyRow, copyErr := createOnlineDraftConflictCopy(tx, userId, sessionPublicID, expectedVersion, text, clientUpdatedAt)
			if copyErr != nil {
				return copyErr
			}
			winner, loadErr := getCurrentOnlineDraftTx(tx, userId, sessionPublicID)
			if loadErr != nil {
				if errors.Is(loadErr, gorm.ErrRecordNotFound) {
					winner = EmptyOnlineDraft(sessionPublicID)
				} else {
					return loadErr
				}
			}
			result = &OnlineDraftPutResult{Draft: winner, Copy: copyRow, Conflict: true}
			return nil
		}

		updated, err := getCurrentOnlineDraftTx(tx, userId, sessionPublicID)
		if err != nil {
			return err
		}
		result = &OnlineDraftPutResult{Draft: updated}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func getCurrentOnlineDraftTx(tx *gorm.DB, userId int, sessionPublicID string) (*OnlineSessionDraft, error) {
	var draft OnlineSessionDraft
	err := tx.Where(
		"user_id = ? AND session_public_id = ? AND copy_id = ?",
		userId,
		sessionPublicID,
		onlineDraftCurrentCopyID,
	).First(&draft).Error
	if err != nil {
		return nil, err
	}
	return &draft, nil
}

func createOnlineDraftConflictCopy(tx *gorm.DB, userId int, sessionPublicID string, baseVersion int64, text string, clientUpdatedAt int64) (*OnlineSessionDraft, error) {
	now := common.GetTimestamp()
	copyID := GenerateOnlineDraftCopyID()
	copyRow := &OnlineSessionDraft{
		PublicID:        copyID,
		UserId:          userId,
		SessionPublicID: sessionPublicID,
		CopyID:          copyID,
		Status:          OnlineDraftStatusConflictCopy,
		Version:         0,
		BaseVersion:     baseVersion,
		Text:            text,
		ClientUpdatedAt: clientUpdatedAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := tx.Create(copyRow).Error; err != nil {
		return nil, err
	}
	return copyRow, nil
}

func CountOnlineDraftsByUserAndSession(userId int, sessionPublicID string) (int64, error) {
	var total int64
	err := DB.Model(&OnlineSessionDraft{}).
		Where("user_id = ? AND session_public_id = ?", userId, strings.TrimSpace(sessionPublicID)).
		Count(&total).Error
	return total, err
}
