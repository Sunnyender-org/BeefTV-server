package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupArtifactLifecycleTest(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+strings.ReplaceAll(t.Name(), "/", "_")+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prevDB := model.DB
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ChatSession{}, &model.ChatMessage{}, &model.Artifact{}, &model.ImageSubmission{}))
	restoreStore := SetArtifactObjectStoreForTest(NewLocalObjectStore(t.TempDir()))
	prevLimit := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 1 << 30
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = prevLimit
		restoreStore()
		model.DB = prevDB
		sqlDB, err := db.DB()
		if err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestOnlineExperienceArtifactStorageUserLockAcceptsMySQLNoChangeRows(t *testing.T) {
	db := setupArtifactLifecycleTest(t)
	require.NoError(t, db.Create(&model.User{
		Id:       701,
		Username: "storage-lock-user",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		Quota:    100,
	}).Error)
	// MySQL without clientFoundRows reports zero changed rows for
	// `quota = quota` even though the row matched and was locked.
	require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:mysql_no_change_rows", func(tx *gorm.DB) {
		tx.RowsAffected = 0
	}))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return lockArtifactStorageUser(tx, 701)
	}))
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		return lockArtifactStorageUser(tx, 999_701)
	}), gorm.ErrRecordNotFound)
}

func putArtifactObjectForTest(t *testing.T, key string, body string) {
	t.Helper()
	_, err := GetArtifactObjectStore().Put(context.Background(), key, bytes.NewBufferString(body), "text/plain")
	require.NoError(t, err)
}

func TestCleanupArtifactLifecycleDeletesExpiredSoftDeletedObjects(t *testing.T) {
	db := setupArtifactLifecycleTest(t)
	now := time.Unix(2000000000, 0)
	putArtifactObjectForTest(t, "1/art_old/old.txt", "old")
	putArtifactObjectForTest(t, "1/art_recent/recent.txt", "recent")
	putArtifactObjectForTest(t, "external:r2:workbuddy-prod:bucket/key", "must-stay")

	oldArtifact, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_old",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "old.txt",
		StorageKey: "1/art_old/old.txt",
		SizeBytes:  3,
		Status:     model.ArtifactStatusDeleted,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", oldArtifact.PublicID).Update("updated_at", now.Add(-31*24*time.Hour).Unix()).Error)

	recentArtifact, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_recent",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "recent.txt",
		StorageKey: "1/art_recent/recent.txt",
		SizeBytes:  6,
		Status:     model.ArtifactStatusDeleted,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", recentArtifact.PublicID).Update("updated_at", now.Add(-10*24*time.Hour).Unix()).Error)

	externalArtifact, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_external_old",
		UserId:     1,
		Type:       model.ArtifactTypeExternal,
		StorageKey: "external:r2:workbuddy-prod:bucket/key",
		SizeBytes:  9,
		Status:     model.ArtifactStatusDeleted,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", externalArtifact.PublicID).Update("updated_at", now.Add(-31*24*time.Hour).Unix()).Error)

	result, err := CleanupArtifactLifecycle(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, 2, result.DeletedObjects)

	var oldReloaded model.Artifact
	require.NoError(t, db.Where("public_id = ?", oldArtifact.PublicID).First(&oldReloaded).Error)
	require.Empty(t, oldReloaded.StorageKey)
	require.Zero(t, oldReloaded.SizeBytes)
	_, _, err = GetArtifactObjectStore().Get(context.Background(), "1/art_old/old.txt")
	require.Error(t, err)

	var recentReloaded model.Artifact
	require.NoError(t, db.Where("public_id = ?", recentArtifact.PublicID).First(&recentReloaded).Error)
	require.NotEmpty(t, recentReloaded.StorageKey)

	var externalReloaded model.Artifact
	require.NoError(t, db.Where("public_id = ?", externalArtifact.PublicID).First(&externalReloaded).Error)
	require.Empty(t, externalReloaded.StorageKey)
	_, _, err = GetArtifactObjectStore().Get(context.Background(), "external:r2:workbuddy-prod:bucket/key")
	require.NoError(t, err, "external cleanup must not resolve the locator against BeefAPI storage")
}

