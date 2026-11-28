package service

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestWhatsTokenVariantsFallBackBeforeSubmit(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.0"
	spec.Label = spec.ID
	spec.SourceGroup = "seedance"
	spec.Resolutions = []string{"480p", "720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 46, Input: 28}, "720p": {Output: 46, Input: 28}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	for _, cached := range []bool{false, true} {
		t.Run(map[bool]string{false: "db", true: "cache"}[cached], func(t *testing.T) {
			setupCompactChannelSelectTest(t, cached)
			for _, route := range []struct {
				id, priority int
				upstream     string
			}{{701, 40, "seedance-2.0-proxy"}, {702, 30, "seedance-2.0-self-developed"}, {703, 20, "seedance-2.0-aicc"}} {
				seedCompactChannelSelectTestChannel(t, route.id, "seedance", spec.ID, int64(route.priority), true)
				ch, err := model.GetChannelById(route.id, true)
				require.NoError(t, err)
				ch.Type = constant.ChannelTypeDoubaoVideo
				host := "https://www.whatstoken.ai"
				ch.BaseURL = &host
				mapping, err := common.Marshal(map[string]string{spec.ID: route.upstream})
				require.NoError(t, err)
				s := string(mapping)
				ch.ModelMapping = &s
				require.NoError(t, ch.Save())
			}
			if cached {
				model.InitChannelCache()
			}
			for _, tc := range []struct {
				fields string
				want   int
			}{
				{`"resolution":"720p","generate_audio":false`, 702},
				{`"resolution":"480p","generate_audio":false`, 703},
				{`"metadata":{"resolution":"480p","generate_audio":false}`, 703},
				{`"resolution":"720p","generate_audio":true`, 701},
				{`"resolution":"720p","generate_audio":false,"metadata":{"generate_audio":true}`, 702},
				{`"generate_audio":false`, 703},
			} {
				c := newTestGinContext()
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.0","prompt":"portrait",`+tc.fields+`}`))
				c.Request.Header.Set("Content-Type", "application/json")
				ch, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{Ctx: c, TokenGroup: "seedance", ModelName: spec.ID})
				require.NoError(t, err)
				require.NotNil(t, ch)
				require.Equal(t, tc.want, ch.Id, tc.fields)
			}
		})
	}
}

func TestUnifiedSeedancePriorityAndVolcengineFallback(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	for _, cached := range []bool{false, true} {
		for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
			t.Run(fmt.Sprintf("%s/cache=%v", name, cached), func(t *testing.T) {
				setupCompactChannelSelectTest(t, cached)
				spec := ratio_setting.VideoTemplate("seedance")
				spec.ID, spec.Label, spec.SourceGroup = name, name, "seedance"
				spec.Resolutions = []string{"720p", "480p"}
				spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}, "480p": {Output: 46, Input: 28}}}
				raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{name: spec})
				require.NoError(t, err)
				require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
				upstream := "seedance-2.0-self-developed"
				if name == "seedance-2.5" {
					upstream = name
				}
				for _, route := range []struct {
					id             int
					priority       int64
					host, upstream string
				}{
					{429, 40, "https://www.whatstoken.ai", upstream},
					{415, -10, "https://ark.cn-beijing.volces.com", "doubao-seedance-2-0-260128"},
				} {
					seedCompactChannelSelectTestChannel(t, route.id, "seedance", name, route.priority, true)
					ch, err := model.GetChannelById(route.id, true)
					require.NoError(t, err)
					mapping, err := common.Marshal(map[string]string{name: route.upstream})
					require.NoError(t, err)
					mapped := string(mapping)
					ch.Type, ch.BaseURL, ch.ModelMapping = constant.ChannelTypeDoubaoVideo, &route.host, &mapped
					require.NoError(t, ch.Save())
				}
				if cached {
					model.InitChannelCache()
				}
				c := newTestGinContext()
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+name+`","resolution":"720p","content":[{"type":"image_url","image_url":{"url":"https://example.com/person.jpg"}}]}`))
				c.Request.Header.Set("Content-Type", "application/json")
				param := &RetryParam{Ctx: c, TokenGroup: "seedance", ModelName: name}
				ch, _, err := CacheGetRandomSatisfiedChannel(param)
				require.NoError(t, err)
				require.NotNil(t, ch)
				require.Equal(t, 429, ch.Id)
				ExcludeChannelForRequest(c, 429)
				ch, _, err = CacheGetRandomSatisfiedChannel(param)
				require.NoError(t, err)
				require.NotNil(t, ch)
				require.Equal(t, 415, ch.Id, "reference images do not prohibit the owner-approved last-resort fallback")
			})
		}
	}
}
