package relay

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
)

func TestFaceRejectionJournalTransientWriteRecovers(t *testing.T) {
	task, source, target := setupFaceDispatch(t, "InputImageSensitiveContentDetected.PrivacyInformation", 400, 0)
	injected := false
	const hook = "face-test:journal-write"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if fields, ok := tx.Statement.Dest.(map[string]interface{}); ok && !injected && tx.Statement.Table == "tasks" {
			if data, ok := fields["private_data"].(model.TaskPrivateData); ok && data.VideoFaceRejection != "" {
				injected = true
				tx.AddError(errors.New("transient journal write failure"))
			}
		}
	}))
	t.Cleanup(func() { model.DB.Callback().Update().Remove(hook) })
	DispatchReservedVideoSubmit(context.Background(), task.ID)
	require.True(t, injected)
	require.NoError(t, service.RecoverVideoSubmissions(context.Background()))
	fresh := loadFaceTask(t, task.ID)
	require.Equal(t, 1, fresh.PrivateData.VideoSubmitAttempt, "a transient rejection journal failure must not strand a known rejection as unknown send")
	require.Len(t, source.calls(), 1)
	require.Empty(t, target.calls())
}