func TestCleanupArtifactLifecycleKeepsNewestVersionsAndReferencedOldVersions(t *testing.T) {
	db := setupArtifactLifecycleTest(t)
	for i := 1; i <= 7; i++ {
		publicID := "art_version_" + string(rune('0'+i))
		artifact, err := model.CreateArtifact(&model.Artifact{
			PublicID:       publicID,
			UserId:         1,
			ParentPublicID: "art_parent",
			Type:           model.ArtifactTypePPTX,
			Filename:       "deck.pptx",
			StorageKey:     "1/" + publicID + "/deck.pptx",
			SizeBytes:      10,
			Status:         model.ArtifactStatusReady,
		})
		require.NoError(t, err)
		require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", artifact.PublicID).Update("updated_at", int64(i)).Error)
	}
	_, err := model.CreateChatMessage(&model.ChatMessage{
		PublicID:        "msg_keep_old_version",
		UserId:          1,
		SessionPublicID: "chat_demo",
		Role:            "assistant",
		Status:          model.ChatMessageStatusCompleted,
		MetadataJSON:    `{"artifact_ids":["art_version_1"]}`,
	})
	require.NoError(t, err)

	result, err := CleanupArtifactLifecycle(context.Background(), time.Now())
	require.NoError(t, err)
	require.Equal(t, 1, result.SoftDeletedVersions)
	require.Equal(t, 1, result.SkippedReferenced)

	var keptReferenced model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_version_1").First(&keptReferenced).Error)
	require.Equal(t, model.ArtifactStatusReady, keptReferenced.Status)

	var deletedOld model.Artifact
	require.NoError(t, db.Where("public_id = ?", "art_version_2").First(&deletedOld).Error)
	require.Equal(t, model.ArtifactStatusDeleted, deletedOld.Status)

	total, err := model.SumArtifactStorageBytes(1)
	require.NoError(t, err)
	require.EqualValues(t, 60, total)

	var newestCount int64
	require.NoError(t, db.Model(&model.Artifact{}).
		Where("parent_public_id = ? AND status = ?", "art_parent", model.ArtifactStatusReady).
		Count(&newestCount).Error)
	require.EqualValues(t, 6, newestCount)
}

func TestOnlineExperienceCleanupArtifactLifecycleNeverDeletesUploadingTaskPlaceholder(t *testing.T) {
	db := setupArtifactLifecycleTest(t)
	for i := 1; i <= 7; i++ {
		publicID := fmt.Sprintf("art_ready_%d", i)
		artifact, err := model.CreateArtifact(&model.Artifact{
			PublicID:       publicID,
			UserId:         1,
			ParentPublicID: "art_source",
			Type:           model.ArtifactTypeImage,
			Filename:       "image.png",
			StorageKey:     "1/" + publicID + "/image.png",
			SizeBytes:      10,
			Status:         model.ArtifactStatusReady,
		})
		require.NoError(t, err)
		require.NoError(t, db.Model(&model.Artifact{}).Where("id = ?", artifact.ID).Update("updated_at", int64(100+i)).Error)
	}
	uploading, err := model.CreateArtifact(&model.Artifact{
		PublicID:       "art_active_placeholder",
		UserId:         1,
		TaskID:         "task_active_placeholder",
		ParentPublicID: "art_source",
		Type:           model.ArtifactTypeImage,
		Filename:       "result.png",
		StorageKey:     "1/art_active_placeholder/result.png",
		Status:         model.ArtifactStatusUploading,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.Artifact{}).Where("id = ?", uploading.ID).Update("updated_at", int64(1)).Error)

	result, err := CleanupArtifactLifecycle(context.Background(), time.Now())
	require.NoError(t, err)
	require.Equal(t, 2, result.SoftDeletedVersions)

	var reloaded model.Artifact
	require.NoError(t, db.Where("public_id = ?", uploading.PublicID).First(&reloaded).Error)
	require.Equal(t, model.ArtifactStatusUploading, reloaded.Status)
	require.Equal(t, uploading.StorageKey, reloaded.StorageKey)
}

