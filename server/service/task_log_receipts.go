package service

import (
	"context"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// TaskLogViewer identifies who is reading a task page. A dashboard
// administrator session may preview any ready result; API keys keep owner
// isolation even when their owner is an administrator.
type TaskLogViewer struct {
	UserID       int
	AdminSession bool
}

// CanReadResult reports whether this viewer may open the given row's result.
func (v TaskLogViewer) CanReadResult(ownerID int) bool {
	return v.AdminSession || v.UserID == ownerID
}

// EnrichTaskLogReceipts reads durable online receipts for the already-authorized
// page. It never settles tasks or exposes provider payloads/storage keys.
func EnrichTaskLogReceipts(ctx context.Context, rows []*dto.TaskDto, viewer TaskLogViewer) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	byID := make(map[string]*dto.TaskDto, len(rows))
	for _, row := range rows {
		if row != nil {
			ids = append(ids, row.TaskID)
			byID[row.TaskID] = row
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var operations []model.OnlineTaskOperation
	if err := model.DB.WithContext(ctx).Where("task_id IN ?", ids).Find(&operations).Error; err != nil {
		return err
	}
	artifactIDs := make([]string, 0, len(operations))
	imageIDs := make([]string, 0, len(operations))
	for _, op := range operations {
		row := byID[op.TaskID]
		if row == nil || row.UserId != op.UserId {
			continue
		}
		row.Operation = op.Operation
		artifactIDs = append(artifactIDs, op.ArtifactPublicID)
		if row.Platform == string(constant.TaskPlatformOnlineImage) {
			row.ResultMediaType = model.ArtifactTypeImage
			imageIDs = append(imageIDs, op.TaskID)
		}
	}
	if len(imageIDs) > 0 {
		var ledgers []model.OnlineTaskBillingLedger
		if err := model.DB.WithContext(ctx).Where("task_id IN ?", imageIDs).Find(&ledgers).Error; err != nil {
			return err
		}
		for _, ledger := range ledgers {
			row := byID[ledger.TaskID]
			if row == nil || row.UserId != ledger.UserId {
				continue
			}
			row.ReservedQuota = int(ledger.ReservedQuota)
			row.UsageState = model.TaskUsagePending
			row.ChargedQuota = row.ReservedQuota
			switch ledger.State {
			case model.OnlineTaskBillingStateSettled:
				row.UsageState = model.TaskUsageCompleted
				row.ChargedQuota = int(ledger.ActualQuota - ledger.ShortfallQuota)
				if row.ChargedQuota < 0 {
					row.ChargedQuota = 0
				}
			case model.OnlineTaskBillingStateRefunded:
				row.UsageState = model.TaskUsageFailed
				row.ChargedQuota = 0
			}
			row.AdjustmentQuota = row.ChargedQuota - row.ReservedQuota
		}
	}
	if len(artifactIDs) > 0 {
		var artifacts []model.Artifact
		if err := model.DB.WithContext(ctx).Where("public_id IN ?", artifactIDs).Find(&artifacts).Error; err != nil {
			return err
		}
		byArtifact := make(map[string]model.Artifact, len(artifacts))
		for _, artifact := range artifacts {
			byArtifact[artifact.PublicID] = artifact
		}
		for _, op := range operations {
			row := byID[op.TaskID]
			artifact, ok := byArtifact[op.ArtifactPublicID]
			if row == nil || row.UserId != op.UserId || !ok || artifact.UserId != row.UserId || artifact.TaskID != row.TaskID {
				continue
			}
			applyResultArtifact(row, &artifact, viewer)
		}
	}
	// Synchronous API image requests link their audit copy through task_id and
	// have no online operation row.
	syncImageTaskIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if row != nil && row.Platform == string(constant.TaskPlatformSyncImage) {
			syncImageTaskIDs = append(syncImageTaskIDs, row.TaskID)
		}
	}
	if len(syncImageTaskIDs) == 0 {
		return nil
	}
	syncArtifacts, err := model.ListArtifactsByTaskIDs(syncImageTaskIDs)
	if err != nil {
		return err
	}
	for _, artifact := range syncArtifacts {
		row := byID[artifact.TaskID]
		if row == nil || row.UserId != artifact.UserId {
			continue
		}
		applyResultArtifact(row, artifact, viewer)
	}
	return nil
}

// applyResultArtifact publishes one ready result to the row. A managed
// artifact's readiness gates its preview; don't fall back to a transient
// provider URL after deletion or before publication. Owners read their own
// result; a dashboard administrator session may read any ready result so the
// admin task log can answer "what did this user get?".
func applyResultArtifact(row *dto.TaskDto, artifact *model.Artifact, viewer TaskLogViewer) {
	if artifact == nil {
		return
	}
	if row == nil {
		return
	}
	row.ResultStatus = artifact.Status
	row.ResultMediaType = artifact.Type
	if artifact.Type != model.ArtifactTypeImage && artifact.Type != model.ArtifactTypeVideo {
		return
	}
	row.ResultURL = ""
	if row.Status == string(model.TaskStatusSuccess) && artifact.Status == model.ArtifactStatusReady && strings.TrimSpace(artifact.StorageKey) != "" && viewer.CanReadResult(row.UserId) {
		row.ResultURL = "/api/artifacts/" + url.PathEscape(artifact.PublicID) + "/download"
	}
}
