package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/laoli"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLaoliPriorityFallsBackByRequestCapabilities(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	catalog := map[string]ratio_setting.VideoModelSpec{}
	for _, mid := range []string{"seedance-2.0", "seedance-2.5"} {
		s := ratio_setting.VideoTemplate("seedance")
		s.ID = mid
		s.Label = mid
		s.SourceGroup = "seedance"
		s.Resolutions = []string{"720p", "480p", "1080p"}
		s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "480p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}}
		catalog[mid] = s
	}
	b, err := common.Marshal(catalog)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(b)))
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "cache"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			for _, mid := range []string{"seedance-2.0", "seedance-2.5"} {
				id := 55
				if mid == "seedance-2.5" {
					id = 155
				}
				seedCompactChannelSelectTestChannel(t, id, "seedance", mid, 20, true)
				ch, err := model.GetChannelById(id, true)
				require.NoError(t, err)
				ch.Type = constant.ChannelTypeSora
				ch.SetSetting(dto.ChannelSettings{LaoliVideo: &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{mid: {"720p": .99}}}})
				require.NoError(t, ch.Save())
				seedCompactChannelSelectTestChannel(t, id-1, "seedance", mid, 10, true)
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", id-1).Update("type", constant.ChannelTypeDoubaoVideo).Error)
			}
			if cached {
				model.InitChannelCache()
			}
			for _, tc := range []struct {
				mid, fields string
				want        int
			}{{"seedance-2.0", `"resolution":"720p"`, 55}, {"seedance-2.0", `"resolution":"480p"`, 54}, {"seedance-2.0", `"generate_audio":false`, 54}, {"seedance-2.0", `"metadata":{"seed":0}`, 54}, {"seedance-2.5", `"resolution":"1080p"`, 154}, {"seedance-2.5", `"seconds":-1`, 154}, {"seedance-2.5", `"resolution":"720p"`, 155}} {
				c := newTestGinContext()
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+tc.mid+`","prompt":"cup",`+tc.fields+`}`))
				c.Request.Header.Set("Content-Type", "application/json")
				selected, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "seedance", ModelName: tc.mid})
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, tc.want, selected.Id, tc.fields)
			}
		})
	}
}
func TestLaoliTerminalBillingRetainsSecondDetails(t *testing.T) {
	details := map[string]any{"billing_mode": "video_seconds", "output_seconds": 4, "output_price_cny": .99, "provider": "laoli"}
	task := &model.Task{PrivateData: model.TaskPrivateData{BillingContext: &model.TaskBillingContext{PricebookID: "laoli_video_channel", VideoSecondBilling: details}}}
	require.Equal(t, details, taskBillingOther(task, 1980000)["video_second_billing"])
}

