package model

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOnlineExperiencePresentationIdempotencyEnforcesOwnerScopedKeyAndUniqueTask(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&PresentationJobIdempotency{}))
	t.Cleanup(func() {
		sqlDB, dbErr := db.DB()
		if dbErr == nil {
			_ = sqlDB.Close()
		}
	})

	base := PresentationJobIdempotency{
		UserId:             1,
		IdempotencyKeyHash: strings.Repeat("a", 64),
		RequestHash:        strings.Repeat("b", 64),
		TaskID:             "task_presentation_one",
		ArtifactPublicID:   "art_presentation_one",
		DispatchState:      PresentationJobDispatchPending,
	}
	require.NoError(t, db.Create(&base).Error)

	sameOwnerKey := base
	sameOwnerKey.ID = 0
	sameOwnerKey.TaskID = "task_presentation_two"
	sameOwnerKey.ArtifactPublicID = "art_presentation_two"
	require.Error(t, db.Create(&sameOwnerKey).Error)

	otherOwner := base
	otherOwner.ID = 0
	otherOwner.UserId = 2
	otherOwner.TaskID = "task_presentation_three"
	otherOwner.ArtifactPublicID = "art_presentation_three"
	require.NoError(t, db.Create(&otherOwner).Error)

	duplicateTask := base
	duplicateTask.ID = 0
	duplicateTask.UserId = 3
	duplicateTask.IdempotencyKeyHash = strings.Repeat("c", 64)
	duplicateTask.ArtifactPublicID = "art_presentation_four"
	require.Error(t, db.Create(&duplicateTask).Error)

	duplicateArtifact := base
	duplicateArtifact.ID = 0
	duplicateArtifact.UserId = 4
	duplicateArtifact.IdempotencyKeyHash = strings.Repeat("d", 64)
	duplicateArtifact.TaskID = "task_presentation_four"
	require.Error(t, db.Create(&duplicateArtifact).Error)
}
