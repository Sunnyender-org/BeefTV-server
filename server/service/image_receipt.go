package service

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const ImageReceiptRetention = 24 * time.Hour
const MaxImageReceiptBytes int64 = 64 << 20

// CreatedAt is the immutable expiry fence: publishers check it before and after
// upload, and readers never replay an expired identity. Delete response bodies,
// never identities. Keep StorageKey on delete failure so the next cleanup retries.
// The deterministic key is written
// before execution so even an orphan from a crash after Put is collected.
// Drain bounded pages: one 200-row page per daily cleanup cannot keep up with
// customers generating thousands of images per day. A time budget bounds work.
func CleanupImageReceipts(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		var rows []model.ImageSubmission
		if err := model.DB.WithContext(ctx).Where("created_at < ? AND storage_key <> ?", now.Add(-ImageReceiptRetention).Unix(), "").Limit(200).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			if err := GetArtifactObjectStore().Delete(ctx, row.StorageKey); err != nil {
				return err
			}
			if err := model.DB.WithContext(ctx).Model(&model.ImageSubmission{}).Where("id = ? AND storage_key = ? AND created_at < ?", row.ID, row.StorageKey, now.Add(-ImageReceiptRetention).Unix()).Update("storage_key", "").Error; err != nil {
				return err
			}
		}
	}
}

// RecoverImageReceipt only republishes a sealed response for this identity.
// It never calls a generation handler. Missing staging is normal on another node.
func RecoverImageReceipt(ctx context.Context, id string) error {
	if !imageReceiptPersistentSpoolSupported() {
		return nil
	}
	entries, err := imageReceiptSpoolEntries()
	if err != nil {
		return errors.New("image receipt spool scan failed")
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.New("image receipt recovery canceled")
		}
		dir := filepath.Join(imageReceiptSpoolRoot(), entry.Name())
		// Inspect the small manifest first; unrelated 64 MiB bodies need not be hashed.
		data, err := readImageReceiptManifest(dir)
		if err != nil || len(data) > imageReceiptManifestLimit {
			continue
		}
		var m imageReceiptManifest
		if common.Unmarshal(data, &m) != nil || m.Submission.ID != id {
			continue
		}
		spool, err := openImageReceiptSpool(dir)
		if err != nil {
			return errors.New("image receipt spool invalid")
		}
		defer spool.Close()
		return spool.publish(ctx)
	}
	return nil
}

// RecoverImageReceipts performs one bounded fair sweep. Each API node owns the
// persistent files on its volume; being a non-master never disables recovery.
func RecoverImageReceipts(ctx context.Context, now time.Time) error {
	if !imageReceiptPersistentSpoolSupported() {
		return nil
	}
	entries, err := imageReceiptSpoolEntries()
	if err != nil {
		return errors.New("image receipt spool scan failed")
	}
	var failures error
	for index, entry := range entries {
		if index >= 4 || ctx.Err() != nil {
			break
		}
		dir := filepath.Join(imageReceiptSpoolRoot(), entry.Name())
		spool, err := openImageReceiptSpool(dir)
		if err != nil {
			// The creation timestamp is immutable; last-attempt mtime is only
			// for fairness, and cannot extend incomplete-file retention.
			created, valid := imageReceiptEntryCreated(entry.Name())
			if valid && now.Sub(created) > ImageReceiptRetention {
				_ = (&ImageReceiptSpool{dir: dir}).remove()
			} else {
				touchImageReceiptSpool(dir)
			}
			continue
		}
		err = spool.publish(ctx)
		spool.Close()
		touchImageReceiptSpool(dir)
		if err != nil && !errors.Is(err, errImageReceiptExpired) {
			failures = errors.New("image receipt recovery incomplete")
		}
	}
	return failures
}

func StartImageReceiptRecoveryTask() {
	if !imageReceiptPersistentSpoolSupported() {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			_ = RecoverImageReceipts(ctx, time.Now())
			cancel()
			<-ticker.C
		}
	}()
}
