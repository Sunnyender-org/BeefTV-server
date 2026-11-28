package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestOnlineGPTImageVODFallbackRespectsPriorityAndGroups(t *testing.T) {
	for name, mapping := range map[string]string{
		"gpt-image-2": "vod/OG/image2", "gpt-image-2.5": "vod/OG/image2.5_flare",
		"gpt-image-2.5-flare": "vod/OG/image2.5_flare", "gpt-image-2.5-sunburst": "vod/OG/image2.5_sunburst",
	} {
		t.Run(name, func(t *testing.T) {
			db := setupOnlineExperienceWorkerDB(t)
			seedOnlineExperienceWorkerChannel(t, db, 451, constant.ChannelTypeOpenAI, 4, nil, 0)
			seedOnlineExperienceWorkerChannel(t, db, 455, constant.ChannelTypeTencent, 3, nil, 0)
			require.NoError(t, db.Model(&model.Channel{}).Where("id IN ?", []int{451, 455}).Update("models", name).Error)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id IN ?", []int{451, 455}).Update("model", name).Error)
			raw, err := common.Marshal(map[string]string{name: mapping})
			require.NoError(t, err)
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 455).Update("model_mapping", string(raw)).Error)
			for _, action := range []string{constant.GptImageActionGenerate, constant.GptImageActionEdit} {
				op := &model.OnlineTaskOperation{Model: name, RoutingGroup: "member", Operation: action}
				primary, err := SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0)
				require.NoError(t, err)
				require.Equal(t, 451, primary.Id)
				fallback, err := SelectOnlineExperienceImageChannel(context.Background(), op, []int{451}, 0)
				require.NoError(t, err)
				require.Equal(t, 455, fallback.Id)
				op.RoutingGroup = "other-group"
				_, err = SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0)
				require.ErrorIs(t, err, ErrOnlineExperienceImageChannelUnavailable)
			}
		})
	}
}

func TestOnlineGPTImageVODFallbackReceivesFrozenFlatPrice(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	op := seedOnlineExperienceWorkerOperation(t, db, "task-gpt-vod-frozen-price", model.OnlineTaskFundingSourceWallet, 180000)
	seedOnlineExperienceWorkerChannel(t, db, 455, constant.ChannelTypeTencent, 3, nil, 0)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 455).Update("model_mapping", `{"gpt-image-2":"vod/OG/image2"}`).Error)
	setOnlineExperienceWorkerPricingSnapshot(t, db, op.TaskID, OnlineExperienceTaskPricingSnapshot{UsePrice: true, ModelPrice: .36, GroupRatio: 1, QuotaPerUnit: common.QuotaPerUnit})
	calls := 0
	worker := &OnlineExperienceTaskWorker{WorkerID: "gpt-vod-fallback", LeaseDuration: time.Minute, ObjectStore: NewLocalObjectStore(t.TempDir()), Executor: func(_ context.Context, input OnlineExperienceImageExecutionInput) (OnlineExperienceImageExecutionResult, *types.NewAPIError) {
		calls++
		require.Equal(t, "gpt-image-2", input.Model)
		require.NotNil(t, input.Pricing)
		require.True(t, input.Pricing.UsePrice)
		require.Equal(t, .36, input.Pricing.ModelPrice)
		require.Nil(t, input.Pricing.ImagePricing)
		return OnlineExperienceImageExecutionResult{Bytes: []byte("\x89PNG\r\n\x1a\nfixture"), MimeType: "image/png", Usage: dto.Usage{PromptTokens: 1, TotalTokens: 1}}, nil
	}}
	worked, err := worker.RunOnce(context.Background())
	require.NoError(t, err)
	require.True(t, worked)
	require.Equal(t, 1, calls)
	snapshot, err := GetOnlineExperienceTaskSnapshot(1, op.TaskID)
	require.NoError(t, err)
	require.Equal(t, model.TaskStatus(model.TaskStatusSuccess), snapshot.Task.Status)
	require.EqualValues(t, 180000, snapshot.Ledger.ActualQuota)
}
