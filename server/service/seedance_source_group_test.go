package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestSeedanceCostRouteRetainsCanonicalSourceGroupGate(t *testing.T) {
	setupCompactChannelSelectTest(t, false)
	oldCatalog := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = "seedance-2.5", "Seedance 2.5", "seedance"
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1, Input: 1}, "1080p": {Output: 1, Input: 1}}}
	catalog, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(catalog)))
	seedCompactChannelSelectTestChannel(t, 701, "workbuddy", "seedance-2.5", 10, true)
	setting, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{"seedance-2.5": {FacesVerified: true, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 70, WithReferenceVideo: 42}}}}})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 701).Updates(map[string]any{"type": constant.ChannelTypeDoubaoVideo, "setting": string(setting)}).Error)
	var stored model.Channel
	require.NoError(t, model.DB.First(&stored, 701).Error)
	gate := ratio_setting.WorkBuddyRouteAllowsChannel("workbuddy", "seedance-2.5", stored.GetGroups())
	t.Logf("canonical_source_group_gate=%t groups=%v", gate, stored.GetGroups())
	require.False(t, gate, "fixture must be a route the canonical gate rejects")
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"resolution":"720p"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	legacy, legacyErr := getRandomSatisfiedChannelWithCompactFallback(c, "workbuddy", "seedance-2.5", 0, nil, "")
	t.Logf("legacy=%v error=%v", legacy, legacyErr)
	require.Nil(t, legacy)
	c.Set(VideoSubmissionContextKey, &model.VideoSubmission{ID: "review-guarded"})
	cost, err := getRandomSatisfiedChannelWithCompactFallback(c, "workbuddy", "seedance-2.5", 0, nil, "")
	require.NoError(t, err)
	if cost != nil {
		t.Logf("guarded_cost_route_selected=%d groups=%v", cost.Id, cost.GetGroups())
	}
	require.Nil(t, cost, "the cost-first path must retain the canonical source-group gate")
	face, err := SelectSeedanceCostChannel(c, "workbuddy", "seedance-2.5", nil, true)
	require.NoError(t, err)
	require.Nil(t, face, "the direct fallback selector must retain the same gate")
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 701).Update("group", "workbuddy,seedance").Error)
	face, err = SelectSeedanceCostChannel(c, "workbuddy", "seedance-2.5", nil, true)
	require.NoError(t, err)
	require.NotNil(t, face, "a channel with the canonical source group remains selectable")
}