func TestCreateArtifactWithStorageLimitHonorsConfiguredLimit(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 12
	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_existing",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "existing.txt",
		StorageKey: "1/art_existing/existing.txt",
		SizeBytes:  10,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	_, err = CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_fits",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "fits.txt",
		StorageKey: "1/art_fits/fits.txt",
		SizeBytes:  2,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)

	_, err = CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_over",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "over.txt",
		StorageKey: "1/art_over/over.txt",
		SizeBytes:  1,
		Status:     model.ArtifactStatusReady,
	})
	require.True(t, errors.Is(err, ErrArtifactStorageCapExceeded))
}

func TestCreateArtifactWithStorageLimitSerializesSQLiteCapChecks(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	prevSQLite := common.UsingSQLite
	common.UsingSQLite = true
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 10
	t.Cleanup(func() {
		common.UsingSQLite = prevSQLite
	})

	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	capExceeded := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := CreateArtifactWithStorageLimit(&model.Artifact{
				PublicID:   "art_concurrent_" + string(rune('0'+i)),
				UserId:     1,
				Type:       model.ArtifactTypeText,
				Filename:   "demo.txt",
				StorageKey: "1/art_concurrent/demo.txt",
				SizeBytes:  10,
				Status:     model.ArtifactStatusReady,
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				created++
				return
			}
			if errors.Is(err, ErrArtifactStorageCapExceeded) {
				capExceeded++
			}
		}(i)
	}
	wg.Wait()

	require.Equal(t, 1, created)
	require.Equal(t, 7, capExceeded)
	total, err := model.SumArtifactStorageBytes(1)
	require.NoError(t, err)
	require.EqualValues(t, 10, total)
}

func TestArtifactStorageLimitBytesCapsLegacyAndUnlimitedSettings(t *testing.T) {
	prev := operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes
	t.Cleanup(func() {
		operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = prev
	})
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = operation_setting.LegacyDefaultArtifactStorageLimitBytes
	require.Equal(t, operation_setting.DefaultArtifactStorageLimitBytes, ArtifactStorageLimitBytes())
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 0
	require.Equal(t, operation_setting.DefaultArtifactStorageLimitBytes, ArtifactStorageLimitBytes())
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 50_000_000
	require.EqualValues(t, 50_000_000, ArtifactStorageLimitBytes())
}

func TestOnlineArtifactStorageReservationHonorsCapAndReleasesOnDelete(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 12

	first, err := CreateGeneratedArtifactReservation(&model.Artifact{
		PublicID: "art_reserved_one",
		UserId:   1,
		Type:     model.ArtifactTypeImage,
		Filename: "one.png",
		Status:   model.ArtifactStatusUploading,
	}, 10)
	require.NoError(t, err)
	require.EqualValues(t, 10, first.SizeBytes)

	second, err := CreateGeneratedArtifactReservation(&model.Artifact{
		PublicID: "art_reserved_two",
		UserId:   1,
		Type:     model.ArtifactTypeImage,
		Filename: "two.png",
		Status:   model.ArtifactStatusUploading,
	}, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, second.SizeBytes)

	_, err = CreateGeneratedArtifactReservation(&model.Artifact{
		PublicID: "art_reserved_three",
		UserId:   1,
		Type:     model.ArtifactTypeImage,
		Filename: "three.png",
		Status:   model.ArtifactStatusUploading,
	}, 10)
	require.ErrorIs(t, err, ErrArtifactStorageCapExceeded)

	usage, err := GetOnlineArtifactStorageUsage(1)
	require.NoError(t, err)
	require.EqualValues(t, 12, usage.LimitBytes)
	require.Zero(t, usage.UsedBytes)
	require.EqualValues(t, 12, usage.ReservedBytes)
	require.Zero(t, usage.AvailableBytes)

	require.NoError(t, model.DeleteArtifact(1, first.PublicID))
	usage, err = GetOnlineArtifactStorageUsage(1)
	require.NoError(t, err)
	require.Zero(t, usage.UsedBytes)
	require.EqualValues(t, 2, usage.ReservedBytes)
	require.EqualValues(t, 10, usage.AvailableBytes)
}

