package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateCatalogVideoDurationExplainsRange(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID = "hint-mini"
	s.Label = "Mini"
	s.Resolutions = []string{"480p"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 1, Input: 1}}}
	raw, _ := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	info := &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "workbuddy"}
	err := catalogVideoRequest(t, info, `{"duration":3,"resolution":"480p"}`)
	require.EqualError(t, err, "duration must be between 4 and 15 seconds")
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p"}`))
}

func TestValidateCatalogVideoDefaultsAndAudioLimits(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })

	mini := ratio_setting.VideoTemplate("seedance")
	mini.ID = "seedance-2.0-mini"
	mini.Label = "Mini"
	mini.Resolutions = []string{"480p", "720p"}
	mini.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 30 * 1024 * 1024, MaxTotalSeconds: 15}
	mini.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 1, Input: 1}, "720p": {Output: 1, Input: 1}}}

	self := ratio_setting.VideoTemplate("seedance")
	self.ID = "seedance-2.0-self-developed"
	self.Label = "Seedance 2.0"
	self.Resolutions = []string{"720p", "1080p", "2k", "4k"}
	self.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}, "2k": {Output: 46.995102, Input: 28.685322}, "4k": {Output: 24.41304, Input: 14.647824},
	}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{mini.ID: mini, self.ID: self})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	miniInfo := &relaycommon.RelayInfo{OriginModelName: mini.ID, UsingGroup: "workbuddy"}
	require.NoError(t, catalogVideoRequest(t, miniInfo, `{"duration":4}`))
	require.EqualError(t, catalogVideoRequest(t, miniInfo, `{"duration":4,"content":[{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}]}`), "reference audio requires an image or video")
	require.NoError(t, catalogVideoRequest(t, miniInfo, `{"duration":4,"content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"},"role":"reference_image"},{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}]}`))
	require.EqualError(t, catalogVideoRequest(t, miniInfo, `{"duration":4,"content":[`+
		`{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"}},`+
		`{"type":"audio_url","audio_url":{"url":"https://example.invalid/b.mp3"}},`+
		`{"type":"audio_url","audio_url":{"url":"https://example.invalid/c.mp3"}},`+
		`{"type":"audio_url","audio_url":{"url":"https://example.invalid/d.mp3"}}]}`), "too many reference audios: got 4, maximum is 3")

	selfInfo := &relaycommon.RelayInfo{OriginModelName: self.ID, UsingGroup: "seedance"}
	require.NoError(t, catalogVideoRequest(t, selfInfo, `{"duration":4}`))
	require.EqualError(t, catalogVideoRequest(t, selfInfo, `{"duration":4,"resolution":"480p"}`), "video resolution is not supported")
	require.EqualError(t, catalogVideoRequest(t, selfInfo, `{"duration":4,"content":[{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}]}`), "reference audios are not supported by this model")

	mapped := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: self.ID}}
	require.NoError(t, catalogVideoRequest(t, mapped, `{"duration":4}`))
	require.EqualError(t, catalogVideoRequest(t, mapped, `{"duration":4,"resolution":"480p"}`), "video resolution is not supported")
}

