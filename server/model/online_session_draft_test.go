package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOnlineDraftModelTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	common.UsingSQLite = true
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := DB
	DB = db
	require.NoError(t, db.AutoMigrate(&ChatSession{}, &ChatMessage{}, &OnlineSessionDraft{}, &OnlineLegacyHistoryImport{}))
	t.Cleanup(func() {
		DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineDraftPutKeepsOriginalAndCreatesConflictCopy(t *testing.T) {
	setupOnlineDraftModelTestDB(t)
	session, err := CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	first, err := PutCurrentOnlineDraft(1, session.PublicID, 0, "hello", 100)
	require.NoError(t, err)
	require.False(t, first.Conflict)
	require.Equal(t, int64(1), first.Draft.Version)
	require.Equal(t, "hello", first.Draft.Text)

	stale, err := PutCurrentOnlineDraft(1, session.PublicID, 0, "stale device", 200)
	require.NoError(t, err)
	require.True(t, stale.Conflict)
	require.Equal(t, "hello", stale.Draft.Text)
	require.Equal(t, int64(1), stale.Draft.Version)
	require.NotNil(t, stale.Copy)
	require.Equal(t, OnlineDraftStatusConflictCopy, stale.Copy.Status)
	require.Equal(t, "stale device", stale.Copy.Text)
	require.Equal(t, stale.Copy.PublicID, stale.Copy.CopyID)

	current, err := GetCurrentOnlineDraft(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "hello", current.Text)
	require.Equal(t, int64(1), current.Version)

	copies, err := ListOnlineDraftConflictCopies(1, session.PublicID)
	require.NoError(t, err)
	require.Len(t, copies, 1)
	require.Equal(t, "stale device", copies[0].Text)

	second, err := PutCurrentOnlineDraft(1, session.PublicID, 1, "hello v2", 300)
	require.NoError(t, err)
	require.False(t, second.Conflict)
	require.Equal(t, int64(2), second.Draft.Version)
	require.Equal(t, "hello v2", second.Draft.Text)
}

func TestOnlineDraftOwnershipIsolation(t *testing.T) {
	setupOnlineDraftModelTestDB(t)
	session, err := CreateChatSession(1, "Owner", "gpt-5.5")
	require.NoError(t, err)
	_, err = PutCurrentOnlineDraft(1, session.PublicID, 0, "private", 1)
	require.NoError(t, err)

	_, err = GetCurrentOnlineDraft(2, session.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	put, err := PutCurrentOnlineDraft(2, session.PublicID, 0, "intruder", 2)
	require.NoError(t, err)
	require.False(t, put.Conflict)
	require.Equal(t, "intruder", put.Draft.Text)

	owner, err := GetCurrentOnlineDraft(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "private", owner.Text)

	ownerCopies, err := ListOnlineDraftConflictCopies(1, session.PublicID)
	require.NoError(t, err)
	require.Empty(t, ownerCopies)
}
