package laoli

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"testing"
)

func fixtureSpec(t *testing.T, mid string) ratio_setting.VideoModelSpec {
	t.Helper()
	base := ratio_setting.VideoTemplate("seedance")
	base.ID = mid
	spec, err := Spec(base, &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{"seedance-2.0": {"720p": .99, "1080p": 2.48}, "seedance-2.5": {"480p": .70, "720p": 1.51}}}, false)
	require.NoError(t, err)
	return spec
}
func TestMappingPreservesReferenceOrderAndChargesOnlyOutput(t *testing.T) {
	for _, tc := range []struct {
		mid, res, up string
		rate         float64
	}{{"seedance-2.0", "720p", "sd-native-full-2.0", .99}, {"seedance-2.0", "1080p", "sd-native-full-2.0", 2.48}, {"seedance-2.5", "480p", "sd-native-full-2.5", .70}, {"seedance-2.5", "720p", "sd-native-full-2.5", 1.51}} {
		t.Run(tc.mid+tc.res, func(t *testing.T) {
			raw := map[string]any{"prompt": "person turns", "seconds": "4", "resolution": tc.res, "metadata": map[string]any{"content": []any{
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.jpg"}, "role": "reference_image"},
				map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/v.mp4", "duration_seconds": 999}},
				map[string]any{"type": "audio_url", "audio_url": map[string]any{"url": "https://example.test/a.mp3"}},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.jpg"}},
			}}}
			calls := 0
			p, err := Prepare(context.Background(), raw, fixtureSpec(t, tc.mid), func(context.Context, string, string) (MediaFacts, error) {
				calls++
				return MediaFacts{DurationSeconds: 5.1, SizeBytes: 100}, nil
			})
			require.NoError(t, err)
			require.InDelta(t, 4*tc.rate, p.Cost, 1e-9)
			require.Equal(t, 3, calls)
			b, err := p.Body(tc.up)
			require.NoError(t, err)
			var got Request
			require.NoError(t, common.Unmarshal(b, &got))
			require.Equal(t, tc.up, got.Model)
			require.Len(t, got.References, 4)
			require.Equal(t, "image", got.References[0].Type)
			require.Equal(t, "video", got.References[1].Type)
			require.Equal(t, "audio", got.References[2].Type)
			require.Equal(t, got.References[0], got.References[3])
			require.InDelta(t, 5.1, *got.References[1].DurationSeconds, 1e-9)
			_, err = p.Body("sd-native-full-" + map[string]string{"seedance-2.0": "2.5", "seedance-2.5": "2.0"}[tc.mid])
			require.Error(t, err)
		})
	}
}
func TestUnsupportedRequestsCannotEnterLaoli(t *testing.T) {
	for _, input := range []string{`{"resolution":"480p"}`, `{"resolution":"4k"}`, `{"seconds":-1}`, `{"seconds":0}`, `{"seconds":16}`, `{"seconds":4.5}`, `{"generate_audio":false}`, `{"watermark":true}`, `{"seed":0}`, `{"metadata":{"seed":0}}`, `{"metadata":"{\"seed\":0}"}`, `{"omni_reference_task_type":"edit"}`, `{"ratio":"adaptive"}`, `{"return_last_frame":true}`, `{"content":[{"type":"image_url","image_url":{"url":"https://example.test/a.jpg"},"role":"first_frame"}]}`} {
		t.Run(input, func(t *testing.T) {
			var raw map[string]any
			require.NoError(t, common.UnmarshalJsonStr(input, &raw))
			raw["prompt"] = "cup"
			_, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.0"), nil)
			require.Error(t, err)
		})
	}
}
func TestReferenceValidationFailsClosed(t *testing.T) {
	raw := map[string]any{"prompt": "cup", "content": []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/v.mp4"}}}}
	for _, facts := range []MediaFacts{{DurationSeconds: 1, SizeBytes: 100}, {DurationSeconds: 16, SizeBytes: 100}, {DurationSeconds: 3, SizeBytes: 101 << 20}, {DurationSeconds: 3, SizeBytes: 0}} {
		_, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.0"), func(context.Context, string, string) (MediaFacts, error) { return facts, nil })
		require.Error(t, err)
	}
	_, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.0"), func(context.Context, string, string) (MediaFacts, error) {
		return MediaFacts{}, errors.New("invalid media")
	})
	require.ErrorContains(t, err, "invalid media")
}
func TestEnterprisePricesNeverFallBackToRetail(t *testing.T) {
	base := ratio_setting.VideoTemplate("seedance")
	base.ID = "seedance-2.0"
	settings := &dto.LaoliVideoSettings{Prices: map[string]map[string]float64{base.ID: {"720p": .99}}}
	_, err := Spec(base, settings, true)
	require.Error(t, err)
	settings.EnterprisePrices = map[string]map[string]float64{base.ID: {"720p": 1.23}}
	spec, err := Spec(base, settings, true)
	require.NoError(t, err)
	require.Equal(t, 1.23, spec.Pricing.Rates["720p"].Output)
}

