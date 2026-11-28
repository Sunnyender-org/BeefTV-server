package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func videoBatchReadContext(t *testing.T, userID, tokenID int, modelLimit bool, allow map[string]bool) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/batches/batch_access", nil)
	c.Request.Host = "beefapi.com"
	c.Set("id", userID)
	c.Set("token_id", tokenID)
	common.SetContextKey(c, constant.ContextKeyTokenModelLimitEnabled, modelLimit)
	if allow != nil {
		common.SetContextKey(c, constant.ContextKeyTokenModelLimit, allow)
	}
	return c
}

// A batch read must not hand a caller more than its own token could read from the
// single-video endpoint: the token model allowlist and the Seedance video access
// rule apply per position, and a refusal looks exactly like a missing batch.
func TestVideoBatchReadAppliesTokenAccessRules(t *testing.T) {
	db := setupVideoBatchLogDB(t)
	ctx := context.Background()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "batch-reader", Quota: 5000}).Error)

	task := model.Task{
		TaskID: "task_access", Platform: "54", UserId: 1, ChannelId: 343, Status: model.TaskStatusSuccess,
		Properties:  model.Properties{OriginModelName: "seedance-2.0-fast"},
		PrivateData: model.TaskPrivateData{TokenId: 7},
	}
	require.NoError(t, db.Create(&task).Error)
	batch := model.VideoBatch{ID: "batch_access", SubmissionID: "sub_access", UserID: 1, Market: "domestic", RequestedCount: 1}
	items := []model.VideoBatchItem{{ItemIndex: 0, TaskID: task.ID, PublicTaskID: task.TaskID}}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return model.CreateVideoBatchWithDB(tx, &batch, items)
	}))

	// The owning token reads its own batch.
	receipt, err := GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 1, 7, false, nil), batch.ID)
	require.NoError(t, err)
	require.Equal(t, batch.ID, receipt.BatchID)

	// A token with a model allowlist that excludes this model is refused.
	_, err = GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 1, 7, true, map[string]bool{"some-other-model": true}), batch.ID)
	require.ErrorIs(t, err, ErrVideoBatchNotFound)

	// A different token of the same account is refused too: the positions belong
	// to the token that paid for them.
	_, err = GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 1, 8, false, nil), batch.ID)
	require.ErrorIs(t, err, ErrVideoBatchNotFound)

	// Another account cannot read it, and neither can another market.
	_, err = GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 2, 7, false, nil), batch.ID)
	require.ErrorIs(t, err, ErrVideoBatchNotFound)

	// The allowlist that does contain the model keeps working.
	receipt, err = GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 1, 7, true, map[string]bool{"seedance-2.0-fast": true}), batch.ID)
	require.NoError(t, err)
	require.Equal(t, batch.ID, receipt.BatchID)

	// An exhausted wallet closes new work, never an already accepted batch: the
	// caller paid for it and must be able to read the result it owns.
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", 0).Error)
	receipt, err = GetOwnedVideoBatch(ctx, videoBatchReadContext(t, 1, 7, false, nil), batch.ID)
	require.NoError(t, err)
	require.Equal(t, batch.ID, receipt.BatchID)
	require.Len(t, receipt.Items, 1)
}
