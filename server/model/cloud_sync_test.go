package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCloudSyncMigrationAndIndexes(t *testing.T) {
	db := setupOnlineExperienceModelTestDB(t, &User{})
	counts := map[string]int{}
	var featureModels []any
	for _, migration := range primaryMigrationModels() {
		counts[migration.Name]++
		switch migration.Name {
		case "CloudSyncBlob", "CloudSyncCanvas", "CloudSyncCanvasRevision", "CloudSyncDownloadUsage", "CloudSyncUserOverride", "CloudSyncUserPreferences", "CloudSyncCanvasSession":
			featureModels = append(featureModels, migration.Model)
		}
	}
	for _, name := range []string{"CloudSyncBlob", "CloudSyncCanvas", "CloudSyncCanvasRevision", "CloudSyncDownloadUsage", "CloudSyncUserOverride", "CloudSyncUserPreferences", "CloudSyncCanvasSession"} {
		require.Equal(t, 1, counts[name], "shared migration registry lost or duplicated "+name)
	}
	require.Len(t, featureModels, 7)

	require.NoError(t, db.AutoMigrate(featureModels...))
	require.NoError(t, EnsureCloudSyncSpaceIndexesWithDB(db))
	require.NoError(t, db.AutoMigrate(featureModels...))

	require.True(t, db.Migrator().HasTable(&CloudSyncBlob{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncCanvas{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncCanvasRevision{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncDownloadUsage{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncUserOverride{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncUserPreferences{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncCanvasSession{}))
	require.True(t, db.Migrator().HasColumn(&CloudSyncCanvas{}, "team_id"))
	require.True(t, db.Migrator().HasColumn(&CloudSyncCanvas{}, "folder_id"))
	require.True(t, db.Migrator().HasColumn(&CloudSyncCanvas{}, "folder_name"))
	require.True(t, db.Migrator().HasColumn(&CloudSyncBlob{}, "team_id"))
	require.True(t, db.Migrator().HasColumn(&CloudSyncBlob{}, "uploader_user_id"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncBlob{}, "idx_cloud_sync_blobs_space_sha"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncBlob{}, "idx_cloud_sync_blobs_space_status"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncBlob{}, "idx_cloud_sync_blobs_team_uploader"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_space_canvas"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_space_updated"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvasRevision{}, "idx_cloud_sync_revs_space_unique"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncDownloadUsage{}, "idx_cloud_sync_dl_scope_month"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_owner_unique"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_lookup"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvasSession{}, "idx_cloud_sync_sessions_team_canvas"))

	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	require.NoError(t, db.Create(&CloudSyncBlob{
		TeamID:         0,
		UserID:         1,
		UploaderUserID: 1,
		SHA256:         sha,
		ObjectKey:      "sync/blobs/v1/u1/aa/" + sha,
		SizeBytes:      128,
		MimeType:       "image/png",
		Status:         CloudSyncBlobStatusPending,
		CreatedAt:      1000,
	}).Error)
	// Same space + sha must fail unique index; different personal user or team space with same sha must succeed.
	require.Error(t, db.Create(&CloudSyncBlob{
		TeamID:         0,
		UserID:         1,
		UploaderUserID: 1,
		SHA256:         sha,
		ObjectKey:      "sync/blobs/v1/u1/aa/" + sha,
		SizeBytes:      128,
		MimeType:       "image/png",
		Status:         CloudSyncBlobStatusPending,
		CreatedAt:      1001,
	}).Error)
	require.NoError(t, db.Create(&CloudSyncBlob{
		TeamID:         0,
		UserID:         2,
		UploaderUserID: 2,
		SHA256:         sha,
		ObjectKey:      "sync/blobs/v1/u2/aa/" + sha,
		SizeBytes:      128,
		MimeType:       "image/png",
		Status:         CloudSyncBlobStatusPending,
		CreatedAt:      1002,
	}).Error)
	require.NoError(t, db.Create(&CloudSyncBlob{
		TeamID:         5,
		UserID:         0,
		UploaderUserID: 1,
		SHA256:         sha,
		ObjectKey:      "sync/blobs/v1/t5/aa/" + sha,
		SizeBytes:      128,
		MimeType:       "image/png",
		Status:         CloudSyncBlobStatusPending,
		CreatedAt:      1003,
	}).Error)

	t.Run("AutoMigrateLegacyTableUpgradesIndexesAndAllowsTeamSpaceCoexistence", func(t *testing.T) {
		legacyDB := setupOnlineExperienceModelTestDB(t)
		require.NoError(t, legacyDB.AutoMigrate(&legacyCloudSyncCanvasV294{}))
		require.False(t, legacyDB.Migrator().HasColumn(&CloudSyncCanvas{}, "folder_id"))
		require.False(t, legacyDB.Migrator().HasColumn(&CloudSyncCanvas{}, "team_id"))
		require.True(t, legacyDB.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_canvas"))

		require.NoError(t, legacyDB.Create(&legacyCloudSyncCanvasV294{
			UserID:               1,
			CanvasID:             "legacy_canvas_1",
			Title:                "Legacy Canvas",
			CloudRevision:        3,
			ContentHash:          "deadbeef",
			PayloadJSON:          `{"nodes":[]}`,
			DrawingsJSON:         `[]`,
			ResourceManifestJSON: `[]`,
			ResourceCount:        0,
			LastEditorUserID:     1,
			LastEditorName:       "Alice",
			LastDeviceName:       "MacBook",
			Deleted:              false,
			CreatedAt:            1700000000,
			UpdatedAt:            1700000100,
		}).Error)

		require.NoError(t, legacyDB.AutoMigrate(&CloudSyncCanvas{}))
		require.NoError(t, EnsureCloudSyncSpaceIndexesWithDB(legacyDB))
		require.True(t, legacyDB.Migrator().HasColumn(&CloudSyncCanvas{}, "team_id"))
		require.True(t, legacyDB.Migrator().HasColumn(&CloudSyncCanvas{}, "folder_id"))
		require.True(t, legacyDB.Migrator().HasColumn(&CloudSyncCanvas{}, "folder_name"))
		require.False(t, legacyDB.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_canvas"))
		require.True(t, legacyDB.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_space_canvas"))

		var migrated CloudSyncCanvas
		require.NoError(t, legacyDB.Where("team_id = 0 AND user_id = ? AND canvas_id = ?", 1, "legacy_canvas_1").First(&migrated).Error)
		require.Equal(t, "Legacy Canvas", migrated.Title)
		require.Equal(t, int64(3), migrated.CloudRevision)
		require.Equal(t, 0, migrated.TeamID)

		// Same canvas_id in a Studio team space must coexist cleanly with personal canvas.
		require.NoError(t, legacyDB.Create(&CloudSyncCanvas{
			TeamID:               9,
			UserID:               0,
			CanvasID:             "legacy_canvas_1",
			Title:                "Team Shared Copy",
			CloudRevision:        1,
			ContentHash:          "cafebabe",
			PayloadJSON:          `{"nodes":[]}`,
			DrawingsJSON:         `[]`,
			ResourceManifestJSON: `[]`,
			LastEditorUserID:     1,
			LastEditorName:       "Alice",
			CreatedAt:            1700000200,
			UpdatedAt:            1700000200,
		}).Error)
	})
}

type legacyCloudSyncCanvasV294 struct {
	ID                   int64  `gorm:"primaryKey;autoIncrement"`
	UserID               int    `gorm:"not null;uniqueIndex:idx_cloud_sync_canvases_user_canvas,priority:1;index:idx_cloud_sync_canvases_user_updated,priority:1"`
	CanvasID             string `gorm:"type:varchar(80);not null;uniqueIndex:idx_cloud_sync_canvases_user_canvas,priority:2"`
	Title                string `gorm:"type:varchar(240);not null;default:''"`
	CloudRevision        int64  `gorm:"not null;default:1"`
	ContentHash          string `gorm:"type:varchar(64);not null;default:''"`
	PayloadJSON          string `gorm:"not null"`
	DrawingsJSON         string `gorm:"not null;default:'[]'"`
	ResourceManifestJSON string `gorm:"not null;default:'[]'"`
	ResourceCount        int    `gorm:"not null;default:0"`
	LastEditorUserID     int    `gorm:"not null;default:0"`
	LastEditorName       string `gorm:"type:varchar(120);not null;default:''"`
	LastDeviceName       string `gorm:"type:varchar(120);not null;default:''"`
	Deleted              bool   `gorm:"not null;default:false"`
	CreatedAt            int64  `gorm:"bigint;not null"`
	UpdatedAt            int64  `gorm:"bigint;not null;index:idx_cloud_sync_canvases_user_updated,priority:2"`
}

func (legacyCloudSyncCanvasV294) TableName() string {
	return "cloud_sync_canvases"
}
