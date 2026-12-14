package fal

import (
	"io"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

const styleTestImage = "data:image/png;base64,aW1hZ2U="

func TestFalH3StyleFirstFrameAliasesReachUpstream(t *testing.T) {
	installFullH3Catalog(t)
	for _, model := range ratio_setting.FalH3StyleModels() {
		for _, field := range []string{"image", "image_url", "input_image", "input_reference", "first_frame", "first_frame_url", "first_frame_image", "firstFrameUrl", "images", "image_urls"} {
			for _, nested := range []bool{false, true} {
				name := model + "/" + field
				if nested {
					name += "/metadata"
				}
				t.Run(name, func(t *testing.T) {
					var image any = styleTestImage
					if field == "images" || field == "image_urls" {
						image = []any{map[string]any{"url": styleTestImage}}
					}
					fields := map[string]any{field: image}
					request := map[string]any{"prompt": "test", "operation": "image_to_video"}
					if nested {
						request["metadata"] = fields
					} else {
						request[field] = image
					}
					raw, err := common.Marshal(request)
					require.NoError(t, err)
					c, info := requestContext(string(raw))
					info.OriginModelName, info.UpstreamModelName = model, model
					a := &TaskAdaptor{}
					a.Init(info)
					require.Nil(t, a.ValidateRequestAndSetAction(c, info))
					require.Equal(t, constant.TaskActionImage2Video, info.Action)
					reader, err := a.BuildRequestBody(c, info)
					require.NoError(t, err)
					body, err := io.ReadAll(reader)
					require.NoError(t, err)
					var sent map[string]any
					require.NoError(t, common.Unmarshal(body, &sent))
					require.Equal(t, styleTestImage, sent["image_url"])
					require.NotContains(t, sent, "metadata")
					if field != "image_url" {
						require.NotContains(t, sent, field)
					}
				})
			}
		}
	}
}

func TestFalH3StyleFirstFramesRejectConflicts(t *testing.T) {
	installFullH3Catalog(t)
	otherImage := "data:image/png;base64,b3RoZXI="
	for _, tc := range []struct {
		name   string
		fields map[string]any
		valid  bool
	}{
		{"same aliases", map[string]any{"image_url": styleTestImage, "input_reference": styleTestImage}, true},
		{"same field top level wins", map[string]any{"input_reference": styleTestImage, "metadata": map[string]any{"input_reference": otherImage}}, true},
		{"different aliases", map[string]any{"image_url": styleTestImage, "input_reference": otherImage}, false},
		{"different metadata alias", map[string]any{"image_url": styleTestImage, "metadata": map[string]any{"firstFrameUrl": otherImage}}, false},
		{"array conflicts with alias", map[string]any{"images": []any{styleTestImage}, "image": otherImage}, false},
		{"two images", map[string]any{"images": []any{styleTestImage, otherImage}}, false},
		{"invalid alias URL", map[string]any{"input_reference": "http://127.0.0.1/private.png"}, false},
		{"invalid inline image", map[string]any{"firstFrameUrl": "data:image/png;base64,invalid!"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.fields["prompt"] = "test"
			raw, err := common.Marshal(tc.fields)
			require.NoError(t, err)
			c, info := requestContext(string(raw))
			info.OriginModelName, info.UpstreamModelName = "minimax-h3-max-style-vhs", "minimax-h3-max-style-vhs"
			a := &TaskAdaptor{}
			failure := a.ValidateRequestAndSetAction(c, info)
			if tc.valid {
				require.Nil(t, failure)
				require.Equal(t, styleTestImage, a.plan.Style.ImageURL)
			} else {
				require.NotNil(t, failure)
				require.Nil(t, a.EstimateBilling(c, info), "invalid input must not produce a charge plan")
			}
		})
	}
}

func TestFalH3StyleDurationUsesCatalog(t *testing.T) {
	installFullH3Catalog(t)
	var specs map[string]ratio_setting.VideoModelSpec
	require.NoError(t, common.UnmarshalJsonStr(ratio_setting.VideoCatalogJSON(), &specs))
	for _, model := range ratio_setting.FalH3StyleModels() {
		spec := specs[model]
		spec.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 8, Default: 7}
		specs[model] = spec
	}
	raw, err := common.Marshal(specs)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
	for _, model := range ratio_setting.FalH3StyleModels() {
		for _, tc := range []struct {
			name, fields string
			seconds      float64
		}{
			{"default", ``, 7},
			{"minimum", `,"duration":5`, 5},
			{"maximum", `,"metadata":{"seconds":"8"}`, 8},
			{"below minimum", `,"seconds":4`, 0},
			{"above maximum", `,"seconds":9`, 0},
			{"provider maximum exceeds catalog", `,"metadata":{"duration":15}`, 0},
			{"fractional", `,"duration":5.5`, 0},
			{"explicit zero", `,"seconds":0`, 0},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				c, info := requestContext(`{"prompt":"test"` + tc.fields + `}`)
				info.OriginModelName, info.UpstreamModelName = model, model
				a := &TaskAdaptor{}
				failure := a.ValidateRequestAndSetAction(c, info)
				if tc.seconds == 0 {
					require.NotNil(t, failure)
					require.Nil(t, a.EstimateBilling(c, info))
					return
				}
				require.Nil(t, failure)
				reader, err := a.BuildRequestBody(c, info)
				require.NoError(t, err)
				body, err := io.ReadAll(reader)
				require.NoError(t, err)
				var sent map[string]any
				require.NoError(t, common.Unmarshal(body, &sent))
				require.Equal(t, tc.seconds, sent["duration"])
				require.InDelta(t, tc.seconds*.813768, a.EstimateBilling(c, info)["billable_units"], 1e-10)
			})
		}
	}
}

