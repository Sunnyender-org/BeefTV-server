package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTaskModel2DtoExposesOfficialCGTOnly(t *testing.T) {
	got := TaskModel2Dto(&model.Task{
		TaskID:      "task_local",
		Properties:  model.Properties{OriginModelName: "seedance-1-5-pro"},
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "cgt-20260831144243-q9cdj"},
	})
	require.Equal(t, "task_local", got.TaskID)
	require.Equal(t, "cgt-20260831144243-q9cdj", got.OfficialTaskID)
	require.Equal(t, "seedance-1-5-pro", got.ModelName)

	got = TaskModel2Dto(&model.Task{
		TaskID:      "task_local",
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "task_local"},
	})
	require.Empty(t, got.OfficialTaskID)
}

func TestTaskModel2DtoExposesUsageReceiptWithoutPrivateData(t *testing.T) {
	got := TaskModel2Dto(&model.Task{
		TaskID: "task_local",
		Quota:  40,
		Group:  "seedance",
		Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{
			Key:                   "sk-secret",
			OriginalReservedQuota: 100,
			WalletPreConsumed:     80,
			BillingState:          model.TaskBillingSettled,
			UpstreamTaskID:        "cgt-20260831144243-q9cdj",
		},
	})
	require.Equal(t, model.TaskUsageCompleted, got.UsageState)
	require.Equal(t, 100, got.ReservedQuota)
	require.Equal(t, 40, got.ChargedQuota)
	require.Equal(t, -60, got.AdjustmentQuota)
	require.Equal(t, 40, got.Quota)
	require.Equal(t, "cgt-20260831144243-q9cdj", got.OfficialTaskID)

	raw, err := common.Marshal(got)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, common.Unmarshal(raw, &payload))
	require.NotContains(t, payload, "private_data")
	require.NotContains(t, payload, "key")
	require.NotContains(t, payload, "wallet_pre_consumed")
	require.NotContains(t, payload, "original_reserved_quota")
}

func TestTaskModel2DtoPreservesBillingMarket(t *testing.T) {
	for _, market := range []string{"domestic", "global", "enterprise", ""} {
		t.Run(market, func(t *testing.T) {
			got := TaskModel2Dto(&model.Task{Group: "custom-resource-group", PrivateData: model.TaskPrivateData{WalletMarket: market}})
			if got.Market != market {
				t.Fatalf("market = %q, want %q", got.Market, market)
			}
		})
	}
}

func TestTaskReceiptDeadlineUsesCurrentSendInsteadOfOriginalSubmitTime(t *testing.T) {
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	t.Setenv("VIDEO_RECONCILE_DEADLINE_SECONDS", "60")
	task := &model.Task{Status: model.TaskStatusSubmitting, SubmitTime: 1000, PrivateData: model.TaskPrivateData{VideoSubmitAttempt: 1, VideoSubmissionID: "receipt", VideoDispatchStarted: true, VideoDispatchStartedAt: 9000}}
	row := TaskModel2Dto(task)
	require.Equal(t, int64(1000), row.SubmitTime)
	require.Equal(t, int64(9060), row.ReconcileDeadline)
	task.PrivateData.VideoFaceRejection = "InputImageSensitiveContentDetected.PrivacyInformation"
	require.Zero(t, TaskModel2Dto(task).ReconcileDeadline)
	task.PrivateData.VideoFaceRejection = ""
	task.PrivateData.UpstreamTaskID = "cgt-live"
	require.Zero(t, TaskModel2Dto(task).ReconcileDeadline)
}

func TestTaskModel2AdminDtoExposesAllUpstreamIDsWhileEnterprisePublicHidesThem(t *testing.T) {
	mpsTask := &model.Task{
		TaskID:     "task_mps_restore_demo",
		Platform:   "mps_upscale",
		Properties: model.Properties{OriginModelName: "tencent-video-restore"},
		PrivateData: model.TaskPrivateData{
			WalletMarket:   model.WalletMarketEnterprise,
			UpstreamTaskID: "2600010949-WorkflowTask-example0001",
		},
	}
	publicMPS := TaskModel2Dto(mpsTask)
	require.Empty(t, publicMPS.OfficialTaskID)
	adminMPS := TaskModel2AdminDto(mpsTask)
	require.Equal(t, "2600010949-WorkflowTask-example0001", adminMPS.OfficialTaskID)

	enterpriseCGT := &model.Task{
		TaskID:     "task_ent_seedance",
		Platform:   "54",
		Properties: model.Properties{OriginModelName: "seedance-2.0"},
		PrivateData: model.TaskPrivateData{
			WalletMarket:   model.WalletMarketEnterprise,
			UpstreamTaskID: "cgt-20260101000000-demo1",
		},
	}
	require.Empty(t, TaskModel2Dto(enterpriseCGT).OfficialTaskID)
	require.Equal(t, "cgt-20260101000000-demo1", TaskModel2AdminDto(enterpriseCGT).OfficialTaskID)

	reqFallback := &model.Task{
		TaskID: "task_vod_err",
		Data:   []byte(`{"Response":{"RequestId":"tc-req-12345"}}`),
		PrivateData: model.TaskPrivateData{
			WalletMarket: model.WalletMarketEnterprise,
		},
	}
	require.Empty(t, TaskModel2Dto(reqFallback).OfficialTaskID)
	require.Equal(t, "tc-req-12345", TaskModel2AdminDto(reqFallback).OfficialTaskID)
}
