package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
)

func TestSettleAsyncRequiresBillingContext(t *testing.T) {
	task := &model.Task{TaskID: "task_missing_context"}
	if err := SettleAsync(task, 1); err == nil {
		t.Fatal("expected missing billing context error")
	}
}

func TestRefundAsyncZeroQuotaNoDB(t *testing.T) {
	task := &model.Task{
		TaskID: "task_zero_quota",
		PrivateData: model.TaskPrivateData{
			BillingContext: &model.TaskBillingContext{OriginModelName: "gpt-image-2"},
		},
	}
	if err := RefundAsync(task); err != nil {
		t.Fatalf("RefundAsync returned error: %v", err)
	}
}