func TestValidateCatalogVideoDurationUsesWinningFieldOnly(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "seedance-2.5-self-developed", "Seedance 2.5"
	s.Resolutions = []string{"720p", "1080p"}
	s.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 30, Default: -1, Auto: true}
	s.AudioOnly = true
	s.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	s.OutputFormats = []string{"mp4", "mov"}
	s.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	s.Audios = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 30}
	s.Images = ratio_setting.VideoReferenceLimits{Max: 30, MaxBytes: 30 * 1024 * 1024}
	s.Videos = ratio_setting.VideoReferenceLimits{Max: 10, MaxBytes: 200 * 1024 * 1024, MaxTotalSeconds: 30}
	s.FrameRatioAdaptive = true
	s.Unsupported = []string{"seed", "camera_fixed", "frames"}
	s.WebSearch = true
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 65.304882, Input: 39.060864}, "1080p": {Output: 83.614662, Input: 50.046732}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	info := &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "seedance"}
	require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"5","duration":99,"metadata":{"duration":99},"resolution":"720p"}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":-1,"resolution":"720p"}`))
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":31,"resolution":"720p"}`), "duration must be between 4 and 30 seconds")
	audio := `{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}`
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"content":[`+audio+`]}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":-1,"ratio":"adaptive","metadata":{"omni_reference_task_type":"edit","output_format":"mov"},"content":[{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]}`))
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"ratio":"16:9","metadata":{"omni_reference_task_type":"edit"},"content":[{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]}`), "edit requires")
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"ratio":"16:9","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"},"role":"first_frame"}]}`), "this frame task requires ratio adaptive")
	require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"5","aspect_ratio":"16:9","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"},"role":"first_frame"}]}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"-1","aspect_ratio":"16:9","metadata":{"operation":"inpaint"},"content":[{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]}`))
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"seconds":"8","metadata":{"operation":"inpaint"},"content":[{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]}`), "edit requires")
	for _, mixed := range []string{
		`{"duration":4,"ratio":"adaptive","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"},{"type":"image_url","image_url":{"url":"https://example.invalid/ref.png"},"role":"reference_image"}]}`,
		`{"duration":4,"ratio":"adaptive","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"},{"type":"image_url","image_url":{"url":"https://example.invalid/ref.png"}}]}`,
		`{"duration":4,"ratio":"adaptive","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"},{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]}`,
		`{"duration":4,"ratio":"adaptive","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/last.png"},"role":"last_frame"},{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}]}`,
	} {
		require.EqualError(t, catalogVideoRequest(t, info, mixed), "first/last frame content cannot be mixed with reference media content", mixed)
	}
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"metadata":{"seed":1}}`), "seed is not supported")
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"mystery":true}`), "unsupported video parameter")

	two := ratio_setting.VideoTemplate("seedance")
	two.ID, two.Label = "seedance-2.0-self-developed", "Seedance 2.0"
	two.Resolutions = []string{"720p", "1080p"}
	two.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 15, Default: 4, Auto: true}
	two.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	two.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	two.Unsupported = []string{"seed", "camera_fixed", "frames"}
	two.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 42.72282, Input: 26.244018}, "1080p": {Output: 46.995102, Input: 28.685322}}}
	raw, err = common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s, two.ID: two})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	require.EqualError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"content":[{"type":"audio_url","audio_url":{"url":"https://example.invalid/a.mp3"},"role":"reference_audio"}]}`), "reference audio requires an image or video")
	overflow := `{"type":"image_url","image_url":{"url":"https://example.invalid/x.png"},"role":"reference_image"}`
	many := overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow + "," + overflow
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"content":null,"metadata":{"content":[`+many+`]}}`))
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"content":[],"metadata":{"content":[`+many+`]}}`))
	require.EqualError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"images":["https://example.invalid/1.png","https://example.invalid/2.png","https://example.invalid/3.png","https://example.invalid/4.png","https://example.invalid/5.png","https://example.invalid/6.png","https://example.invalid/7.png","https://example.invalid/8.png","https://example.invalid/9.png","https://example.invalid/10.png"]}`), "too many reference images: got 10, maximum is 9")
	require.EqualError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"content":[`+
		`{"type":"video_url","video_url":{"url":"https://example.invalid/1.mp4"}},`+
		`{"type":"video_url","video_url":{"url":"https://example.invalid/2.mp4"}},`+
		`{"type":"video_url","video_url":{"url":"https://example.invalid/3.mp4"}},`+
		`{"type":"video_url","video_url":{"url":"https://example.invalid/4.mp4"}}]}`), "too many reference videos: got 4, maximum is 3")
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"image":"https://example.invalid/legacy.png","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"},"role":"reference_image"}]}`))
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"image":{"url":"https://example.invalid/legacy.png"}}`))
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"reference_images":[{"url":"https://example.invalid/a.png"}]}`))
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"firstFrameUrl":"https://example.invalid/first.png","lastFrameUrl":"https://example.invalid/last.png"}`))
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"frame_images":[{"image_url":{"url":"https://example.invalid/a.png"},"frame_type":"first_frame"}]}`))
	require.EqualError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"metadata":{"model":"seedance-2.5-self-developed"}}`), "metadata.model is not supported")
	require.NoError(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"metadata":{"draft":false,"service_tier":"default"}}`))
	require.ErrorContains(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"metadata":{"draft":true}}`), "do not yet have configured")
	require.ErrorContains(t, catalogVideoRequest(t, &relaycommon.RelayInfo{OriginModelName: two.ID, UsingGroup: "seedance"}, `{"duration":4,"metadata":{"service_tier":"flex"}}`), "do not yet have configured")

	s.Resolutions = []string{"720p", "480p", "1080p"}
	s.Pricing.Rates["480p"] = ratio_setting.VideoRate{Output: 70, Input: 42}
	raw, err = common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s, two.ID: two})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"draft":true}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","metadata":{"draft":true}}`))
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"720p","metadata":{"draft":true}}`), "draft mode requires 480p resolution")
}

// The request-count contract (relay.validateRequestedVideoCount) reads n before
// this validator runs, so the catalog must accept the top-level field instead of
// refusing it as an unknown parameter. A nested copy stays a client mistake on
// every route, including ones that never run the count contract.
func TestValidateCatalogVideoAcceptsTopLevelCount(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	s := ratio_setting.VideoTemplate("seedance")
	s.ID, s.Label = "count-mini", "Count Mini"
	s.Resolutions = []string{"480p"}
	s.Ratios = []string{"16:9", "9:16"}
	s.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 1, Input: 1}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{s.ID: s})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	info := &relaycommon.RelayInfo{OriginModelName: s.ID, UsingGroup: "workbuddy"}
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p"}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","n":1}`))
	require.EqualError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","metadata":{"n":2}}`), "n must be declared at the top level")
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","mystery":true}`), "unsupported video parameter")

	// A caller's own vocabulary is accepted and ignored, while a name we cannot
	// place still fails: silent acceptance of a typo would change the video.
	for _, body := range []string{
		`{"duration":4,"resolution":"480p","style":"anime","negative_prompt":"blur","guidance_scale":7}`,
		`{"duration":4,"resolution":"480p","num_frames":96,"webhook_url":"https://caller.test/hook"}`,
		`{"duration":4,"resolution":"480p","metadata":{"quality_level":"high"}}`,
	} {
		require.NoError(t, catalogVideoRequest(t, info, body), body)
	}
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":5,"resolution":"480p","resoluton":"720p"}`), "unsupported video parameter resoluton")

	// aspect_ratio is honoured, not ignored: an unsupported value still fails.
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","aspect_ratio":"16:9"}`))
	require.ErrorContains(t, catalogVideoRequest(t, info, `{"duration":4,"resolution":"480p","aspect_ratio":"21:9"}`), "video ratio is not supported")
}