func TestLaoliMeasuredMediaEligibilityReusesFacts(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	base := ratio_setting.VideoTemplate("seedance")
	base.ID = "seedance-2.0"
	base.Label = base.ID
	base.SourceGroup = "seedance"
	base.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "1080p": {Output: 51, Input: 31}}}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{base.ID: base})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
	ch := &model.Channel{Type: constant.ChannelTypeSora}
	ch.SetSetting(dto.ChannelSettings{LaoliVideo: &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{base.ID: {"720p": .99}}}})
	for _, size := range []int64{50 << 20, 150 << 20} {
		c := newTestGinContext()
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.0","prompt":"cup","resolution":"720p","reference_videos":["https://unreachable.invalid/video.mp4"]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("laoli_reference_facts", map[string]laoliReferenceFact{"video\nhttps://unreachable.invalid/video.mp4": {facts: laoli.MediaFacts{DurationSeconds: 5, SizeBytes: size}}})
		require.Equal(t, size <= 100<<20, VideoChannelAllowsRequest(c, "seedance", base.ID, ch))
		facts, err := LaoliReferenceProbe(c)(c.Request.Context(), "video", "https://unreachable.invalid/video.mp4")
		require.NoError(t, err)
		require.Equal(t, size, facts.SizeBytes)
	}
}
func TestLaoliLifecycleKeepsTokenIsolationAndNeverCancelsUpstream(t *testing.T) {
	truncate(t)
	seedUser(t, 81, 10000)
	seedToken(t, 81, 81, "laoli-lifecycle", 10000)
	task := makeTask(81, 81, 1980000, 81, BillingSourceWallet, 0)
	task.TaskID = "task_laoli_lifecycle"
	task.Platform = constant.TaskPlatform("55")
	task.Properties = model.Properties{OriginModelName: "seedance-2.0", VideoProvider: "laoli"}
	require.NoError(t, model.DB.Create(task).Error)
	require.True(t, DenySeedanceVideoAccess(task, 82, false, nil))
	require.False(t, DenySeedanceVideoAccess(task, 81, false, nil))
	page, err := ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 81, TokenID: 81})
	require.Nil(t, err)
	require.Len(t, page.Tasks, 1)
	_, err = DeleteOwnedSeedanceVideo(context.Background(), 81, 81, task.TaskID, nil, false)
	require.NotNil(t, err)
	require.Equal(t, 409, err.Status)
	require.Equal(t, 10000, getUserQuota(t, 81))
	require.NoError(t, model.DB.Model(task).Update("status", model.TaskStatusSuccess).Error)
	hidden, err := DeleteOwnedSeedanceVideo(context.Background(), 81, 81, task.TaskID, nil, false)
	require.Nil(t, err)
	require.True(t, hidden.ResultHidden())
	require.True(t, DenySeedanceVideoAccess(hidden, 81, false, nil))
	page, err = ListOwnedSeedanceVideos(context.Background(), SeedanceVideoListQuery{UserID: 81, TokenID: 81})
	require.Nil(t, err)
	require.Empty(t, page.Tasks)
}

func TestLaoliEnterprisePriorityDoesNotRequireDomesticGroup(t *testing.T) {
	oldCatalog, oldEnterprise := ratio_setting.VideoCatalogJSON(), ratio_setting.EnterpriseCNYPricebookJSON()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldEnterprise))
	})
	mid := "seedance-2.5"
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID, spec.Label, spec.SourceGroup = mid, mid, "seedance"
	spec.Resolutions = []string{"720p", "480p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 70, Input: 42}, "480p": {Output: 70, Input: 42}}}
	data, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{mid: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(data)))
	data, err = common.Marshal(map[string]ratio_setting.EnterpriseCNYModelPrice{mid: {VideoPricing: &spec.Pricing}})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(string(data)))
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "database", true: "cache"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			for _, id := range []int{417, 415} {
				priority, kind := int64(10), constant.ChannelTypeDoubaoVideo
				if id == 417 {
					priority, kind = 20, constant.ChannelTypeSora
				}
				seedCompactChannelSelectTestChannel(t, id, "企业", mid, priority, true)
				ch, err := model.GetChannelById(id, true)
				require.NoError(t, err)
				ch.Type = kind
				if id == 417 {
					ch.SetSetting(dto.ChannelSettings{LaoliVideo: &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{mid: {"480p": .7}}, EnterprisePrices: map[string]map[string]float64{mid: {"480p": .7}}}})
				}
				require.NoError(t, ch.Save())
			}
			if cached {
				model.InitChannelCache()
			}
			c := newTestGinContext()
			c.Set("token_site_scope", model.WalletMarketEnterprise)
			c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5","prompt":"cup","duration":4,"resolution":"480p"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			selected, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "企业", ModelName: mid})
			require.NoError(t, err)
			require.NotNil(t, selected)
			require.Equal(t, 417, selected.Id)
			c.Set("token_site_scope", model.WalletMarketDomestic)
			require.False(t, VideoChannelAllowsRequest(c, "企业", mid, selected), "enterprise routing must not broaden domestic eligibility")
		})
	}
}
