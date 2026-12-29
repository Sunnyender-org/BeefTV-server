package fal

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func installFamilyCatalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	raw, err := os.ReadFile("../../../../docs/runbooks/fal-h3-family-catalog.json")
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func TestFalH3FamilyRoutesAndPrices(t *testing.T) {
	installFamilyCatalog(t)
	for _, tc := range []struct {
		model, extra, path string
		cost               float64
	}{
		{ratio_setting.FalH3MaxModel, `,"seconds":"3","resolution":"768p","seed":0,"enable_safety_checker":false`, "minimax/h3-max/text-to-video", 1.4647824},
		{ratio_setting.FalH3BaseModel, `,"seconds":"5","resolution":"2k"`, "minimax/h3/text-to-video", 6.611865},
		{ratio_setting.FalH3BaseModel, `,"seconds":"5","resolution":"4k","last_frame_url":"https://8.8.8.8/end.png"`, "minimax/h3/image-to-video", 8.13768},
		{ratio_setting.FalH3BaseModel, `,"seconds":"5","resolution":"768p","reference_image_urls":["https://8.8.8.8/1.png","https://8.8.8.8/2.png","https://8.8.8.8/3.png","https://8.8.8.8/4.png","https://8.8.8.8/5.png","https://8.8.8.8/6.png"]`, "minimax/h3/reference-to-video", 3.865398},
	} {
		t.Run(tc.path+tc.extra, func(t *testing.T) {
			installFamilyCatalog(t)
			c, info := requestContext(`{"prompt":"test"` + tc.extra + `}`)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			uri, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://queue.fal.run/"+tc.path, uri)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.Unmarshal(data, &body))
			if tc.model == ratio_setting.FalH3MaxModel {
				require.Equal(t, float64(0), body["seed"])
				require.Equal(t, false, body["enable_safety_checker"])
			}
			require.InDelta(t, tc.cost, a.EstimateBilling(c, info)["billable_units"], 1e-10)
			if a.plan.ReferenceMode {
				require.Len(t, body["reference_image_urls"], 6)
				require.NotContains(t, body, "image_url")
				require.Equal(t, "adaptive", body["aspect_ratio"])
			}
			cost := a.plan.Cost
			require.NoError(t, ratio_setting.UpdateVideoCatalog(`{}`))
			require.Equal(t, cost, a.EstimateBilling(c, info)["billable_units"])
		})
	}
}

func TestFalH3FamilyRejectsUnsupportedOrAmbiguousInputs(t *testing.T) {
	installFamilyCatalog(t)
	for _, tc := range []struct{ model, extra string }{
		{ratio_setting.FalH3BaseModel, `,"seconds":3`},
		{ratio_setting.FalH3BaseModel, `,"resolution":"1080p"`},
		{ratio_setting.FalH3MaxModel, `,"resolution":"2k"`},
		{ratio_setting.FalH3BaseModel, `,"aspect_ratio":"adaptive"`},
		{ratio_setting.FalH3BaseModel, `,"reference_image_urls":["https://127.0.0.1/a.png"]`},
		{ratio_setting.FalH3BaseModel, `,"reference_image_urls":["data:audio/wav;base64,dGVzdA=="]`},
		{ratio_setting.FalH3BaseModel, `,"reference_video_urls":["data:video/mp4;base64,dGVzdA=="]`},
		{ratio_setting.FalH3BaseModel, `,"reference_image_urls":["https://8.8.8.8/a"],"first_frame_url":"https://8.8.8.8/b"`},
		{ratio_setting.FalH3BaseModel, `,"reference_image_urls":["https://8.8.8.8/a"],"image_urls":["https://8.8.8.8/b"]`},
		{ratio_setting.FalH3MaxModel, `,"reference_image_urls":["https://8.8.8.8/a"]`},
		{ratio_setting.FalH3Model, `,"reference_conditions":[]`},
		{ratio_setting.FalH3BaseModel, `,"operation":"extend"`},
	} {
		c, info := requestContext(`{"prompt":"test"` + tc.extra + `}`)
		info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
		a := &TaskAdaptor{}
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), tc.extra)
		require.Nil(t, a.EstimateBilling(c, info))
	}
}

