package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTaskLogReceiptsUseImageLedgerAndPreserveVideoBilling(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:task_receipts?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev; sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.OnlineTaskOperation{}, &model.OnlineTaskBillingLedger{}, &model.Artifact{}))
	rows := []*dto.TaskDto{}
	for i, scenario := range []struct {
		kind, op, status, ledger    string
		owner                       int
		reserved, actual, shortfall int64
	}{
		{"image", "generate", "ready", "settled", 1, 240000, 240000, 0},
		{"video", "text2video", "ready", "settled", 1, 0, 0, 0},
		{"image", "edit", "deleted", "settled", 1, 300000, 250000, 10000},
		{"image", "generate", "uploading", "reserved", 1, 240000, 0, 0},
		{"image", "generate", "failed", "refunded", 1, 240000, 0, 0},
		{"image", "generate", "ready", "settled", 2, 240000, 240000, 0},
	} {
		id := fmt.Sprintf("task-%d", i)
		art := fmt.Sprintf("art_%d", i)
		platform := string(constant.TaskPlatformOnlineImage)
		if scenario.kind == "video" {
			platform = "54"
		}
		rows = append(rows, &dto.TaskDto{TaskID: id, UserId: scenario.owner, Platform: platform, Action: "generate", Status: "SUCCESS", UsageState: "completed", ReservedQuota: 8000000, ChargedQuota: 2725989, AdjustmentQuota: -5274011, ResultURL: "https://provider.test/temporary"})
		require.NoError(t, db.Create(&model.OnlineTaskOperation{TaskID: id, UserId: scenario.owner, ArtifactPublicID: art, Operation: scenario.op, IdempotencyKeyHash: id, RequestHash: id}).Error)
		require.NoError(t, db.Create(&model.OnlineTaskBillingLedger{TaskID: id, UserId: scenario.owner, State: scenario.ledger, ReservedQuota: scenario.reserved, ActualQuota: scenario.actual, ShortfallQuota: scenario.shortfall, FundingSource: "subscription"}).Error)
		require.NoError(t, db.Create(&model.Artifact{PublicID: art, TaskID: id, UserId: scenario.owner, Type: scenario.kind, Status: scenario.status, StorageKey: "private/key"}).Error)
	}
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 1}))
	require.Equal(t, "generate", rows[0].Action)
	require.Equal(t, "image", rows[0].ResultMediaType)
	require.Equal(t, "completed", rows[0].UsageState)
	require.Equal(t, 240000, rows[0].ChargedQuota)
	require.Equal(t, "/api/artifacts/art_0/download", rows[0].ResultURL)
	require.Equal(t, "text2video", rows[1].Operation)
	require.Equal(t, 2725989, rows[1].ChargedQuota, "video auxiliary zero ledger must never override relay settlement")
	require.Equal(t, 8000000, rows[1].ReservedQuota)
	require.Equal(t, 240000, rows[2].ChargedQuota)
	require.Equal(t, -60000, rows[2].AdjustmentQuota)
	require.Empty(t, rows[2].ResultURL, "deleted result must not reuse provider URL")
	require.Equal(t, "pending", rows[3].UsageState)
	require.Empty(t, rows[3].ResultURL)
	require.Equal(t, "failed", rows[4].UsageState)
	require.Zero(t, rows[4].ChargedQuota)
	require.Empty(t, rows[5].ResultURL, "a plain user must not receive another user's artifact")
	// A mismatched association never becomes another user's receipt or preview.
	require.NoError(t, db.Model(&model.OnlineTaskOperation{}).Where("task_id = ?", "task-0").Update("user_id", 9).Error)
	row := &dto.TaskDto{TaskID: "task-0", UserId: 1, Platform: string(constant.TaskPlatformOnlineImage), UsageState: "pending"}
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), []*dto.TaskDto{row}, TaskLogViewer{UserID: 1}))
	require.Empty(t, row.Operation)
	require.Empty(t, row.ResultURL)
	require.Equal(t, "pending", row.UsageState)
}