func TestFalH3StyleDurationKeepsProviderBounds(t *testing.T) {
	installFullH3Catalog(t)
	spec, ok := ratio_setting.ConfiguredVideoModel("minimax-h3-max-style-vhs")
	require.True(t, ok)
	style, ok := ratio_setting.FalH3StyleForModel(spec.ID)
	require.True(t, ok)
	for _, tc := range []struct {
		name     string
		min, max int
		seconds  float64
		valid    bool
	}{
		{"provider minimum", 1, 20, 5, true},
		{"provider maximum", 1, 20, 15, true},
		{"below provider minimum", 1, 20, 4, false},
		{"above provider maximum", 1, 20, 16, false},
		{"configured minimum", 7, 10, 7, true},
		{"below configured minimum", 7, 10, 6, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec.Seconds = &ratio_setting.VideoSeconds{Min: tc.min, Max: tc.max, Default: 7}
			_, err := buildStylePlan(map[string]any{"prompt": "test", "duration": tc.seconds}, nil, spec, style)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestFalH3StyleSharedContentFirstFrameAndPreflightRejection(t *testing.T) {
	installFullH3Catalog(t)
	model := ratio_setting.FalH3StyleModels()[0]
	for _, tc := range []struct {
		name, content string
		valid         bool
	}{
		{"first frame", `[{"type":"image_url","role":"first_frame","image_url":{"url":"` + styleTestImage + `"}}]`, true},
		{"last frame", `[{"type":"image_url","role":"last_frame","image_url":{"url":"` + styleTestImage + `"}}]`, false},
		{"generic reference", `[{"type":"image_url","role":"reference_image","image_url":{"url":"` + styleTestImage + `"}}]`, false},
		{"video", `[{"type":"video_url","role":"reference_video","video_url":{"url":"https://media.example.invalid/x.mp4"}}]`, false},
		{"two frames", `[{"type":"image_url","role":"first_frame","image_url":{"url":"` + styleTestImage + `"}},{"type":"image_url","role":"first_frame","image_url":{"url":"` + styleTestImage + `"}}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(`{"prompt":"test","content":` + tc.content + `}`)
			info.OriginModelName, info.UpstreamModelName = model, model
			a := &TaskAdaptor{}
			a.Init(info)
			apiErr := a.ValidateRequestAndSetAction(c, info)
			if !tc.valid {
				require.NotNil(t, apiErr)
				return
			}
			require.Nil(t, apiErr)
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			var sent map[string]any
			require.NoError(t, common.Unmarshal(body, &sent))
			require.Equal(t, styleTestImage, sent["image_url"])
			require.NotContains(t, sent, "content")
		})
	}
}

func installSelfContainedH3AndStyleCatalog(t *testing.T) {
	t.Helper()
	previous := ratio_setting.VideoCatalogJSON()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateVideoCatalog(previous)) })
	base := ratio_setting.VideoTemplate(ratio_setting.PayloadFalH3)
	base.ID = ratio_setting.FalH3BaseModel
	base.Seconds = &ratio_setting.VideoSeconds{Min: 5, Max: 15, Default: 5}
	base.Resolutions = []string{"768p"}
	base.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4", "adaptive"}
	base.Images.Max = 6
	base.Pricing = ratio_setting.VideoPricing{
		Mode:                "seconds",
		FreeReferenceImages: 5,
		ReferenceImage:      0.05,
		Rates:               map[string]ratio_setting.VideoRate{"768p": {Output: 0.2441304}},
	}
	specs := map[string]ratio_setting.VideoModelSpec{
		ratio_setting.FalH3BaseModel: base,
	}
	for _, model := range ratio_setting.FalH3StyleModels() {
		s := base
		style, _ := ratio_setting.FalH3StyleForModel(model)
		s.ID = model
		s.Label = style.Label
		s.Images.Max = 1
		s.Videos = ratio_setting.VideoReferenceLimits{}
		s.Audios = ratio_setting.VideoReferenceLimits{}
		s.Ratios = []string{"16:9", "9:16", "1:1", "21:9", "4:3", "3:4"}
		s.Pricing = ratio_setting.VideoPricing{Mode: "seconds", Rates: map[string]ratio_setting.VideoRate{"768p": {Output: 0.813768}}}
		specs[model] = s
	}
	raw, err := common.Marshal(specs)
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateVideoCatalog(string(raw)))
}

func TestFalH3AspectRatioHonorsRatioAndSize(t *testing.T) {
	installSelfContainedH3AndStyleCatalog(t)
	styleModel := ratio_setting.FalH3StyleModels()[0]
	for _, tc := range []struct {
		name, body, want string
	}{
		{"style ratio 9:16", `{"prompt":"portrait scene","ratio":"9:16"}`, "9:16"},
		{"style empty aspect_ratio falls back to ratio", `{"prompt":"portrait scene","aspect_ratio":"","ratio":"9:16"}`, "9:16"},
		{"style empty aspect_ratio falls back to size", `{"prompt":"portrait scene","aspect_ratio":"   ","size":"720x1280"}`, "9:16"},
		{"style size ratio literal", `{"prompt":"portrait scene","size":"9:16"}`, "9:16"},
		{"style size pixel portrait", `{"prompt":"portrait scene","size":"720x1280"}`, "9:16"},
		{"style explicit aspect_ratio beats size", `{"prompt":"portrait scene","aspect_ratio":"9:16","size":"1280x720"}`, "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(tc.body)
			info.OriginModelName, info.UpstreamModelName = styleModel, styleModel
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			var sent map[string]any
			require.NoError(t, common.Unmarshal(body, &sent))
			require.Equal(t, tc.want, sent["aspect_ratio"])
		})
	}
	for _, tc := range []struct {
		name, model, body, want string
	}{
		{"h3 t2v size ratio literal", ratio_setting.FalH3BaseModel, `{"prompt":"portrait scene","size":"9:16"}`, "9:16"},
		{"h3 t2v size pixel portrait", ratio_setting.FalH3BaseModel, `{"prompt":"portrait scene","size":"720x1280"}`, "9:16"},
		{"h3 reference size pixel portrait", ratio_setting.FalH3BaseModel, `{"prompt":"portrait scene","size":"1080x1920","reference_image_urls":["` + styleTestImage + `"]}`, "9:16"},
		{"h3 reference size ratio literal", ratio_setting.FalH3BaseModel, `{"prompt":"portrait scene","size":"9:16","reference_image_urls":["` + styleTestImage + `"]}`, "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, info := requestContext(tc.body)
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			reader, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			body, err := io.ReadAll(reader)
			require.NoError(t, err)
			var sent map[string]any
			require.NoError(t, common.Unmarshal(body, &sent))
			require.Equal(t, tc.want, sent["aspect_ratio"])
		})
	}
}
