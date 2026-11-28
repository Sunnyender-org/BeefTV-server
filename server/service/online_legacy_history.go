package service

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
)

const (
	LegacyHistoryItemImported         = "imported"
	LegacyHistoryItemRejected         = "rejected"
	LegacyHistoryOwnershipUnconfirmed = "OWNERSHIP_UNCONFIRMED"
	LegacyHistorySourceIDRequired     = "SOURCE_ID_REQUIRED"
)

type LegacyHistoryMessageInput struct {
	Role    string
	Status  string
	Model   string
	Content string
}

type LegacyHistoryItemInput struct {
	SourceID      string
	ClaimedUserID *int
	Title         string
	Model         string
	Messages      []LegacyHistoryMessageInput
}

type LegacyHistoryItemResult struct {
	SourceID  string `json:"source_id"`
	Status    string `json:"status"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	SessionID string `json:"session_id,omitempty"`
}

type LegacyHistoryImportResult struct {
	Items []LegacyHistoryItemResult `json:"items"`
}

func ImportOnlineLegacyHistory(userID int, items []LegacyHistoryItemInput) LegacyHistoryImportResult {
	results := make([]LegacyHistoryItemResult, 0, len(items))
	for _, item := range items {
		results = append(results, importOnlineLegacyHistoryItem(userID, item))
	}
	return LegacyHistoryImportResult{Items: results}
}

func importOnlineLegacyHistoryItem(userID int, item LegacyHistoryItemInput) LegacyHistoryItemResult {
	sourceID := strings.TrimSpace(item.SourceID)
	if sourceID == "" {
		return LegacyHistoryItemResult{
			SourceID: item.SourceID,
			Status:   LegacyHistoryItemRejected,
			Code:     LegacyHistorySourceIDRequired,
			Message:  "缺少记录标识，未导入。",
		}
	}
	if item.ClaimedUserID == nil || *item.ClaimedUserID != userID {
		return LegacyHistoryItemResult{
			SourceID: sourceID,
			Status:   LegacyHistoryItemRejected,
			Code:     LegacyHistoryOwnershipUnconfirmed,
			Message:  "无法确认这条记录属于当前账号，未导入。",
		}
	}

	messages := make([]model.LegacyHistoryMessageInput, 0, len(item.Messages))
	for _, message := range item.Messages {
		messages = append(messages, model.LegacyHistoryMessageInput{
			Role:    message.Role,
			Status:  message.Status,
			Model:   message.Model,
			Content: message.Content,
		})
	}

	session, _, err := model.ImportOnlineLegacyHistoryItem(userID, sourceID, item.Title, item.Model, messages)
	if err != nil {
		return LegacyHistoryItemResult{
			SourceID: sourceID,
			Status:   LegacyHistoryItemRejected,
			Code:     "IMPORT_FAILED",
			Message:  "导入失败，请稍后重试。",
		}
	}
	return LegacyHistoryItemResult{
		SourceID:  sourceID,
		Status:    LegacyHistoryItemImported,
		SessionID: session.PublicID,
	}
}
