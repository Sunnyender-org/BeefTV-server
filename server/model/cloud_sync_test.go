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
		case "CloudSyncBlob", "CloudSyncCanvas", "CloudSyncCanvasRevision":
			featureModels = append(featureModels, migration.Model)
		}
	}
	for _, name := range []string{"CloudSyncBlob", "CloudSyncCanvas", "CloudSyncCanvasRevision"} {
		require.Equal(t, 1, counts[name], "shared migration registry lost or duplicated "+name)
	}
	require.Len(t, featureModels, 3)

	require.NoError(t, db.AutoMigrate(featureModels...))
	require.NoError(t, db.AutoMigrate(featureModels...))

	require.True(t, db.Migrator().HasTable(&CloudSyncBlob{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncCanvas{}))
	require.True(t, db.Migrator().HasTable(&CloudSyncCanvasRevision{}))
	require.True(t, db.Migrator().HasIndex(&CloudSyncBlob{}, "idx_cloud_sync_blobs_user_sha"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncBlob{}, "idx_cloud_sync_blobs_user_status"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_canvas"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvas{}, "idx_cloud_sync_canvases_user_updated"))
	require.True(t, db.Migrator().HasIndex(&CloudSyncCanvasRevision{}, "idx_cloud_sync_revs_unique"))
	require.False(t, db.Migrator().HasIndex(&CloudSyncCanvasRevision{}, "idx_cloud_sync_revs_lookup"))

	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	require.NoError(t, db.Create(&CloudSyncBlob{
		UserID:    1,
		SHA256:    sha,
		ObjectKey: "sync/blobs/v1/u1/aa/" + sha,
		SizeBytes: 128,
		MimeType:  "image/png",
		Status:    CloudSyncBlobStatusPending,
		CreatedAt: 1000,
	}).Error)
	// Same user + sha must fail unique index; different user + same sha must succeed.
	require.Error(t, db.Create(&CloudSyncBlob{
		UserID:    1,
		SHA256:    sha,
		ObjectKey: "sync/blobs/v1/u1/aa/" + sha,
		SizeBytes: 128,
		MimeType:  "image/png",
		Status:    CloudSyncBlobStatusPending,
		CreatedAt: 1001,
	}).Error)
	require.NoError(t, db.Create(&CloudSyncBlob{
		UserID:    2,
		SHA256:    sha,
		ObjectKey: "sync/blobs/v1/u2/aa/" + sha,
		SizeBytes: 128,
		MimeType:  "image/png",
		Status:    CloudSyncBlobStatusPending,
		CreatedAt: 1002,
	}).Error)
}
