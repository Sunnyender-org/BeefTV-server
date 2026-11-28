package service

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func seedWandPreferenceRoutes(t *testing.T, name string) {
	t.Helper()
	seedCompactChannelSelectTestChannel(t, 415, "企业", name, -10, true)
	seedCompactChannelSelectTestChannel(t, 486, "企业", name, 50, true)
	settings, err := common.Marshal(dto.ChannelSettings{SeedanceRoutes: map[string]dto.SeedanceRouteSettings{name: {FacesVerified: true, PricesCNY: map[string]dto.SeedanceRoutePrice{"720p": {WithoutReferenceVideo: 46, WithReferenceVideo: 28}}}}})
	require.NoError(t, err)
	oldMapping, err := common.Marshal(map[string]string{name: name})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 415).Updates(map[string]any{"type": constant.ChannelTypeDoubaoVideo, "setting": string(settings), "model_mapping": string(oldMapping)}).Error)
	mapping, err := common.Marshal(map[string]string{name: rc.WandVideoMapping(name)})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 486).Updates(map[string]any{"type": constant.ChannelTypeTencent, "model_mapping": string(mapping)}).Error)
}

// Exercise the ordinary distributor with a durable submission, not a pinned
// channel: this is the path the fixed-provider acceptance previously skipped.
func TestWandPreferenceBeforeNativeCostSelection(t *testing.T) {
	for _, cached := range []bool{false, true} {
		for _, name := range []string{"seedance-2.0", "seedance-2.5"} {
			for _, preferred := range []int{486, 487} {
				t.Run(fmt.Sprintf("%s/cache=%v/preferred=%d", name, cached, preferred), func(t *testing.T) {
					setupCompactChannelSelectTest(t, cached)
					seedWandPreferenceRoutes(t, name)
					if preferred == 487 {
						seedCompactChannelSelectTestChannel(t, 487, "企业", name, 60, true)
						mapping, err := common.Marshal(map[string]string{name: rc.WandVideoMapping(name)})
						require.NoError(t, err)
						require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 487).Updates(map[string]any{"type": constant.ChannelTypeTencent, "model_mapping": string(mapping)}).Error)
					}
					if cached {
						model.InitChannelCache()
					}
					c := newTestGinContext()
					c.Set("token_site_scope", model.WalletMarketEnterprise)
					c.Set(VideoSubmissionContextKey, &model.VideoSubmission{ID: "unfixed-local-test"})
					c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+name+`","prompt":"A wooden cube rotates","resolution":"720p","duration":4}`))
					c.Request.Header.Set("Content-Type", "application/json")
					selected, err := getRandomSatisfiedChannelWithCompactFallback(c, "企业", name, 0, nil, "")
					require.NoError(t, err)
					require.NotNil(t, selected)
					require.Equal(t, preferred, selected.Id)
					_, pinned := c.Get("specific_channel_id")
					require.False(t, pinned)
				})
			}
		}

	}
}

func TestWandPreferenceKeepsExistingRoutingConstraints(t *testing.T) {
	cases := []struct {
		name, model, market, fields, path string
		excluded                          []int
		faces, pinned                     bool
		mutate                            func(t *testing.T)
		want                              int
	}{
		{name: "compatible", want: 486},
		{name: "excluded", excluded: []int{486}, want: 415},
		{name: "reference-video", fields: `,"content":[{"type":"video_url","video_url":{"url":"https://example.test/ref.mp4"}}]`, want: 415},
		{name: "ark-only-control", fields: `,"camera_fixed":false`, want: 415},
		{name: "domestic", market: "domestic", want: 415},
		{name: "global", market: "global", want: 415},
		{name: "fast", model: "seedance-2.0-fast", want: 415},
		{name: "mini", model: "seedance-2.0-mini", want: 415},
		{name: "face-retry-remains-native", faces: true, want: 415},
		{name: "pinned", pinned: true},
		{name: "remix", path: "/v1/videos/task_test/remix"},
		{name: "disabled", want: 415, mutate: func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 486).Update("status", common.ChannelStatusManuallyDisabled).Error)
		}},
		{name: "cooling", want: 415, mutate: func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 486).Update("cooldown_until", time.Now().Unix()+60).Error)
		}},
		{name: "disabled-ability", want: 415, mutate: func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 486).Update("enabled", false).Error)
		}},
		{name: "different-group", want: 415, mutate: func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", 486).Update("group", "other").Error)
		}},
		{name: "wrong-mapping", want: 415, mutate: func(t *testing.T) {
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 486).Update("model_mapping", `{"seedance-2.0":"vod/wand-vega-video/1.5-pro"}`).Error)
		}},
		{name: "higher-priority-wand", want: 487, mutate: func(t *testing.T) {
			seedCompactChannelSelectTestChannel(t, 487, "企业", "seedance-2.0", 60, true)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 487).Updates(map[string]any{"type": constant.ChannelTypeTencent, "model_mapping": `{"seedance-2.0":"vod/wand-vega-video/1.0-pro"}`}).Error)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupCompactChannelSelectTest(t, false)
			name := tc.model
			if name == "" {
				name = "seedance-2.0"
			}
			seedWandPreferenceRoutes(t, name)
			if tc.mutate != nil {
				tc.mutate(t)
			}
			market := tc.market
			if market == "" {
				market = model.WalletMarketEnterprise
			}
			path := tc.path
			if path == "" {
				path = "/v1/videos"
			}
			c := newTestGinContext()
			c.Set("token_site_scope", market)
			if tc.pinned {
				c.Set("specific_channel_id", 415)
			}
			c.Request = httptest.NewRequest("POST", path, strings.NewReader(`{"model":"`+name+`","resolution":"720p","duration":4`+tc.fields+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			selected, err := SelectSeedanceCostChannel(c, "企业", name, tc.excluded, tc.faces)
			require.NoError(t, err)
			if tc.want == 0 {
				require.Nil(t, selected)
			} else {
				require.NotNil(t, selected)
				require.Equal(t, tc.want, selected.Id)
			}
		})
	}
}
