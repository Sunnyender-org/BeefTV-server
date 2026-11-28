package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestLegacyPortraitSelectionAllowsOfficialFallbackButRejectsOtherFamilies(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.0-portrait", "Seedance 2.0 真人素材版"
	s.Resolutions = []string{"720p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 69, Input: 42}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "db", true: "cache"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			for _, route := range []struct {
				id             int
				priority       int64
				host, upstream string
			}{
				{810, -10, "https://ark.cn-beijing.volces.com", "doubao-seedance-2-0-260128"},
				{811, 90, "https://www.whatstoken.ai", "seedance-2.0-mini"},
				{812, 80, "https://www.whatstoken.ai", "seedance-2.5"},
				{813, 10, "https://www.whatstoken.ai", "seedance-2.0-self-developed"},
			} {
				seedCompactChannelSelectTestChannel(t, route.id, "seedance", s.ID, route.priority, true)
				ch, err := model.GetChannelById(route.id, true)
				require.NoError(t, err)
				ch.Type, ch.BaseURL = constant.ChannelTypeDoubaoVideo, &route.host
				mapping, err := common.Marshal(map[string]string{s.ID: route.upstream})
				require.NoError(t, err)
				text := string(mapping)
				ch.ModelMapping = &text
				require.NoError(t, ch.Save())
			}
			if cached {
				model.InitChannelCache()
			}
			for _, resolution := range []string{"720p", "480p"} {
				c := newTestGinContext()
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+s.ID+`","prompt":"portrait","resolution":"`+resolution+`","generate_audio":false}`))
				c.Request.Header.Set("Content-Type", "application/json")
				ch, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "seedance", ModelName: s.ID})
				if resolution == "720p" {
					require.NoError(t, err)
					require.NotNil(t, ch)
					require.Equal(t, 813, ch.Id)
				} else {
					require.NoError(t, err)
					require.NotNil(t, ch)
					require.Equal(t, 810, ch.Id, "legacy IDs also permit the approved final official fallback")
				}
			}
		})
	}
}

func TestPortraitWithoutOwnCatalogCannotBorrowStandardPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog(`{}`))
	base := "https://www.whatstoken.ai"
	mapping := `{"seedance-2.0-portrait":"seedance-2.0-self-developed"}`
	channel := &model.Channel{Type: constant.ChannelTypeDoubaoVideo, BaseURL: &base, ModelMapping: &mapping}
	c := newTestGinContext()
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.0-portrait","prompt":"portrait","resolution":"720p"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	require.False(t, whatsTokenVideoAllowsRequest(c, "seedance", "seedance-2.0-portrait", channel))
}
