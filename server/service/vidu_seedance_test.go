package service

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestViduSeedancePreference(t *testing.T) {
	for name, mapped := range map[string]string{
		"seedance-2.5-flash": "viduq3.1-drama-fast", "seedance-2.5": "viduq3.1-drama-std",
		"seedance-2.0": "viduq3-drama-std", "seedance-2.0-fast": "viduq3-drama-fast", "seedance-2.0-mini": "viduq3-drama-mini",
	} {
		t.Run(name, func(t *testing.T) {
			setupCompactChannelSelectTest(t, true)
			seedWandPreferenceRoutes(t, name)
			seedCompactChannelSelectTestChannel(t, 501, "企业", name, 60, true)
			settings := fmt.Sprintf(`{"seedance_routes":{"%s":{"prices_cny":{"720p":{"without_reference_video":70,"with_reference_video":42}}}}}`, name)
			mapping := fmt.Sprintf(`{"%s":"%s"}`, name, mapped)
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 501).Updates(map[string]any{"type": constant.ChannelTypeDoubaoVideo, "base_url": "https://api.vidu.cn/ent", "setting": settings, "model_mapping": mapping}).Error)
			model.InitChannelCache()
			ch, err := model.CacheGetChannel(501)
			require.NoError(t, err)
			for _, tc := range []struct {
				extra, market string
				excluded      []int
				want          bool
			}{
				{"", "enterprise", nil, true},
				{`,"content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.org/img.jpg"}}]`, "enterprise", nil, true},
				{`,"content":[{"type":"image_url","image_url":{"url":"asset://account"}}]`, "enterprise", nil, false},
				{`,"draft":true`, "enterprise", nil, false},
				{`,"callback_url":"https://example.org/callback"`, "enterprise", nil, false},
				{"", "domestic", nil, false}, {"", "enterprise", []int{501}, false},
			} {
				c := newTestGinContext()
				c.Set("token_site_scope", tc.market)
				c.Set(VideoSubmissionContextKey, &model.VideoSubmission{ID: "test"})
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(fmt.Sprintf(`{"model":"%s","resolution":"720p","duration":4,"prompt":"crane"%s}`, name, tc.extra)))
				c.Request.Header.Set("Content-Type", "application/json")
				selected, err := getRandomSatisfiedChannelWithCompactFallback(c, "企业", name, 0, tc.excluded, "")
				require.NoError(t, err)
				require.NotNil(t, selected)
				require.Equal(t, tc.want, selected.Id == 501, tc)
				if tc.extra == "" && tc.excluded != nil && (name == "seedance-2.0" || name == "seedance-2.5") {
					require.Equal(t, 486, selected.Id)
				}
			}
			bad := *ch
			bad.ModelMapping = common.GetPointer(fmt.Sprintf(`{"%s":"viduq3-drama-unknown"}`, name))
			_, _, ok := SeedanceChannelRoute(&bad, name)
			require.False(t, ok)
			if name == "seedance-2.5-flash" {
				c := newTestGinContext()
				c.Set("token_site_scope", model.WalletMarketEnterprise)
				c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"seedance-2.5-flash","resolution":"1080p","duration":4,"prompt":"crane"}`))
				c.Request.Header.Set("Content-Type", "application/json")
				require.False(t, VideoChannelAllowsRequest(c, "企业", name, ch))
				other, err := SelectSeedanceCostChannel(c, "企业", name, nil, false)
				require.NoError(t, err)
				require.NotNil(t, other)
				require.Equal(t, 486, other.Id)
			}
		})
	}
}
