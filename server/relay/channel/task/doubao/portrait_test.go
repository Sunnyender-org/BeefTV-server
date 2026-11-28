package doubao

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPortraitMappedRequestRetainsPaidPrice(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	for _, tc := range []struct {
		public, upstream string
		output, input    float64
	}{
		{"seedance-2.0-portrait", "seedance-2.0-self-developed", 69, 42},
		{"seedance-2.5-portrait", "seedance-2.5", 105, 63},
	} {
		s := ratio_setting.VideoTemplate("seedance")
		s.ID, s.Label, s.Resolutions = tc.public, tc.public, []string{"720p"}
		s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: tc.output, Input: tc.input}}}
		raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+tc.public+`","prompt":"portrait","duration":5,"resolution":"720p","generate_audio":false}`))
		c.Request.Header.Set("Content-Type", "application/json")
		info := &relaycommon.RelayInfo{OriginModelName: tc.public, UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
		a := &TaskAdaptor{baseURL: "https://www.whatstoken.ai"}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info), "first validation precedes mapping")
		info.IsModelMapped, info.UpstreamModelName = true, tc.upstream
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		factor := 1.0
		for _, ratio := range a.EstimateBilling(c, info) {
			factor *= ratio
		}
		require.InDelta(t, tc.output, s.Pricing.BaseTokenPrice()*factor, 1e-9)
		wire, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		body, err := io.ReadAll(wire)
		require.NoError(t, err)
		var payload requestPayload
		require.NoError(t, common.Unmarshal(body, &payload))
		require.Equal(t, tc.upstream, payload.Model)
		require.Equal(t, tc.public, info.OriginModelName)
		require.NotNil(t, payload.GenerateAudio)
		require.False(t, bool(*payload.GenerateAudio))
		a.baseURL = "https://ark.cn-beijing.volces.com"
		_, err = a.BuildRequestBody(c, info)
		require.ErrorContains(t, err, "compatible supplier")
		a.baseURL = "https://www.whatstoken.ai"
		info.UpstreamModelName = "seedance-2.0-mini"
		_, err = a.BuildRequestBody(c, info)
		require.ErrorContains(t, err, "compatible supplier")
	}
}

func TestLegacyPortraitOfficialFallbackBuildAndPriceGuard(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	for _, tc := range []struct{ public, upstream string }{
		{"seedance-2.0-portrait", "doubao-seedance-2-0-260128"},
		{"seedance-2.5-portrait", "doubao-seedance-2-5-260628"},
	} {
		s := ratio_setting.VideoTemplate("seedance")
		s.ID, s.Label, s.Resolutions = tc.public, tc.public, []string{"720p"}
		s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 46, Input: 28}}}
		raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+tc.public+`","prompt":"two adults","duration":4,"resolution":"720p","generate_audio":false}`))
		c.Request.Header.Set("Content-Type", "application/json")
		info := &relaycommon.RelayInfo{OriginModelName: tc.public, UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
		a := &TaskAdaptor{baseURL: "https://ark.cn-beijing.volces.com"}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		info.IsModelMapped, info.UpstreamModelName = true, tc.upstream
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		body, err := io.ReadAll(reader)
		require.NoError(t, err)
		var payload requestPayload
		require.NoError(t, common.Unmarshal(body, &payload))
		require.Equal(t, tc.upstream, payload.Model)
		require.Equal(t, tc.public, info.OriginModelName)
		require.False(t, bool(*payload.GenerateAudio))
		info.UpstreamModelName = "doubao-seedance-2-0-mini-260615"
		_, err = a.BuildRequestBody(c, info)
		require.ErrorContains(t, err, "compatible supplier")
		info.UpstreamModelName = tc.upstream
		require.NoError(t, ratio_setting.UpdateVideoCatalog(`{}`))
		// A request already admitted keeps its frozen billing snapshot. A new
		// request must fail without its own configured price.
		fresh, _ := gin.CreateTestContext(httptest.NewRecorder())
		fresh.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"`+tc.public+`","prompt":"test","resolution":"720p"}`))
		fresh.Request.Header.Set("Content-Type", "application/json")
		freshInfo := &relaycommon.RelayInfo{OriginModelName: tc.public, UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
		require.NotNil(t, a.ValidateRequestAndSetAction(fresh, freshInfo))
	}
}
