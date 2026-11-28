package relay

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestGetTaskAdaptorSupportsTokenHubKlingVideo(t *testing.T) {
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeTencent)))
	require.NotNil(t, adaptor)
	require.Equal(t, "tokenhub-kling", adaptor.GetChannelName())
	require.ElementsMatch(t, []string{"kling-video-v3"}, adaptor.GetModelList())
	_, cancellable := adaptor.(interface {
		FetchTaskWithContext(context.Context, string, string, map[string]any, string) (*http.Response, error)
	})
	require.True(t, cancellable, "the polling scheduler rejects an adaptor without cancellation")
}

func TestValidateCatalogVideoTokenHubKlingChecks(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate(ratio_setting.PayloadTokenHubKling)
	s.ID, s.Label = "kling-video-v3", "TokenHub 可灵视频"
	s.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 1.2}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	info := &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: ratio_setting.TokenHubKlingSourceGroup}
	// The omitted resolution falls back to the catalog's first entry, and the
	// protocol range is what the catalog carries.
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":5}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":3,"resolution":"720p"}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":15,"resolution":"720p","aspect_ratio":"16:9"}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"720p","generate_audio":false}`))
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":16,"resolution":"720p"}`), "duration must be between 3 and 15 seconds")
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"1080p"}`), "video resolution is not supported")
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"720p","aspect_ratio":"21:9"}`), "video ratio is not supported")

	// A first frame makes it image-to-video: the protocol carries no aspect_ratio
	// there, so a ratio must neither be validated nor fail the request.
	frame := `{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"}`
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"720p","aspect_ratio":"21:9","content":[`+frame+`]}`))
	reference := `{"type":"image_url","image_url":{"url":"https://example.invalid/ref.png"},"role":"reference_image"}`
	require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"8","resolution":"720p","aspect_ratio":"21:9","metadata":{"operation":"image_to_video"},"content":[`+reference+`]}`))
	// The frame limit is enforced from the decoded request, not from the raw map,
	// so the legacy "images" array cannot slip past it.
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"720p","images":["https://example.invalid/a.png","https://example.invalid/b.png"]}`), "too many reference images: got 2, maximum is 1")
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"720p","images":["https://example.invalid/a.png"]}`))
}
