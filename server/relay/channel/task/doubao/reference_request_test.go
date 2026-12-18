package doubao

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestNativeSeedanceTextOrderAndExplicitZero(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.0","content":[{"type":"text","text":"before"},{"type":"image_url","image_url":{"url":"asset://owned"},"role":"reference_image"},{"type":"text","text":"after"}],"generate_audio":false,"watermark":false,"seed":0}`))
	c.Request.Header.Set("Content-Type", "application/json")
	var raw map[string]any
	require.NoError(t, relaycommon.UnmarshalVideoRequest(c, &raw))
	req := relaycommon.TaskSubmitReq{Model: "seedance-2.0", Prompt: raw["prompt"].(string)}
	body, err := (&TaskAdaptor{}).convertToRequestPayload(c, &relaycommon.RelayInfo{OriginModelName: req.Model}, &req)
	require.NoError(t, err)
	require.Len(t, body.Content, 3)
	require.Equal(t, "before", body.Content[0].Text)
	require.Equal(t, "asset://owned", body.Content[1].ImageURL.URL)
	require.Equal(t, "after", body.Content[2].Text)
	encoded, err := common.Marshal(body)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, common.Unmarshal(encoded, &out))
	require.Equal(t, false, out["generate_audio"])
	require.Equal(t, false, out["watermark"])
	require.Equal(t, float64(0), out["seed"])
}

// These JSON fixtures match canvas-media.mjs's Seedance request, starting before
// the public DTO boundary (the old metadata-only tests missed that boundary).
func TestBufflowSeedanceReferenceRequest(t *testing.T) {
	service.InitHttpClient()
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	require.NoError(t, ratio_setting.UpdateVideoCatalog("{}"))
	t.Run("legacy pricebook", testBufflowSeedanceReferenceRequest)
	spec := ratio_setting.VideoTemplate("seedance")
	spec.ID = "seedance-2.0-mini"
	spec.Label = "Mini"
	spec.Resolutions = []string{"480p", "720p"}
	spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: map[string]ratio_setting.VideoRate{
		"480p": {Output: 23.7349, Input: 14.24094}, "720p": {Output: 23.7349, Input: 14.24094},
	}}
	raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	t.Run("configured catalog", testBufflowSeedanceReferenceRequest)
}

