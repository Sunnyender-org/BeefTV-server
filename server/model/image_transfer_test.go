package model

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func imageTransferDB(t *testing.T) (*gorm.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image-transfer.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sql.Close() })
	require.NoError(t, db.AutoMigrate(&ImageTransfer{}))
	return db, path
}

func transferTestRow(id string, now int64) ImageTransfer {
	return ImageTransfer{ID: id, RequestID: "original-request", SourceSHA: "source-sha", SourceURL: "https://provider.example/image.png?cap=private", ObjectKey: "private-key-" + id, State: "pending", CreatedAt: now, ExpiresAt: now + 86400, NextAttempt: now}
}

func TestImageTransferLeaseHeartbeatRestartAndFencing(t *testing.T) {
	db, path := imageTransferDB(t)
	now := time.Now().Unix()
	row := transferTestRow("original", now)
	require.NoError(t, EnsureImageTransfer(db, &row))
	owned, err := ClaimImageTransfer(db, now, row.ID)
	require.NoError(t, err)
	require.NotNil(t, owned)
	require.NoError(t, RenewImageTransfer(db, owned, now+30))
	// Simulate another process opening the persistent database after restart.
	other, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sql, err := other.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sql.Close() })
	absent, err := ClaimImageTransfer(other, now+46, row.ID)
	require.NoError(t, err)
	require.Nil(t, absent, "the independent heartbeat renewed the original lease")
	recovered, err := ClaimImageTransfer(other, now+76, row.ID)
	require.NoError(t, err)
	require.NotNil(t, recovered)
	require.NotEqual(t, owned.LeaseID, recovered.LeaseID)
	require.ErrorIs(t, RenewImageTransfer(db, owned, now+76), ErrImageTransferUnavailable)
	require.ErrorIs(t, CompleteImageTransfer(db, owned, now+76, 42, "image/png", "digest"), ErrImageTransferUnavailable)
	require.ErrorIs(t, RetryImageTransfer(db, owned, now+76, "retry"), ErrImageTransferUnavailable)
	require.NoError(t, CompleteImageTransfer(other, recovered, now+76, 42, "image/png", "digest"))
	require.ErrorIs(t, CompleteImageTransfer(other, recovered, now+76, 99, "image/png", "changed"), ErrImageTransferUnavailable)
	var saved ImageTransfer
	require.NoError(t, db.First(&saved, "id = ?", row.ID).Error)
	require.Equal(t, "ready", saved.State)
	require.EqualValues(t, 42, saved.Bytes)
	require.Equal(t, row.ExpiresAt, saved.ExpiresAt)
}

func TestImageTransferConcurrentClaimsAndExpiry(t *testing.T) {
	db, _ := imageTransferDB(t)
	now := time.Now().Unix()
	row := transferTestRow("race", now)
	require.NoError(t, EnsureImageTransfer(db, &row))
	var wg sync.WaitGroup
	winners := make(chan *ImageTransfer, 16)
	failures := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			job, err := ClaimImageTransfer(db, now, row.ID)
			if err != nil {
				failures <- err
			}
			if job != nil {
				winners <- job
			}
		}()
	}
	wg.Wait()
	close(winners)
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	require.Len(t, winners, 1)
	owned := <-winners
	require.NoError(t, ExpireImageTransfers(db, row.ExpiresAt))
	require.ErrorIs(t, CompleteImageTransfer(db, owned, row.ExpiresAt, 42, "image/png", "digest"), ErrImageTransferUnavailable)
	var saved ImageTransfer
	require.NoError(t, db.First(&saved, "id = ?", row.ID).Error)
	require.Equal(t, "expired", saved.State)
	require.Empty(t, saved.SourceURL, "expired supplier credentials are erased")
	require.Equal(t, row.ID, saved.ID, "the identity tombstone survives expiry")
	renewed := transferTestRow(row.ID, row.ExpiresAt)
	require.ErrorIs(t, EnsureImageTransfer(db, &renewed), ErrImageTransferUnavailable)
}

func TestImageTransferRetriesAndIdentityCannotChange(t *testing.T) {
	db, _ := imageTransferDB(t)
	now := time.Now().Unix()
	for _, field := range []string{"request", "source", "key", "created", "expiry"} {
		t.Run(field, func(t *testing.T) {
			row := transferTestRow("identity-"+field, now)
			require.NoError(t, EnsureImageTransfer(db, &row))
			changed := row
			switch field {
			case "request":
				changed.RequestID += "other"
			case "source":
				changed.SourceURL += "changed"
			case "key":
				changed.ObjectKey += "other"
			case "created":
				changed.CreatedAt++
			case "expiry":
				changed.ExpiresAt++
			}
			require.ErrorIs(t, EnsureImageTransfer(db, &changed), ErrImageTransferUnavailable)
			owned, err := ClaimImageTransfer(db, now, row.ID)
			require.NoError(t, err)
			require.NotNil(t, owned)
			require.NoError(t, RetryImageTransfer(db, owned, now, "worker_transport"))
			job, err := ClaimImageTransfer(db, now, row.ID)
			require.NoError(t, err)
			require.Nil(t, job)
			job, err = ClaimImageTransfer(db, now+321, row.ID)
			require.NoError(t, err)
			require.NotNil(t, job, fmt.Sprint(field))
			require.Equal(t, 2, job.Attempts)
		})
	}
}

// Upgrade the already deployed outbox without rebinding existing image requests
// to a generation task. SQLite exercises the additive-column migration path.
func TestImageTransferUpgradePreservesLegacyRows(t *testing.T) {
	db, _ := imageTransferDB(t)
	require.NoError(t, db.Migrator().DropColumn(&ImageTransfer{}, "TaskID"))
	now := time.Now().Unix()
	row := transferTestRow("legacy", now)
	require.NoError(t, db.Table("image_transfers").Omit("task_id").Create(&row).Error)
	require.NoError(t, db.AutoMigrate(&ImageTransfer{}))
	var saved ImageTransfer
	require.NoError(t, db.First(&saved, "id = ?", row.ID).Error)
	require.Equal(t, row, saved)
	owned, err := ClaimImageTransfer(db, now, row.ID)
	require.NoError(t, err)
	require.NotNil(t, owned)
	require.NoError(t, CompleteImageTransfer(db, owned, now, 42, "image/png", "digest"))
}
