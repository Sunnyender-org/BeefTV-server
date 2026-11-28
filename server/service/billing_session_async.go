package service

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/model"
)

// SettleAsync is retained for legacy task callers. Workers with an unfinished
// task use FinalizeTaskBilling with the original status so funding and terminal
// state are committed in one transaction.
func SettleAsync(task *model.Task, actualQuota int64) error {
	if task == nil {
		return errors.New("task is nil")
	}
	if task.PrivateData.BillingContext == nil {
		return errors.New("task billing context is missing")
	}
	if actualQuota < 0 {
		actualQuota = 0
	}
	fromStatus := task.Status
	previous := *task
	task.Status = model.TaskStatusSuccess
	task.Progress = "100%"
	_, err := FinalizeTaskBilling(context.Background(), task, fromStatus, int(actualQuota), "async task settle")
	if err != nil {
		*task = previous
	}
	return err
}

func RefundAsync(task *model.Task) error {
	return RefundTaskQuota(context.Background(), task, "async task refund")
}
