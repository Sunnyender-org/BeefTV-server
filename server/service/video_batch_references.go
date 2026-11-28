package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

// ReleaseTaskReferenceVideos releases the managed input media one finished task
// held. A batch shares a single set of objects across its positions, so a
// position never deletes media its siblings may still read: the batch releases
// them once it is done with them.
func ReleaseTaskReferenceVideos(ctx context.Context, task *model.Task) bool {
	if task == nil {
		return false
	}
	CleanupMPSStagedInputForTask(ctx, task)
	batchID, err := model.VideoBatchForTask(ctx, task.ID)
	if err == nil && batchID != "" {
		return ReleaseVideoBatchReferencesIfDone(ctx, batchID)
	}
	return CleanupReferenceVideos(task.PrivateData.ReferenceVideoObjectKeys)
}

// ReleaseVideoBatchReferencesIfDone releases the batch's shared input media once
// every position reached a terminal state, and reports whether this caller won
// the release. The clear is a conditional update, so two finishing positions
// cannot both release and no position releases early.
func ReleaseVideoBatchReferencesIfDone(ctx context.Context, batchID string) bool {
	done, err := model.VideoBatchAllPositionsTerminal(ctx, batchID)
	if err != nil || !done {
		return false
	}
	batch, err := model.GetVideoBatchByID(ctx, batchID)
	if err != nil || batch == nil {
		return false
	}
	keys := batch.ReferenceKeys()
	if len(keys) == 0 {
		return false
	}
	// Storage failures are logged by the cleanup helper, exactly as the
	// single-video path already treats them; ownership still moves on, and the
	// conditional clear decides which finishing position released the objects.
	CleanupReferenceVideos(keys)
	won, err := model.ClearVideoBatchReferenceKeys(ctx, batchID)
	if err != nil {
		return false
	}
	return won
}
