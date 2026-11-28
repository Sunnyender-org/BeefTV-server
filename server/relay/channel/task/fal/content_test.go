package fal

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestCanonicalH3ContentReachesSupplierWire(t *testing.T) {
	installFullH3Catalog(t)
	service.InitHttpClient()
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	for _, tc := range []struct {
		name, model, extra, path string
		want                     map[string]any
	}{
		{"max middle", ratio_setting.FalH3MaxModel, `"resolution":"768","metadata":{"operation":"image_to_video","middle_frame_time":2.5},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/start.png"},{"type":"image_url","role":"middle_frame","url":"https://8.8.8.8/mid.png"},{"type":"image_url","role":"last_frame","url":"https://8.8.8.8/end.png"}]`, "/reference-to-video", map[string]any{"image_url": "https://8.8.8.8/start.png", "middle_image_url": "https://8.8.8.8/mid.png", "end_image_url": "https://8.8.8.8/end.png", "middle_frame_time": 2.5, "resolution": "768P"}},
		{"ordered refs", ratio_setting.FalH3MaxModel, `"metadata":{"operation":"reference_to_video"},"content":[{"type":"audio_url","role":"reference_audio","url":"https://8.8.8.8/a.wav"},{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/ref.png"},{"type":"video_url","role":"reference_video","url":"https://8.8.8.8/v.mp4"}]`, "/reference-to-video", map[string]any{"reference_conditions": []any{map[string]any{"type": "audio", "url": "https://8.8.8.8/a.wav"}, map[string]any{"type": "image", "url": "https://8.8.8.8/ref.png"}, map[string]any{"type": "video", "url": "https://8.8.8.8/v.mp4"}}}},
		{"frame target audio", ratio_setting.FalH3MaxModel, `"metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/start.png"},{"type":"audio_url","role":"reference_audio","url":"https://8.8.8.8/a.wav"}]`, "/image-to-video", map[string]any{"image_url": "https://8.8.8.8/start.png", "target_audio_url": "https://8.8.8.8/a.wav"}},
		{"two implicit frames with target audio", ratio_setting.FalH3MaxModel, `"metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/start.png"},{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/end.png"},{"type":"audio_url","role":"reference_audio","url":"https://8.8.8.8/a.wav"}]`, "/image-to-video", map[string]any{"image_url": "https://8.8.8.8/start.png", "end_image_url": "https://8.8.8.8/end.png", "target_audio_url": "https://8.8.8.8/a.wav"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(`{"prompt":"canonical test","seconds":"5","seed":0,"enable_safety_checker":false,` + tc.extra + `}`)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			c.Set("fal_h3_videos", map[string]service.ReferenceVideo{"https://8.8.8.8/v.mp4": {DurationSeconds: 2}})
			c.Set("fal_h3_audio", map[string]service.ReferenceAudio{"https://8.8.8.8/a.wav": {DurationSeconds: 2, SizeBytes: 500}})
			a := &TaskAdaptor{}
			a.Init(info)
			// Build the same plan used by admission without the external invoice-access probe.
			plan, err := buildPlan(c, info)
			require.NoError(t, err)
			a.plan = plan
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			calls := 0
			var got map[string]any
			client.Transport = falResponseTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.True(t, strings.HasSuffix(r.URL.Path, tc.path))
				require.NoError(t, common.DecodeJson(r.Body, &got))
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"request_id":"local-only"}`))}, nil
			})
			response, err := a.DoRequest(c, info, body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())
			require.Equal(t, 1, calls)
			for k, want := range tc.want {
				require.Equal(t, want, got[k], k)
			}
			require.Equal(t, float64(0), got["seed"])
			require.Equal(t, false, got["enable_safety_checker"])
			require.NotContains(t, got, "content")
		})
	}
}

func TestCanonicalH3StylesAndUnsupportedContentRejectBeforeCreate(t *testing.T) {
	installFullH3Catalog(t)
	var vhs string
	for _, id := range ratio_setting.FalH3StyleModels() {
		style, _ := ratio_setting.FalH3StyleForModel(id)
		if style.Slug == "vhs" {
			vhs = id
		}
	}
	require.NotEmpty(t, vhs)
	c, info := requestContext(`{"prompt":"vhs","seconds":"5","resolution":"768","seed":0,"damage_level":"heavy","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a.png"}]}`)
	info.OriginModelName, info.UpstreamModelName = vhs, vhs
	a := &TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.DecodeJson(body, &got))
	require.Equal(t, "heavy", got["damage_level"])
	require.Equal(t, float64(0), got["seed"])
	require.Equal(t, "https://8.8.8.8/a.png", got["image_url"])
	for _, extra := range []string{
		`"metadata":{"operation":"text_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a"}]`,
		`"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a"},{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/b"}]`,
		`"metadata":{"operation":"image_to_video"},"content":[{"type":"video_url","role":"reference_video","url":"https://8.8.8.8/v.mp4"}]`,
		`"first_frame_url":"https://8.8.8.8/a","content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a"}]`,
		`"metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a"},{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/b"}]`,
		`"metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://8.8.8.8/a"},{"type":"image_url","url":"https://8.8.8.8/b"}]`,
		`"metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"last_frame","url":"https://8.8.8.8/a"},{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/b"}]`,
	} {
		c, info := requestContext(`{"prompt":"reject",` + extra + `}`)
		a := &TaskAdaptor{}
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info))
		require.Nil(t, a.plan)
	}
	cStyleTwo, infoStyleTwo := requestContext(`{"prompt":"vhs","seconds":"5","resolution":"768","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/a.png"},{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/b.png"}]}`)
	infoStyleTwo.OriginModelName, infoStyleTwo.UpstreamModelName = vhs, vhs
	require.NotNil(t, (&TaskAdaptor{}).ValidateRequestAndSetAction(cStyleTwo, infoStyleTwo))
}

