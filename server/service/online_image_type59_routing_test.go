package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestOnlineImage25CanFallBackToDeclaredType59WithoutCrossingGroups(t *testing.T) {
	db := setupOnlineExperienceWorkerDB(t)
	seedOnlineExperienceWorkerChannel(t, db, 188, constant.ChannelTypeOpenAI, 4, nil, 0)
	seedOnlineExperienceWorkerChannel(t, db, 351, constant.ChannelTypeGptImage, 0, nil, 0)
	name := "gpt-image-2.5-sunburst"
	require.NoError(t, db.Model(&model.Channel{}).Where("id IN ?", []int{188, 351}).Update("models", name).Error)
	require.NoError(t, db.Model(&model.Ability{}).Where("channel_id IN ?", []int{188, 351}).Update("model", name).Error)
	for _, action := range []string{constant.GptImageActionGenerate, constant.GptImageActionEdit} {
		op := &model.OnlineTaskOperation{Operation: action, Model: name, RoutingGroup: "member"}
		selected, err := SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0)
		require.NoError(t, err)
		require.Equal(t, 188, selected.Id)
		selected, err = SelectOnlineExperienceImageChannel(context.Background(), op, []int{188}, 0)
		require.NoError(t, err)
		require.Equal(t, 351, selected.Id)
		op.RoutingGroup = "other-group"
		selected, err = SelectOnlineExperienceImageChannel(context.Background(), op, nil, 0)
		require.ErrorIs(t, err, ErrOnlineExperienceImageChannelUnavailable)
		require.Nil(t, selected)
	}
}