// A dashboard administrator session may preview another user's ready result so
// the admin task log answers "what did this user receive?". A plain user, and an
// API key whose owner happens to be an administrator, keep owner isolation.
func TestTaskLogReceiptsGrantDashboardAdminPreviewAcrossOwners(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:task_receipts_admin?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev; sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.OnlineTaskOperation{}, &model.OnlineTaskBillingLedger{}, &model.Artifact{}))

	const owner = 2
	rows := []*dto.TaskDto{
		{TaskID: "task-ready", UserId: owner, Platform: string(constant.TaskPlatformOnlineImage), Action: "generate", Status: "SUCCESS"},
		{TaskID: "task-uploading", UserId: owner, Platform: string(constant.TaskPlatformOnlineImage), Action: "generate", Status: "SUCCESS"},
	}
	for i, scenario := range []struct{ id, status string }{
		{"task-ready", model.ArtifactStatusReady},
		{"task-uploading", model.ArtifactStatusUploading},
	} {
		art := fmt.Sprintf("art_admin_%d", i)
		require.NoError(t, db.Create(&model.OnlineTaskOperation{TaskID: scenario.id, UserId: owner, ArtifactPublicID: art, Operation: "generate", IdempotencyKeyHash: scenario.id, RequestHash: scenario.id}).Error)
		require.NoError(t, db.Create(&model.Artifact{PublicID: art, TaskID: scenario.id, UserId: owner, Type: model.ArtifactTypeImage, Status: scenario.status, StorageKey: "private/key"}).Error)
	}

	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 1, AdminSession: true}))
	require.Equal(t, "/api/artifacts/art_admin_0/download", rows[0].ResultURL)
	require.Equal(t, model.ArtifactStatusReady, rows[0].ResultStatus)
	require.Empty(t, rows[1].ResultURL, "an unpublished artifact stays unpublishable for every viewer")

	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: owner}))
	require.Equal(t, "/api/artifacts/art_admin_0/download", rows[0].ResultURL, "the owner keeps their own preview")

	rows[0].ResultURL = ""
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 3}))
	require.Empty(t, rows[0].ResultURL, "a plain user gains nothing from the admin rule")
}

// Synchronous API image requests publish their audit copy through task_id, so
// the same receipt rules apply: the owner and a dashboard admin session may
// preview a ready copy, everyone else sees only the row.
func TestTaskLogReceiptsPublishSyncImageAuditCopy(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:task_receipts_sync_image?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	prev := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = prev; sqlDB, _ := db.DB(); _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.OnlineTaskOperation{}, &model.OnlineTaskBillingLedger{}, &model.Artifact{}))

	require.NoError(t, db.Create(&model.Artifact{
		PublicID:    "art_sync_1",
		UserId:      4,
		TaskID:      "task_sync_1",
		Type:        model.ArtifactTypeImage,
		Status:      model.ArtifactStatusReady,
		StorageKey:  "4/art_sync_1/result.png",
		StorageLane: model.ArtifactStorageLaneTransientImage,
	}).Error)

	rows := []*dto.TaskDto{
		{TaskID: "task_sync_1", UserId: 4, Platform: string(constant.TaskPlatformSyncImage), Action: "generate", Status: "SUCCESS"},
		{TaskID: "task_sync_2", UserId: 4, Platform: string(constant.TaskPlatformSyncImage), Action: "edit", Status: "FAILURE", FailReason: "upstream rejected the reference image"},
	}

	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 4}))
	require.Equal(t, model.ArtifactTypeImage, rows[0].ResultMediaType)
	require.Equal(t, model.ArtifactStatusReady, rows[0].ResultStatus)
	require.Equal(t, "/api/artifacts/art_sync_1/download", rows[0].ResultURL)
	require.Empty(t, rows[1].ResultURL)
	require.Equal(t, "upstream rejected the reference image", rows[1].FailReason)

	rows[0].ResultURL = ""
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 9}))
	require.Empty(t, rows[0].ResultURL, "another user gains nothing")

	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 9, AdminSession: true}))
	require.Equal(t, "/api/artifacts/art_sync_1/download", rows[0].ResultURL, "the operator can audit any user's result")

	// Retention soft-deletes the audit copy after 7 days; the row must say so
	// instead of falling back to 「无」, for every viewer.
	require.NoError(t, db.Model(&model.Artifact{}).Where("public_id = ?", "art_sync_1").
		Update("status", model.ArtifactStatusDeleted).Error)
	rows[0].ResultURL = "/api/artifacts/art_sync_1/download"
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 4}))
	require.Equal(t, model.ArtifactStatusDeleted, rows[0].ResultStatus)
	require.Empty(t, rows[0].ResultURL, "an expired copy is never previewed")
	require.NoError(t, EnrichTaskLogReceipts(context.Background(), rows, TaskLogViewer{UserID: 9, AdminSession: true}))
	require.Equal(t, model.ArtifactStatusDeleted, rows[0].ResultStatus)
	require.Empty(t, rows[0].ResultURL, "retention outranks the admin preview")
}
