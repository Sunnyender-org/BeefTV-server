package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLegacyHistoryImportRejectsUnownedAndRetriesWithoutDuplicate(t *testing.T) {
	setupOnlineDraftModelTestDB(t)

	owned, replayed, err := ImportOnlineLegacyHistoryItem(1, "local-1", "Old chat", "gpt-5.5", []LegacyHistoryMessageInput{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	})
	require.NoError(t, err)
	require.False(t, replayed)
	require.True(t, len(owned.PublicID) > 0)

	retry, replayed, err := ImportOnlineLegacyHistoryItem(1, "local-1", "Old chat again", "gpt-5.5", []LegacyHistoryMessageInput{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
		{Role: "user", Content: "extra"},
	})
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, owned.PublicID, retry.PublicID)

	messages, total, err := ListChatMessages(1, owned.PublicID, 0, 20)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, messages, 2)

	sessions, err := CountChatSessionsByUser(1)
	require.NoError(t, err)
	require.EqualValues(t, 1, sessions)
}

func TestLegacyHistoryOwnershipIsolation(t *testing.T) {
	setupOnlineDraftModelTestDB(t)
	first, _, err := ImportOnlineLegacyHistoryItem(1, "shared-source", "Mine", "gpt-5.5", []LegacyHistoryMessageInput{
		{Role: "user", Content: "owner"},
	})
	require.NoError(t, err)

	_, err = GetChatSessionByPublicID(2, first.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	second, replayed, err := ImportOnlineLegacyHistoryItem(2, "shared-source", "Other", "gpt-5.5", []LegacyHistoryMessageInput{
		{Role: "user", Content: "other"},
	})
	require.NoError(t, err)
	require.False(t, replayed)
	require.NotEqual(t, first.PublicID, second.PublicID)

	_, err = GetOnlineLegacyHistoryImport(2, "shared-source")
	require.NoError(t, err)
	ownerImport, err := GetOnlineLegacyHistoryImport(1, "shared-source")
	require.NoError(t, err)
	require.Equal(t, first.PublicID, ownerImport.SessionPublicID)
}