func TestBeefTVReferenceAliasesKeepRoles(t *testing.T) {
	raw := map[string]any{"prompt": "portrait", "duration": 4, "aspect_ratio": "16:9", "generate_audio": true, "reference_image_urls": []any{"https://example.test/person.jpg"}, "reference_videos": []any{"https://example.test/v.mp4"}, "reference_audios": []any{"https://example.test/a.mp3"}}
	p, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.5"), func(context.Context, string, string) (MediaFacts, error) {
		return MediaFacts{DurationSeconds: 4, SizeBytes: 100}, nil
	})
	require.NoError(t, err)
	require.Len(t, p.Request.References, 3)
	require.Equal(t, "image", p.Request.References[0].Type)
	require.Equal(t, "video", p.Request.References[1].Type)
	require.Equal(t, "audio", p.Request.References[2].Type)
	for alias, canonical := range map[string]string{"image_urls": "reference_image_urls", "video_urls": "reference_videos", "audio_urls": "reference_audios"} {
		raw[alias] = raw[canonical]
		delete(raw, canonical)
	}
	p, err = Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.5"), func(context.Context, string, string) (MediaFacts, error) {
		return MediaFacts{DurationSeconds: 4, SizeBytes: 100}, nil
	})
	require.NoError(t, err, "the ordinary BeefTV grouped shape must also remain available on the old route")
	require.Len(t, p.Request.References, 3)
	require.Equal(t, "image", p.Request.References[0].Type)
	require.Equal(t, "video", p.Request.References[1].Type)
	require.Equal(t, "audio", p.Request.References[2].Type)
	raw["image_url"] = "https://example.test/first.jpg"
	_, err = Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.5"), nil)
	require.Error(t, err, "first-frame semantics cannot be changed into reference mode")
}

func TestCanonicalLaoliOperationKeepsExistingReferenceOnlyContract(t *testing.T) {
	for _, mid := range []string{"seedance-2.0", "seedance-2.5"} {
		raw := map[string]any{"prompt": "reference", "seconds": "5", "metadata": map[string]any{"operation": "image_to_video", "generate_audio": true, "watermark": false}, "content": []any{map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example.invalid/ref.png"}}}}
		p, err := Prepare(context.Background(), raw, fixtureSpec(t, mid), func(context.Context, string, string) (MediaFacts, error) { return MediaFacts{SizeBytes: 100}, nil })
		require.NoError(t, err)
		wire, err := p.Body(map[string]string{"seedance-2.0": "sd-native-full-2.0", "seedance-2.5": "sd-native-full-2.5"}[mid])
		require.NoError(t, err)
		var got Request
		require.NoError(t, common.Unmarshal(wire, &got))
		require.Equal(t, 5, got.Seconds)
		require.Equal(t, "reference", got.References[0].Role)
		require.Equal(t, "https://example.invalid/ref.png", got.References[0].Source)
		// No provider capability is invented: explicit frame roles and edit still fail.
		for _, role := range []string{"first_frame", "last_frame"} {
			raw["content"] = []any{map[string]any{"type": "image_url", "role": role, "image_url": map[string]any{"url": "https://example.invalid/frame.png"}}}
			_, err = Prepare(context.Background(), raw, fixtureSpec(t, mid), nil)
			require.Error(t, err)
		}
	}
}

func TestLaoliDerivesAspectRatioFromSizeAndRejectsEdit(t *testing.T) {
	for _, size := range []string{"9:16", "720x1280", "1080x1920"} {
		raw := map[string]any{"prompt": "portrait", "seconds": "4", "size": size}
		p, err := Prepare(context.Background(), raw, fixtureSpec(t, "seedance-2.0"), nil)
		require.NoError(t, err, size)
		require.Equal(t, "9:16", p.Request.AspectRatio, size)
	}
	spec := fixtureSpec(t, "seedance-2.5")
	spec.TaskTypes = []string{"auto", "reference", "edit", "extend"}
	for _, op := range []string{"edit", "inpaint", "extend"} {
		raw := map[string]any{
			"prompt":    "edit clip",
			"seconds":   "-1",
			"operation": op,
			"content":   []any{map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.test/v.mp4"}}},
		}
		_, err := Prepare(context.Background(), raw, spec, func(context.Context, string, string) (MediaFacts, error) {
			return MediaFacts{DurationSeconds: 5, SizeBytes: 100}, nil
		})
		require.Error(t, err, op)
	}
	// Normalized edit task type with adaptive ratio must surface the edit-rejection message rather than ratio error.
	editRaw := map[string]any{
		"prompt":                   "edit clip",
		"seconds":                  "4",
		"ratio":                    "adaptive",
		"omni_reference_task_type": "edit",
		"content":                  []any{map[string]any{"type": "video_url", "role": "reference_video", "video_url": map[string]any{"url": "https://example.test/v.mp4"}}},
	}
	_, err := Prepare(context.Background(), editRaw, spec, func(context.Context, string, string) (MediaFacts, error) {
		return MediaFacts{DurationSeconds: 5, SizeBytes: 100}, nil
	})
	require.ErrorContains(t, err, "not editing or extension")
}
