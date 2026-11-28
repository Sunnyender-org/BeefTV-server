package service

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestVideoCatalogTokenSettlementUsesFrozenPriceAndRequiresUsage(t *testing.T) {
	task := &model.Task{Status: model.TaskStatusSuccess, Quota: 100, PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{OriginModelName: "future-mini", PricebookID: ratio_setting.VideoCatalogOptionKey, ModelRatio: 10, GroupRatio: 1, OtherRatios: map[string]float64{"video_token_tier": 0.6}}}}
	quota, _ := taskQuotaByTokens(task, 100000)
	require.Equal(t, 600000, quota)
	applied, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess})
	require.False(t, applied)
	require.ErrorContains(t, err, "missing billable token usage")
}

func TestEnterpriseVideoSettlementRequiresUsageWithFrozenRates(t *testing.T) {
	task := &model.Task{Status: model.TaskStatusSuccess, Quota: 100, PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{OriginModelName: "enterprise-video", PricebookID: ratio_setting.EnterpriseCNYPricebookID, ModelRatio: 10, GroupRatio: 1, OtherRatios: map[string]float64{"video_token_tier": 0.6}}}}
	quota, _ := taskQuotaByTokens(task, 100000)
	require.Equal(t, 600000, quota)
	applied, err := FinalizePolledTaskBilling(context.Background(), &mockAdaptor{}, task, model.TaskStatusInProgress, &relaycommon.TaskInfo{Status: model.TaskStatusSuccess})
	require.False(t, applied)
	require.ErrorContains(t, err, "missing billable token usage")
}

func TestSeedanceIncidentEstimateDoesNotRepriceActualUsage(t *testing.T) {
	task := &model.Task{Quota: 59788053, PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{
		PricebookID: ratio_setting.VideoCatalogOptionKey, OriginModelName: "seedance-2.5", ModelRatio: 39, GroupRatio: 1,
	}}}
	charge, _ := taskQuotaByTokens(task, 1460025)
	require.Equal(t, 56940975, charge)
	require.Equal(t, 2847078, task.Quota-charge, "return reservation headroom, do not multiply actual usage")
}