func TestOnlineArtifactStorageFinalizeKeepsOvershootAndBlocksLaterWork(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", AffCode: "stor1", Quota: 100000}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 2, Username: "other", AffCode: "stor2", Quota: 100000}).Error)
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 10

	placeholder, err := CreateGeneratedArtifactReservation(&model.Artifact{
		PublicID: "art_overshoot",
		UserId:   1,
		Type:     model.ArtifactTypeImage,
		Filename: "result.png",
		Status:   model.ArtifactStatusUploading,
	}, 10)
	require.NoError(t, err)
	require.EqualValues(t, 10, placeholder.SizeBytes)

	updated, err := model.UpdateArtifact(1, placeholder.PublicID, map[string]any{
		"status":      model.ArtifactStatusReady,
		"storage_key": "1/art_overshoot/result.png",
		"size_bytes":  int64(25),
	})
	require.NoError(t, err)
	require.Equal(t, model.ArtifactStatusReady, updated.Status)
	require.EqualValues(t, 25, updated.SizeBytes)

	usage, err := GetOnlineArtifactStorageUsage(1)
	require.NoError(t, err)
	require.EqualValues(t, 25, usage.UsedBytes)
	require.Zero(t, usage.ReservedBytes)
	require.Zero(t, usage.AvailableBytes)

	_, err = CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_after_overshoot",
		UserId:     1,
		Type:       model.ArtifactTypeText,
		Filename:   "notes.txt",
		StorageKey: "1/art_after_overshoot/notes.txt",
		SizeBytes:  1,
		Status:     model.ArtifactStatusReady,
	})
	require.ErrorIs(t, err, ErrArtifactStorageCapExceeded)

	other, err := CreateArtifactWithStorageLimit(&model.Artifact{
		PublicID:   "art_other_user",
		UserId:     2,
		Type:       model.ArtifactTypeText,
		Filename:   "notes.txt",
		StorageKey: "2/art_other_user/notes.txt",
		SizeBytes:  4,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	require.EqualValues(t, 4, other.SizeBytes)
}

func TestOnlineArtifactStorageConcurrentGeneratedReservationsHonorCap(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	prevSQLite := common.UsingSQLite
	common.UsingSQLite = true
	operation_setting.GetQuotaSetting().ArtifactStorageLimitBytes = 10
	t.Cleanup(func() {
		common.UsingSQLite = prevSQLite
	})

	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	capExceeded := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := CreateGeneratedArtifactReservation(&model.Artifact{
				PublicID: "art_reserve_concurrent_" + string(rune('a'+i)),
				UserId:   1,
				Type:     model.ArtifactTypeImage,
				Filename: "pending.png",
				Status:   model.ArtifactStatusUploading,
			}, 10)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				created++
				return
			}
			if errors.Is(err, ErrArtifactStorageCapExceeded) {
				capExceeded++
			}
		}(i)
	}
	wg.Wait()

	require.Equal(t, 1, created)
	require.Equal(t, 7, capExceeded)
	used, reserved, err := model.ArtifactStorageUsage(1)
	require.NoError(t, err)
	require.Zero(t, used)
	require.EqualValues(t, 10, reserved)
}

func TestOnlineArtifactStorageIgnoresExternalAndFailedRows(t *testing.T) {
	setupArtifactLifecycleTest(t)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "demo", Quota: 100000}).Error)
	_, err := model.CreateArtifact(&model.Artifact{
		PublicID:   "art_ready",
		UserId:     1,
		Type:       model.ArtifactTypeImage,
		Filename:   "ready.png",
		StorageKey: "1/art_ready/ready.png",
		SizeBytes:  4,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	_, err = model.CreateArtifact(&model.Artifact{
		PublicID:   "art_external",
		UserId:     1,
		Type:       model.ArtifactTypeExternal,
		Filename:   "wb.bin",
		StorageKey: "external:r2:wb/key",
		SizeBytes:  4096,
		Status:     model.ArtifactStatusReady,
	})
	require.NoError(t, err)
	_, err = model.CreateArtifact(&model.Artifact{
		PublicID:  "art_failed",
		UserId:    1,
		Type:      model.ArtifactTypeImage,
		Filename:  "failed.png",
		SizeBytes: 50,
		Status:    model.ArtifactStatusFailed,
	})
	require.NoError(t, err)
	usage, err := GetOnlineArtifactStorageUsage(1)
	require.NoError(t, err)
	require.EqualValues(t, 4, usage.UsedBytes)
	require.Zero(t, usage.ReservedBytes)
}