func TestFalH3ReferenceMeasuredLimits(t *testing.T) {
	installFamilyCatalog(t)
	for _, tc := range []struct {
		video, audio float64
		ok           bool
	}{{3, 3, true}, {1.9, 3, false}, {3, 16, false}, {8, 3, false}} {
		c, info := requestContext(`{"prompt":"test","reference_video_urls":["https://8.8.8.8/a.mp4","https://8.8.8.8/b.mp4"],"reference_audio_urls":["https://8.8.8.8/a.wav"]}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BaseModel, ratio_setting.FalH3BaseModel
		c.Set("fal_h3_videos", map[string]service.ReferenceVideo{"https://8.8.8.8/a.mp4": {DurationSeconds: tc.video}, "https://8.8.8.8/b.mp4": {DurationSeconds: tc.video}})
		c.Set("fal_h3_audio", map[string]service.ReferenceAudio{"https://8.8.8.8/a.wav": {DurationSeconds: tc.audio, SizeBytes: 500}})
		err := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info)
		if tc.ok {
			require.Nil(t, err)
		} else {
			require.NotNil(t, err)
		}
	}
}

func TestFalH3BaseInlineVideoUsesMeasuredMP4(t *testing.T) {
	installFamilyCatalog(t)
	data, err := os.ReadFile("../../../../service/testdata/reference-4-seconds.mp4")
	require.NoError(t, err)
	u := "data:video/mp4;base64," + base64.StdEncoding.EncodeToString(data)
	raw, err := common.Marshal(map[string]any{"prompt": "Video 1 motion", "reference_video_urls": []string{u}})
	require.NoError(t, err)
	c, info := requestContext(string(raw))
	info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BaseModel, ratio_setting.FalH3BaseModel
	a := &TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, []string{u}, a.plan.Request.ReferenceVideoURLs)
	cache, _ := c.Get("fal_h3_videos")
	require.InDelta(t, 4.04, cache.(map[string]service.ReferenceVideo)[u].DurationSeconds, .02)
}

func TestFalH3PollingKeepsApplicationAcrossVariants(t *testing.T) {
	service.InitHttpClient()
	for _, name := range []string{Model, ratio_setting.FalH3MaxModel, ratio_setting.FalH3BaseModel} {
		app, err := modelEndpoint(name)
		require.NoError(t, err)
		paths := []string{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			if strings.HasSuffix(r.URL.Path, "/status") {
				io.WriteString(w, `{"request_id":"same-id","status":"COMPLETED"}`)
			} else {
				io.WriteString(w, `{"video":{"url":"https://v3.fal.media/ok.mp4"}}`)
			}
		}))
		resp, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "same-id", "model": name}, "")
		require.NoError(t, err)
		resp.Body.Close()
		server.Close()
		require.Equal(t, []string{"/" + app + "/requests/same-id/status", "/" + app + "/requests/same-id"}, paths)
	}
	_, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), "https://queue.fal.run", "test", map[string]any{"task_id": "same-id", "model": "minimax-h3-other"}, "")
	require.Error(t, err)
}

func TestFalH3BeefTVRoutesAndPricing(t *testing.T) {
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	catalog := `{
		"minimax-h3-beeftv": {
			"id": "minimax-h3-beeftv",
			"label": "MiniMax H3 BeefTV",
			"family": "minimax",
			"payload": "fal-h3",
			"source_group": "企业",
			"images": {"max": 9, "min": 0, "maxBytes": 31457280},
			"videos": {"max": 3, "min": 0, "maxBytes": 52428800, "maxTotalSeconds": 15},
			"audios": {"max": 3, "min": 0, "maxBytes": 15000000, "maxTotalSeconds": 15},
			"seconds": {"min": 5, "max": 10, "fallback": 5},
			"resolutions": ["768p", "480p", "1080p"],
			"ratios": ["16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"],
			"sizes": [],
			"audio": true,
			"pricing": {
				"mode": "seconds",
				"rates": {
					"1080p": {"output": 0.30, "reference_video": 0},
					"768p": {"output": 0.15, "reference_video": 0},
					"480p": {"output": 0.10, "reference_video": 0}
				},
				"reference_image": 0,
				"free_reference_images": 9,
				"min_reference_seconds": 0
			}
		}
	}`
	require.NoError(t, ratio_setting.UpdateVideoCatalog(catalog))
	require.Contains(t, (&TaskAdaptor{}).GetModelList(), ratio_setting.FalH3BeefTVModel)

	for _, tc := range []struct {
		name, extra, path, expectedRes, expectedAspect string
		cost                                           float64
		refMode                                        bool
	}{
		{"t2v", `,"seconds":"5","resolution":"768p"`, "minimax/h3/text-to-video", "768P", "16:9", 0.75, false},
		{"t2v 1080p", `,"seconds":"5","resolution":"1080p"`, "minimax/h3/text-to-video", "1080P", "16:9", 1.50, false},
		{"t2v 1080p 10s", `,"seconds":"10","resolution":"1080p"`, "minimax/h3/text-to-video", "1080P", "16:9", 3.00, false},
		{"i2v", `,"seconds":"6","resolution":"480p","first_frame_url":"https://8.8.8.8/a.png"`, "minimax/h3/image-to-video", "480P", "", 0.60, false},
		{"i2v explicit 9:16 aspect_ratio", `,"seconds":"5","resolution":"480p","aspect_ratio":"9:16","first_frame_url":"https://8.8.8.8/a.png"`, "minimax/h3/image-to-video", "480P", "9:16", 0.50, false},
		{"i2v explicit 9:16 size", `,"seconds":"5","resolution":"480p","size":"9:16","first_frame_url":"https://8.8.8.8/a.png"`, "minimax/h3/image-to-video", "480P", "9:16", 0.50, false},
		{"i2v adaptive omitted", `,"seconds":"5","resolution":"480p","aspect_ratio":"adaptive","first_frame_url":"https://8.8.8.8/a.png"`, "minimax/h3/image-to-video", "480P", "", 0.50, false},
		{"i2v two frames", `,"seconds":"5","resolution":"768p","first_frame_url":"https://8.8.8.8/a.png","last_frame_url":"https://8.8.8.8/b.png"`, "minimax/h3/image-to-video", "768P", "", 0.75, false},
		{"audio2v", `,"seconds":"5","resolution":"768p","target_audio_url":"https://8.8.8.8/a.wav"`, "minimax/h3/text-to-video", "768P", "16:9", 0.75, false},
		{"ref2v content omni", `,"seconds":"5","resolution":"768p","metadata":{"operation":"reference_to_video"},"content":[{"type":"image_url","role":"reference_image","url":"https://8.8.8.8/1.png"},{"type":"video_url","role":"reference_video","url":"https://8.8.8.8/v.mp4"},{"type":"audio_url","role":"reference_audio","url":"https://8.8.8.8/a.wav"}]}`, "minimax/h3/reference-to-video", "768P", "adaptive", 0.75, true},
		{"ref2v 1080p", `,"seconds":"5","resolution":"1080p","reference_image_urls":["https://8.8.8.8/1.png"]`, "minimax/h3/reference-to-video", "1080P", "adaptive", 1.50, true},
		{"ref2v 6 images free", `,"seconds":"5","resolution":"768p","reference_image_urls":["https://8.8.8.8/1.png","https://8.8.8.8/2.png","https://8.8.8.8/3.png","https://8.8.8.8/4.png","https://8.8.8.8/5.png","https://8.8.8.8/6.png"]`, "minimax/h3/reference-to-video", "768P", "adaptive", 0.75, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rawJSON := `{"prompt":"test"` + tc.extra
			if !strings.HasSuffix(rawJSON, "}") {
				rawJSON += `}`
			}
			c, info := requestContext(rawJSON)
			c.Set("fal_h3_videos", map[string]service.ReferenceVideo{"https://8.8.8.8/v.mp4": {DurationSeconds: 4}})
			c.Set("fal_h3_audio", map[string]service.ReferenceAudio{"https://8.8.8.8/a.wav": {DurationSeconds: 4, SizeBytes: 1024}})
			info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
			info.ChannelBaseUrl = "https://h3-gateway.example.test"
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			require.Nil(t, a.plan.InvoicePricing)
			require.Equal(t, tc.refMode, a.plan.ReferenceMode)
			uri, err := a.BuildRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://h3-gateway.example.test/"+tc.path, uri)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			data, err := io.ReadAll(reader)
			require.NoError(t, err)
			var body map[string]any
			require.NoError(t, common.Unmarshal(data, &body))
			require.Equal(t, tc.expectedRes, body["resolution"])
			if tc.expectedAspect == "" {
				require.NotContains(t, body, "aspect_ratio")
			} else {
				require.Equal(t, tc.expectedAspect, body["aspect_ratio"])
			}
			if tc.refMode {
				require.NotContains(t, body, "reference_conditions")
				require.NotEmpty(t, body["reference_image_urls"])
				if tc.name == "ref2v content omni" {
					require.Equal(t, []any{"https://8.8.8.8/v.mp4"}, body["reference_video_urls"])
					require.Equal(t, []any{"https://8.8.8.8/a.wav"}, body["reference_audio_urls"])
				}
			}
			require.InDelta(t, tc.cost, a.EstimateBilling(c, info)["billable_units"], 1e-10)
		})
	}

	for _, official := range []string{"https://queue.fal.run", "https://fal.run", "https://api.fal.ai"} {
		for _, pair := range [][2]string{
			{ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel},
			{ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BaseModel},
		} {
			c, info := requestContext(`{"prompt":"test","seconds":"5","resolution":"768p"}`)
			info.OriginModelName, info.UpstreamModelName = pair[0], pair[1]
			info.ChannelBaseUrl = official
			a := &TaskAdaptor{}
			a.Init(info)
			taskErr := a.ValidateRequestAndSetAction(c, info)
			require.NotNil(t, taskErr, official, pair)
			require.Equal(t, "invalid_channel_route", taskErr.Code)
			_, err := a.BuildRequestURL(info)
			require.Error(t, err)
			_, err = a.FetchTaskWithContext(context.Background(), official, "test", map[string]any{"task_id": "beeftv-id", "origin_model": pair[0], "model": pair[1]}, "")
			require.Error(t, err)
		}
	}

	for _, bad := range []string{`,"resolution":"2k"`, `,"resolution":"4k"`, `,"seconds":11`, `,"seconds":4`, `,"seconds":5.5`} {
		c, info := requestContext(`{"prompt":"test"` + bad + `}`)
		info.OriginModelName, info.UpstreamModelName = ratio_setting.FalH3BeefTVModel, ratio_setting.FalH3BeefTVModel
		info.ChannelBaseUrl = "https://h3-gateway.example.test"
		a := &TaskAdaptor{}
		a.Init(info)
		require.NotNil(t, a.ValidateRequestAndSetAction(c, info), bad)
	}

	service.InitHttpClient()
	paths := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/status") {
			io.WriteString(w, `{"request_id":"beeftv-id","status":"COMPLETED"}`)
		} else {
			io.WriteString(w, `{"video":{"url":"https://media.example.test/h3-selfhosted/out.mp4"}}`)
		}
	}))
	defer server.Close()
	resp, err := (&TaskAdaptor{}).FetchTaskWithContext(context.Background(), server.URL, "test", map[string]any{"task_id": "beeftv-id", "model": ratio_setting.FalH3BeefTVModel}, "")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, []string{"/minimax/h3/requests/beeftv-id/status", "/minimax/h3/requests/beeftv-id"}, paths)
}