func TestCanonicalH3DefaultImageRoleMatchesNativePlanAndBilling(t *testing.T) {
	installFullH3Catalog(t)
	service.InitHttpClient()
	client := service.GetHttpClient()
	previous := client.Transport
	t.Cleanup(func() { client.Transport = previous })
	for _, model := range []string{ratio_setting.FalH3BaseModel, ratio_setting.FalH3MaxModel} {
		for _, tc := range []struct {
			name, role, controls string
			reference            bool
		}{
			{"legacy unlabeled image", "", "", false},
			{"explicit reference role", `,"role":"reference_image"`, "", true},
			{"explicit reference operation", "", `,"metadata":{"operation":"reference_to_video"}`, true},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				body := `{"prompt":"default role","seconds":"5","resolution":"768p","content":[{"type":"image_url","image_url":{"url":"https://8.8.8.8/image.png"}` + tc.role + `}]` + tc.controls + `}`
				c, info := requestContext(body)
				info.OriginModelName, info.UpstreamModelName = model, model
				plan, err := buildPlan(c, info)
				require.NoError(t, err)
				require.Equal(t, tc.reference, plan.ReferenceMode)
				require.Equal(t, tc.reference && model == ratio_setting.FalH3MaxModel, plan.InvoicePricing != nil)

				// The established native request is the pricing authority for each mode.
				native := `,"first_frame_url":"https://8.8.8.8/image.png"`
				if tc.reference {
					native = `,"reference_image_urls":["https://8.8.8.8/image.png"]`
					if model == ratio_setting.FalH3MaxModel {
						native = `,"reference_conditions":[{"type":"image","url":"https://8.8.8.8/image.png"}]`
					}
				}
				nativeContext, nativeInfo := requestContext(`{"prompt":"native control","seconds":"5","resolution":"768p"` + native + `}`)
				nativeInfo.OriginModelName, nativeInfo.UpstreamModelName = model, model
				nativePlan, err := buildPlan(nativeContext, nativeInfo)
				require.NoError(t, err)
				require.InDelta(t, nativePlan.Cost, plan.Cost, 1e-12)

				a := &TaskAdaptor{plan: plan}
				a.Init(info)
				require.InDelta(t, nativePlan.Cost, a.EstimateBilling(c, info)["billable_units"], 1e-12)
				mode := "/image-to-video"
				if tc.reference {
					mode = "/reference-to-video"
				}
				uri, err := a.BuildRequestURL(info)
				require.NoError(t, err)
				require.True(t, strings.HasSuffix(uri, mode), uri)
				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				var got map[string]any
				calls := 0
				client.Transport = falResponseTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					require.True(t, strings.HasSuffix(r.URL.Path, mode), r.URL.Path)
					require.NoError(t, common.DecodeJson(r.Body, &got))
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"request_id":"local-default-role"}`))}, nil
				})
				response, err := a.DoRequest(c, info, reader)
				require.NoError(t, err)
				require.NoError(t, response.Body.Close())
				require.Equal(t, 1, calls)
				if tc.reference {
					require.NotContains(t, got, "image_url")
					if model == ratio_setting.FalH3BaseModel {
						require.Equal(t, []any{"https://8.8.8.8/image.png"}, got["reference_image_urls"])
					} else {
						require.Equal(t, []any{map[string]any{"type": "image", "url": "https://8.8.8.8/image.png"}}, got["reference_conditions"])
						require.InDelta(t, 50.8605, plan.Cost, 1e-10, "reference mode retains invoice reservation")
					}
				} else {
					require.Equal(t, "https://8.8.8.8/image.png", got["image_url"])
					require.NotContains(t, got, "reference_image_urls")
					require.NotContains(t, got, "reference_conditions")
				}
			})
		}
	}
}
