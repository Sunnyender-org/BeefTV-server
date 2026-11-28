package model

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupArtifactModelTestDB(t *testing.T, extraModels ...any) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := DB
	DB = db
	models := []any{&Artifact{}}
	models = append(models, extraModels...)
	require.NoError(t, db.AutoMigrate(models...))
	t.Cleanup(func() {
		DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestArtifactLifecycleIsUserScoped(t *testing.T) {
	setupArtifactModelTestDB(t)

	artifact, err := CreateArtifact(&Artifact{
		UserId:     1,
		Type:       ArtifactTypeImage,
		MimeType:   "image/png",
		Filename:   "demo.png",
		StorageKey: "1/art_demo/demo.png",
		SizeBytes:  4,
		Status:     ArtifactStatusReady,
	})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(artifact.PublicID, "art_"))

	_, err = GetArtifactByPublicID(2, artifact.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	artifacts, total, err := ListArtifacts(1, 0, 20, ArtifactTypeImage)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, artifacts, 1)

	updated, err := UpdateArtifact(1, artifact.PublicID, map[string]any{
		"status": ArtifactStatusFailed,
	})
	require.NoError(t, err)
	require.Equal(t, ArtifactStatusFailed, updated.Status)

	require.NoError(t, DeleteArtifact(1, artifact.PublicID))
	_, err = GetArtifactByPublicID(1, artifact.PublicID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestNormalizeArtifactTypeVideoIsNotDocument(t *testing.T) {
	require.Equal(t, ArtifactTypeVideo, NormalizeArtifactType("video"))
	require.Equal(t, ArtifactTypeDocument, NormalizeArtifactType("unknown-type"))

	setupArtifactModelTestDB(t)
	created, err := CreateArtifact(&Artifact{
		UserId:     3,
		Type:       ArtifactTypeVideo,
		MimeType:   "video/mp4",
		Filename:   "clip.mp4",
		StorageKey: "3/art_video/clip.mp4",
		SizeBytes:  8,
		Status:     ArtifactStatusReady,
	})
	require.NoError(t, err)
	require.Equal(t, ArtifactTypeVideo, created.Type)

	listed, total, err := ListArtifacts(3, 0, 20, "video")
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, listed, 1)
	require.Equal(t, created.PublicID, listed[0].PublicID)

	searched, searchTotal, err := ListArtifacts(3, 0, 20, "video", "clip")
	require.NoError(t, err)
	require.EqualValues(t, 1, searchTotal)
	require.Len(t, searched, 1)
}

func TestArtifactCleanupQueriesDeletedObjectsAndReferences(t *testing.T) {
	db := setupArtifactModelTestDB(t, &ChatMessage{})
	now := int64(2000000000)

	deleted, err := CreateArtifact(&Artifact{
		PublicID:   "art_deleted",
		UserId:     1,
		Type:       ArtifactTypeDocument,
		Filename:   "old.txt",
		StorageKey: "1/art_deleted/old.txt",
		SizeBytes:  10,
		Status:     ArtifactStatusDeleted,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&Artifact{}).Where("public_id = ?", deleted.PublicID).Update("updated_at", now-1000).Error)

	ready, err := CreateArtifact(&Artifact{
		PublicID:   "art_ready",
		UserId:     1,
		Type:       ArtifactTypeDocument,
		Filename:   "ready.txt",
		StorageKey: "1/art_ready/ready.txt",
		SizeBytes:  20,
		Status:     ArtifactStatusReady,
	})
	require.NoError(t, err)

	candidates, err := ListDeletedArtifactsBefore(now, 10)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, deleted.PublicID, candidates[0].PublicID)

	total, err := SumArtifactStorageBytes(1)
	require.NoError(t, err)
	require.EqualValues(t, 20, total)

	_, err = CreateArtifact(&Artifact{
		PublicID:    "art_external_ledger",
		UserId:      1,
		Type:        ArtifactTypeExternal,
		StorageKey:  "external:r2:bflabs-wb-canvas-assets/abc/asset_x",
		SizeBytes:   4096,
		Status:      ArtifactStatusReady,
		ExternalRef: "wb-canvas:asset_00000000000000000000000000000000",
	})
	require.NoError(t, err)
	total, err = SumArtifactStorageBytes(1)
	require.NoError(t, err)
	require.EqualValues(t, 20, total, "external ledger entries must not consume the storage cap")

	_, err = CreateArtifact(&Artifact{
		PublicID:  "art_uploading_reservation",
		UserId:    1,
		Type:      ArtifactTypeImage,
		Filename:  "pending.png",
		SizeBytes: 7,
		Status:    ArtifactStatusUploading,
	})
	require.NoError(t, err)
	used, reserved, err := ArtifactStorageUsage(1)
	require.NoError(t, err)
	require.EqualValues(t, 20, used)
	require.EqualValues(t, 7, reserved)
	total, err = SumArtifactStorageBytes(1)
	require.NoError(t, err)
	require.EqualValues(t, 27, total)

	_, err = CreateArtifact(&Artifact{
		PublicID:   "art_other_user",
		UserId:     2,
		Type:       ArtifactTypeImage,
		Filename:   "other.png",
		StorageKey: "2/art_other/other.png",
		SizeBytes:  99,
		Status:     ArtifactStatusReady,
	})
	require.NoError(t, err)
	otherUsed, otherReserved, err := ArtifactStorageUsage(2)
	require.NoError(t, err)
	require.EqualValues(t, 99, otherUsed)
	require.Zero(t, otherReserved)
	ownerUsed, ownerReserved, err := ArtifactStorageUsage(1)
	require.NoError(t, err)
	require.EqualValues(t, 20, ownerUsed)
	require.EqualValues(t, 7, ownerReserved)

	require.NoError(t, DeleteArtifact(1, ready.PublicID))
	used, reserved, err = ArtifactStorageUsage(1)
	require.NoError(t, err)
	require.Zero(t, used)
	require.EqualValues(t, 7, reserved)

	_, err = CreateChatMessage(&ChatMessage{
		PublicID:        "msg_artifact_ref",
		UserId:          1,
		SessionPublicID: "chat_demo",
		Role:            "assistant",
		Status:          ChatMessageStatusCompleted,
		MetadataJSON:    `{"artifact_ids":["` + ready.PublicID + `"],"artifacts":[{"id":"art_missing"}]}`,
	})
	require.NoError(t, err)
	referenced, err := ReferencedArtifactIDsByMessages(1, []string{ready.PublicID, deleted.PublicID})
	require.NoError(t, err)
	require.True(t, referenced[ready.PublicID])
	require.False(t, referenced[deleted.PublicID])
}

func TestArtifactVersionCleanupCandidatesKeepNewestAndReferenced(t *testing.T) {
	db := setupArtifactModelTestDB(t, &ChatMessage{})
	for i := 1; i <= 7; i++ {
		artifact, err := CreateArtifact(&Artifact{
			PublicID:       "art_version_" + string(rune('0'+i)),
			UserId:         1,
			ParentPublicID: "art_parent",
			Type:           ArtifactTypePPTX,
			Filename:       "deck.pptx",
			StorageKey:     "1/art_version/deck.pptx",
			SizeBytes:      10,
			Status:         ArtifactStatusReady,
		})
		require.NoError(t, err)
		require.NoError(t, db.Model(&Artifact{}).Where("public_id = ?", artifact.PublicID).Update("updated_at", int64(i)).Error)
	}
	_, err := CreateChatMessage(&ChatMessage{
		PublicID:        "msg_ref_old_version",
		UserId:          1,
		SessionPublicID: "chat_demo",
		Role:            "assistant",
		Status:          ChatMessageStatusCompleted,
		MetadataJSON:    `{"artifact_ids":["art_version_1"]}`,
	})
	require.NoError(t, err)

	refs, err := ListArtifactParentsWithVersions(10)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.Equal(t, "art_parent", refs[0].ParentPublicID)

	versions, err := ListArtifactVersionsByParent(1, "art_parent")
	require.NoError(t, err)
	require.Len(t, versions, 7)
	require.Equal(t, "art_version_7", versions[0].PublicID)
	require.Equal(t, "art_version_1", versions[6].PublicID)
}

func TestListTransientImageArtifactsBeforeAfterKeysetPagination(t *testing.T) {
	db := setupArtifactModelTestDB(t)
	cutoff := int64(1000)

	// Three rows share the exact same created_at so page 1 -> page 2 crosses the (created_at, id) tie-breaker boundary.
	rows := []*Artifact{
		{PublicID: "art_ti_1", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k1", Status: ArtifactStatusReady, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 500, UpdatedAt: 500},
		{PublicID: "art_ti_2", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k2", Status: ArtifactStatusReady, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 500, UpdatedAt: 500},
		{PublicID: "art_ti_3", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k3", Status: ArtifactStatusReady, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 500, UpdatedAt: 500},
		{PublicID: "art_ti_retry", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k4", Status: ArtifactStatusDeleted, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 1200, UpdatedAt: 1200},
		// Must be excluded: fresh ready transient image, workspace artifact, and already-cleared storage_key.
		{PublicID: "art_ti_fresh", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k5", Status: ArtifactStatusReady, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 1200, UpdatedAt: 1200},
		{PublicID: "art_workspace_old", UserId: 1, Type: ArtifactTypeImage, StorageKey: "k6", Status: ArtifactStatusReady, StorageLane: "", CreatedAt: 100, UpdatedAt: 100},
		{PublicID: "art_ti_cleared", UserId: 1, Type: ArtifactTypeImage, StorageKey: "", Status: ArtifactStatusDeleted, StorageLane: ArtifactStorageLaneTransientImage, CreatedAt: 100, UpdatedAt: 100},
	}
	for _, row := range rows {
		require.NoError(t, db.Create(row).Error)
	}

	page1, err := ListTransientImageArtifactsBeforeAfter(cutoff, 0, 0, 2)
	require.NoError(t, err)
	require.Len(t, page1, 2)
	require.Equal(t, []string{"art_ti_1", "art_ti_2"}, []string{page1[0].PublicID, page1[1].PublicID})

	page2, err := ListTransientImageArtifactsBeforeAfter(cutoff, page1[1].CreatedAt, page1[1].ID, 2)
	require.NoError(t, err)
	require.Len(t, page2, 2)
	require.Equal(t, []string{"art_ti_3", "art_ti_retry"}, []string{page2[0].PublicID, page2[1].PublicID})

	page3, err := ListTransientImageArtifactsBeforeAfter(cutoff, page2[1].CreatedAt, page2[1].ID, 2)
	require.NoError(t, err)
	require.Empty(t, page3)
}