func catalogVideoRequest(t *testing.T, info *relaycommon.RelayInfo, body string) error {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	_, ok := relaycommon.RequestVideoModel(c, info)
	require.True(t, ok)
	return validateCatalogVideoRequest(c, info)
}

func TestSeedanceCanonicalAdmissionAcceptsBeefTVReferenceAliases(t *testing.T) {
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.5"
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"720p": {Output: 70}}}
	for _, key := range []string{"reference_videos", "reference_audios", "video_urls", "audio_urls"} {
		t.Run(key, func(t *testing.T) {
			raw := map[string]any{"model": "seedance-2.5", "prompt": "portrait", "duration": 4, "resolution": "720p", key: []any{"https://example.com/ref.mp4"}}
			eff, err := relaycommon.ParseSeedanceEffective(raw)
			require.NoError(t, err)
			require.Len(t, eff.Items, 1)
			require.NoError(t, validateSeedanceTokenRequestShape(spec, raw), "canonical validation must admit the alias that selection and the adapter support")
		})
	}
}

func TestValidateVideoReferenceCountsPreservesImageMinAndChecksVideoAudioMin(t *testing.T) {
	spec := ratio_setting.VideoModelSpec{
		Images: ratio_setting.VideoReferenceLimits{Min: 1, Max: 9},
		Videos: ratio_setting.VideoReferenceLimits{Min: 1, Max: 3},
		Audios: ratio_setting.VideoReferenceLimits{Min: 0, Max: 0},
	}
	// Images.Min is intentionally not enforced by validateVideoReferenceCounts so text-to-video remains valid.
	require.NoError(t, validateVideoReferenceCounts(spec, 0, 1, 0))
	require.EqualError(t, validateVideoReferenceCounts(spec, 10, 1, 0), "too many reference images: got 10, maximum is 9")
	require.EqualError(t, validateVideoReferenceCounts(spec, 0, 0, 0), "not enough reference videos: got 0, minimum is 1")
	require.EqualError(t, validateVideoReferenceCounts(spec, 0, 4, 0), "too many reference videos: got 4, maximum is 3")
	require.EqualError(t, validateVideoReferenceCounts(spec, 0, 1, 1), "reference audios are not supported by this model")

	noImages := ratio_setting.VideoModelSpec{Images: ratio_setting.VideoReferenceLimits{Max: 0}}
	require.EqualError(t, validateMaxReferenceCount("images", 1, noImages.Images), "reference images are not supported by this model")
}

func TestSeedance20FastAcceptsEditAndExtendWithoutForcingFrameRatioAdaptive(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	fast := ratio_setting.VideoTemplate("seedance")
	fast.ID, fast.Label = "seedance-2.0-fast", "Seedance 2.0 Fast"
	fast.Resolutions = []string{"480p", "720p"}
	fast.Ratios = []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "adaptive"}
	fast.Seconds = &ratio_setting.VideoSeconds{Min: 4, Max: 15, Default: 4, Auto: true}
	fast.Audios = ratio_setting.VideoReferenceLimits{Max: 3, MaxBytes: 15 * 1024 * 1024, MaxTotalSeconds: 15}
	fast.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	fast.FrameRatioAdaptive = false
	fast.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{"480p": {Output: 30, Input: 18}, "720p": {Output: 30, Input: 18}}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{fast.ID: fast})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))

	info := &relaycommon.RelayInfo{OriginModelName: fast.ID, UsingGroup: "seedance"}
	refVideo := `[{"type":"video_url","video_url":{"url":"https://example.invalid/v.mp4"},"role":"reference_video"}]`
	for _, op := range []string{"edit", "inpaint", "replace_element", "style_transfer"} {
		require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"-1","aspect_ratio":"16:9","operation":"`+op+`","content":`+refVideo+`}`), op)
		require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"-1","operation":"`+op+`","content":`+refVideo+`}`), op+" omitted ratio")
	}
	require.NoError(t, catalogVideoRequest(t, info, `{"seconds":"5","aspect_ratio":"16:9","operation":"extend","content":`+refVideo+`}`))
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit","content":`+refVideo+`}`))
	// First-frame i2v on 2.0-fast still allows explicit fixed portrait ratio.
	require.NoError(t, catalogVideoRequest(t, info, `{"duration":5,"ratio":"9:16","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/a.png"},"role":"first_frame"}]}`))
}