func testBufflowSeedanceReferenceRequest(t *testing.T) {
	const person = `{"type":"image_url","image_url":{"url":"https://example.invalid/person.png"},"role":"reference_image"}`
	const scene = `{"type":"image_url","image_url":{"url":"https://example.invalid/scene.png"},"role":"reference_image"}`
	const video = `{"type":"video_url","video_url":{"url":"https://example.invalid/ref.mp4"},"role":"reference_video"}`
	const first = `{"type":"image_url","image_url":{"url":"https://example.invalid/first.png"},"role":"first_frame"}`
	const legacy = `{"type":"image_url","image_url":{"url":"https://example.invalid/legacy.png"}}`
	tests := []struct {
		name, fields, media string
		duration            int
		resolution          string
		ratio               float64
	}{
		{"person and scene", `"duration":5,"resolution":"720p","metadata":{"ratio":"16:9"},"content":[` + person + `,` + scene + `]`, person + `,` + scene, 5, "720p", 1},
		{"mixed media order", `"duration":"6","resolution":"480p","content":[` + scene + `,` + video + `,` + person + `]`, scene + `,` + video + `,` + person, 6, "480p", 0.6},
		{"first frame", `"duration":4,"content":[` + first + `]`, first, 4, "", 1},
		{"unroled image", `"duration":4,"content":[` + legacy + `]`, legacy, 4, "", 1},
		{"old metadata", `"seconds":"4","metadata":{"duration":8,"resolution":"720p","content":[` + video + `]}`, video, 4, "720p", 0.6},
		{"string metadata", `"metadata":"{\"duration\":4,\"resolution\":\"720p\"}"`, "", 4, "720p", 1},
		{"single image", `"duration":4,"image":"https://example.invalid/legacy.png"`, legacy, 4, "", 1},
		{"object image", `"duration":4,"image":{"url":"https://example.invalid/legacy.png"}`, legacy, 4, "", 1},
		{"input reference object", `"duration":4,"input_reference":{"image_url":"https://example.invalid/legacy.png"}`, legacy, 4, "", 1},
		{"first last objects", `"duration":4,"first_frame":{"url":"https://example.invalid/first.png"},"last_frame":{"url":"https://example.invalid/last.png"}`, first + `,` + `{"type":"image_url","image_url":{"url":"https://example.invalid/last.png"},"role":"last_frame"}`, 4, "", 1},
		{"reference image objects", `"duration":4,"reference_images":[{"url":"https://example.invalid/person.png"}]`, person, 4, "", 1},
		{"nested client", `"input":{"prompt":"nested cat"},"parameters":{"duration":6,"resolution":"720P","ratio":"16:9"}`, "", 6, "720p", 1},
		{"multipart resolution alias", `"duration_seconds":6,"resolution_name":"720P"`, "", 6, "720p", 1},
		{"numeric seconds", `"seconds":4,"image":{"src":"https://example.invalid/legacy.png"}`, legacy, 4, "", 1},
		{"images beat image", `"duration":4,"image":"https://example.invalid/unused.png","images":["https://example.invalid/legacy.png"]`, legacy, 4, "", 1},
		{"metadata beats legacy images", `"duration":4,"images":["https://example.invalid/unused.png"],"metadata":{"content":[` + first + `]}`, first, 4, "", 1},
		{"top overrides metadata", `"seconds":"4","duration":7,"resolution":"720p","images":["https://example.invalid/unused.png"],"metadata":{"duration":9,"resolution":"480p","content":[` + video + `]},"content":[` + person + `]`, person, 4, "720p", 1},
		{"empty top clears nested video", `"duration":4,"metadata":{"content":[` + video + `]},"content":[]`, "", 4, "", 1},
		{"empty video earns no discount", `"duration":4,"content":[{"type":"video_url","video_url":{"url":""}}]`, `{"type":"video_url","video_url":{}}`, 4, "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.0-mini","prompt":"Use the supplied references.",`+tt.fields+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0-mini", UsingGroup: "workbuddy", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			a := &TaskAdaptor{}
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			factor := 1.0
			for _, v := range a.EstimateBilling(c, info) {
				factor *= v
			}
			require.InDelta(t, tt.ratio, factor, 1e-10)
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			// Exercise the actual adapter transport against a local recording upstream.
			received := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v3/contents/generations/tasks" || r.Method != http.MethodPost {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				wire, _ := io.ReadAll(r.Body)
				received <- wire
				_, _ = io.WriteString(w, `{"id":"local-fixture-only"}`)
			}))
			t.Cleanup(upstream.Close)
			info.ChannelBaseUrl = upstream.URL
			a.Init(info)
			response, err := a.DoRequest(c, info, strings.NewReader(string(raw)))
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, response.StatusCode)
			response.Body.Close()
			raw = <-received
			var got requestPayload
			require.NoError(t, common.Unmarshal(raw, &got))
			want := "[" + tt.media
			if tt.media != "" {
				want += ","
			}
			want += `{"type":"text","text":"Use the supplied references."}]`
			media, err := common.Marshal(got.Content)
			require.NoError(t, err)
			require.JSONEq(t, want, string(media))
			require.NotNil(t, got.Duration)
			require.EqualValues(t, tt.duration, *got.Duration)
			wantResolution := tt.resolution
			if wantResolution == "" {
				if spec, ok := ratio_setting.ResolveVideoModel("seedance-2.0-mini", "workbuddy"); ok {
					wantResolution = spec.DefaultResolution()
				}
			}
			require.Equal(t, wantResolution, got.Resolution)
			require.Equal(t, "seedance-2.0-mini", got.Model)
			if tt.name == "person and scene" {
				require.Equal(t, "16:9", got.Ratio)
			}
		})
	}
}

func TestSeedanceRejectsInvalidExplicitParameters(t *testing.T) {
	for _, fields := range []string{`"content":{}`, `"content":"bad"`, `"duration":0`, `"duration":"oops"`, `"duration":4000`, `"seconds":"oops"`, `"seconds":"0"`, `"metadata":{"duration":0}`, `"resolution":"1080p"`} {
		t.Run(fields, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"seedance-2.0-mini","prompt":"cube",`+fields+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			err := (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}})
			require.NotNil(t, err)
			require.Equal(t, http.StatusBadRequest, err.StatusCode)
		})
	}
}

