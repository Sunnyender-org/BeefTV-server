package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOnlineDraftServiceTestDB(t *testing.T) {
	t.Helper()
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
}

func TestOnlineDraftServiceHappyPutAndForeignSession(t *testing.T) {
	setupOnlineDraftServiceTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)

	empty, err := GetOnlineDraft(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, int64(0), empty.Version)
	require.Equal(t, "", empty.Text)

	put, err := PutOnlineDraft(1, session.PublicID, 0, "saved", 11)
	require.NoError(t, err)
	require.False(t, put.Conflict)
	require.Equal(t, int64(1), put.Draft.Version)
	require.Equal(t, "saved", put.Draft.Text)

	_, err = GetOnlineDraft(2, session.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = PutOnlineDraft(2, session.PublicID, 0, "nope", 12)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = ListOnlineDraftCopies(2, session.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	current, err := GetOnlineDraft(1, session.PublicID)
	require.NoError(t, err)
	require.Equal(t, "saved", current.Text)
}

func TestOnlineDraftServiceConflictKeepsOriginal(t *testing.T) {
	setupOnlineDraftServiceTestDB(t)
	session, err := model.CreateChatSession(1, "Demo", "gpt-5.5")
	require.NoError(t, err)
	_, err = PutOnlineDraft(1, session.PublicID, 0, "canonical", 1)
	require.NoError(t, err)

	conflict, err := PutOnlineDraft(1, session.PublicID, 0, "lost write", 2)
	require.NoError(t, err)
	require.True(t, conflict.Conflict)
	require.NotNil(t, conflict.Copy)
	require.Equal(t, "lost write", conflict.Copy.Text)
	require.Equal(t, "canonical", conflict.Draft.Text)

	copies, err := ListOnlineDraftCopies(1, session.PublicID)
	require.NoError(t, err)
	require.Len(t, copies, 1)
	require.Equal(t, conflict.Copy.CopyID, copies[0].CopyID)
}
