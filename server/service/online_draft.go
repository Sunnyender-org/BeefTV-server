package service

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
)

var ErrOnlineOwnedSessionNotFound = gorm.ErrRecordNotFound

type OnlineDraftView struct {
	ID              string `json:"id,omitempty"`
	SessionID       string `json:"session_id"`
	Version         int64  `json:"version"`
	Text            string `json:"text"`
	ClientUpdatedAt int64  `json:"client_updated_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

type OnlineDraftCopyView struct {
	CopyID          string `json:"copy_id"`
	SessionID       string `json:"session_id"`
	Status          string `json:"status"`
	Text            string `json:"text"`
	BaseVersion     int64  `json:"base_version"`
	ClientUpdatedAt int64  `json:"client_updated_at"`
	CreatedAt       int64  `json:"created_at"`
}

type PutOnlineDraftResult struct {
	Draft    OnlineDraftView
	Copy     *OnlineDraftCopyView
	Conflict bool
}

func GetOnlineDraft(userID int, sessionID string) (OnlineDraftView, error) {
	session, err := requireOwnedChatSession(userID, sessionID)
	if err != nil {
		return OnlineDraftView{}, err
	}
	draft, err := model.GetCurrentOnlineDraft(userID, session.PublicID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return onlineDraftViewFromModel(model.EmptyOnlineDraft(session.PublicID)), nil
	}
	if err != nil {
		return OnlineDraftView{}, err
	}
	return onlineDraftViewFromModel(draft), nil
}

func ListOnlineDraftCopies(userID int, sessionID string) ([]OnlineDraftCopyView, error) {
	session, err := requireOwnedChatSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	copies, err := model.ListOnlineDraftConflictCopies(userID, session.PublicID)
	if err != nil {
		return nil, err
	}
	views := make([]OnlineDraftCopyView, 0, len(copies))
	for _, copy := range copies {
		views = append(views, onlineDraftCopyViewFromModel(copy))
	}
	return views, nil
}

func PutOnlineDraft(userID int, sessionID string, expectedVersion int64, text string, clientUpdatedAt int64) (*PutOnlineDraftResult, error) {
	session, err := requireOwnedChatSession(userID, sessionID)
	if err != nil {
		return nil, err
	}
	put, err := model.PutCurrentOnlineDraft(userID, session.PublicID, expectedVersion, text, clientUpdatedAt)
	if err != nil {
		return nil, err
	}
	result := &PutOnlineDraftResult{
		Draft:    onlineDraftViewFromModel(put.Draft),
		Conflict: put.Conflict,
	}
	if put.Copy != nil {
		copyView := onlineDraftCopyViewFromModel(put.Copy)
		result.Copy = &copyView
	}
	return result, nil
}

func requireOwnedChatSession(userID int, sessionID string) (*model.ChatSession, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, ErrOnlineOwnedSessionNotFound
	}
	return model.GetChatSessionByPublicID(userID, sessionID)
}

func onlineDraftViewFromModel(draft *model.OnlineSessionDraft) OnlineDraftView {
	if draft == nil {
		return OnlineDraftView{}
	}
	return OnlineDraftView{
		ID:              strings.TrimSpace(draft.PublicID),
		SessionID:       draft.SessionPublicID,
		Version:         draft.Version,
		Text:            draft.Text,
		ClientUpdatedAt: draft.ClientUpdatedAt,
		UpdatedAt:       draft.UpdatedAt,
	}
}

func onlineDraftCopyViewFromModel(draft *model.OnlineSessionDraft) OnlineDraftCopyView {
	if draft == nil {
		return OnlineDraftCopyView{}
	}
	copyID := strings.TrimSpace(draft.CopyID)
	if copyID == "" {
		copyID = strings.TrimSpace(draft.PublicID)
	}
	return OnlineDraftCopyView{
		CopyID:          copyID,
		SessionID:       draft.SessionPublicID,
		Status:          draft.Status,
		Text:            draft.Text,
		BaseVersion:     draft.BaseVersion,
		ClientUpdatedAt: draft.ClientUpdatedAt,
		CreatedAt:       draft.CreatedAt,
	}
}