func TestWhatsTokenConfiguredModelsUseEveryOutgoingResolutionAndInputTier(t *testing.T) {
	old := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(old)) })
	cases := map[string]map[string]ratio_setting.VideoRate{
		"seedance-2.0-fast":           {"480p": {Output: 5.6, Input: 3.3}, "720p": {Output: 5.6, Input: 3.3}},
		"seedance-2.0-self-developed": {"720p": {Output: 7, Input: 4.3}, "1080p": {Output: 7.7, Input: 4.7}, "2k": {Output: 7.7, Input: 4.7}, "4k": {Output: 4, Input: 2.4}},
		"seedance-2.5-self-developed": {"720p": {Output: 10.7, Input: 6.4}, "1080p": {Output: 13.7, Input: 8.2}},
	}
	for id, rates := range cases {
		t.Run(id, func(t *testing.T) {
			spec := ratio_setting.VideoTemplate("seedance")
			spec.ID = id
			spec.Label = id
			spec.Resolutions = nil
			for resolution := range rates {
				spec.Resolutions = append(spec.Resolutions, resolution)
			}
			// Source table numbers are fixture rates; production sale discounts are configured separately.
			spec.Pricing = ratio_setting.VideoPricing{Mode: "tokens", Rates: rates}
			raw, err := common.Marshal(map[string]ratio_setting.VideoModelSpec{id: spec})
			require.NoError(t, err)
			require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
			a := &TaskAdaptor{}
			for resolution, rate := range rates {
				for _, withVideo := range []bool{false, true} {
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					input := map[string]any{"model": id, "prompt": "fixture", "duration": 4, "resolution": resolution}
					want := rate.Output
					if withVideo {
						input["content"] = []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/reference.mp4"}, "role": "reference_video"}}
						want = rate.Input
					}
					body, err := common.Marshal(input)
					require.NoError(t, err)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(string(body)))
					c.Request.Header.Set("Content-Type", "application/json")
					info := &relaycommon.RelayInfo{OriginModelName: id, UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
					require.Nil(t, a.ValidateRequestAndSetAction(c, info))
					factor := 1.0
					for _, v := range a.EstimateBilling(c, info) {
						factor *= v
					}
					require.InDelta(t, want, spec.Pricing.BaseTokenPrice()*factor, 1e-9)
					wire, err := a.BuildRequestBody(c, info)
					require.NoError(t, err)
					data, err := io.ReadAll(wire)
					require.NoError(t, err)
					var got requestPayload
					require.NoError(t, common.Unmarshal(data, &got))
					require.Equal(t, resolution, got.Resolution)
					require.Equal(t, id, got.Model)
					if withVideo {
						require.Equal(t, "reference_video", got.Content[0].Role)
					}
				}
			}
			_, err = a.ParseTaskResult([]byte(`{"model":"` + id + `","status":"succeeded","content":{"video_url":"https://example.invalid/out.mp4"}}`))
			require.ErrorContains(t, err, "missing billable token usage")
			draft := true
			input := map[string]any{"model": id, "prompt": "fixture", "metadata": map[string]any{"draft": draft}}
			data, err := common.Marshal(input)
			require.NoError(t, err)
			var req relaycommon.TaskSubmitReq
			require.NoError(t, common.Unmarshal(data, &req))
			body, err := a.convertToRequestPayload(nil, &relaycommon.RelayInfo{OriginModelName: id}, &req)
			require.NoError(t, err)
			_, err = body.billingRatio(id)
			require.ErrorContains(t, err, "do not yet have configured")
		})
	}
}
