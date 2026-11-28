package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestLegacyHistoryServiceRejectsUnownedAndDoesNotDuplicate(t *testing.T) {
	setupOnlineDraftServiceTestDB(t)
	userID := 9
	claimed := userID
	other := 8

	result := ImportOnlineLegacyHistory(userID, []LegacyHistoryItemInput{
		{SourceID: "no-owner", Title: "Ghost", Messages: []LegacyHistoryMessageInput{{Role: "user", Content: "x"}}},
		{SourceID: "wrong-owner", ClaimedUserID: &other, Title: "Wrong", Messages: []LegacyHistoryMessageInput{{Role: "user", Content: "y"}}},
		{SourceID: "mine", ClaimedUserID: &claimed, Title: "Mine", Model: "gpt-5.5", Messages: []LegacyHistoryMessageInput{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi"},
		}},
	})
	require.Len(t, result.Items, 3)
	require.Equal(t, LegacyHistoryItemRejected, result.Items[0].Status)
	require.Equal(t, LegacyHistoryOwnershipUnconfirmed, result.Items[0].Code)
	require.Equal(t, LegacyHistoryItemRejected, result.Items[1].Status)
	require.Equal(t, LegacyHistoryOwnershipUnconfirmed, result.Items[1].Code)
	require.Equal(t, LegacyHistoryItemImported, result.Items[2].Status)
	require.NotEmpty(t, result.Items[2].SessionID)

	sessionCount, err := model.CountChatSessionsByUser(userID)
	require.NoError(t, err)
	require.EqualValues(t, 1, sessionCount)

	retry := ImportOnlineLegacyHistory(userID, []LegacyHistoryItemInput{
		{SourceID: "mine", ClaimedUserID: &claimed, Title: "Mine", Messages: []LegacyHistoryMessageInput{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi"},
			{Role: "user", Content: "again"},
		}},
	})
	require.Equal(t, result.Items[2].SessionID, retry.Items[0].SessionID)
	require.Equal(t, LegacyHistoryItemImported, retry.Items[0].Status)

	messageCount, err := model.CountChatMessagesByUserAndSession(userID, retry.Items[0].SessionID)
	require.NoError(t, err)
	require.EqualValues(t, 2, messageCount)

	sessionCount, err = model.CountChatSessionsByUser(userID)
	require.NoError(t, err)
	require.EqualValues(t, 1, sessionCount)
}

func TestLegacyHistoryServiceOwnershipIsolation(t *testing.T) {
	setupOnlineDraftServiceTestDB(t)
	owner := 1
	stranger := 2
	result := ImportOnlineLegacyHistory(owner, []LegacyHistoryItemInput{
		{SourceID: "iso", ClaimedUserID: &owner, Title: "Owner chat", Messages: []LegacyHistoryMessageInput{{Role: "user", Content: "secret"}}},
	})
	require.Equal(t, LegacyHistoryItemImported, result.Items[0].Status)

	_, err := model.GetChatSessionByPublicID(stranger, result.Items[0].SessionID)
	require.Error(t, err)

	rejected := ImportOnlineLegacyHistory(stranger, []LegacyHistoryItemInput{
		{SourceID: "iso", ClaimedUserID: &owner, Title: "Owner chat", Messages: []LegacyHistoryMessageInput{{Role: "user", Content: "secret"}}},
	})
	require.Equal(t, LegacyHistoryOwnershipUnconfirmed, rejected.Items[0].Code)
	require.Empty(t, rejected.Items[0].SessionID)
}
