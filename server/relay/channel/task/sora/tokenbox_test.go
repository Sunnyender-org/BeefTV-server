package sora

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
)

func TestTokenBoxDerivesRatioFromSize(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	for _, tc := range []struct {
		name, size, wantRes, wantRatio string
	}{
		{"pixel 720x1280", "720x1280", "720p", "9:16"},
		{"pixel 1080x1920", "1080x1920", "1080p", "9:16"},
		{"ratio literal 9:16", "9:16", "720p", "9:16"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "portrait", "seconds": "4", "size": tc.size}
			p, err := prepareTokenBoxRequest(context.Background(), raw, price, nil)
			require.NoError(t, err)
			var out map[string]any
			require.NoError(t, common.Unmarshal(p.body, &out))
			require.Equal(t, tc.wantRes, out["resolution"])
			meta := out["metadata"].(map[string]any)
			require.Equal(t, tc.wantRatio, meta["ratio"])
		})
	}
}

func TestTokenBoxPriceAndForwardedPayload(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	for _, tc := range []struct {
		resolution string
		ref        bool
		cost       float64
	}{
		// With a reference video every second (4 output + 5 input) bills at the with-video rate.
		{"720p", false, 4.752}, {"1080p", false, 11.904}, {"720p", true, 3.24}, {"1080p", true, 5.4},
	} {
		t.Run(tc.resolution+map[bool]string{false: "-text", true: "-reference"}[tc.ref], func(t *testing.T) {
			raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "seconds": "4", "resolution": tc.resolution, "metadata": map[string]any{"generate_audio": false, "seed": float64(0)}}
			if tc.ref {
				raw["metadata"].(map[string]any)["content"] = []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/reference.mp4"}}}
			}
			calls := 0
			p, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
				calls++
				return service.ReferenceVideo{Seconds: 5}, nil
			})
			require.NoError(t, err)
			require.InDelta(t, tc.cost, p.cost, 1e-9)
			require.Equal(t, map[bool]int{false: 0, true: 1}[tc.ref], calls)
			var out map[string]any
			require.NoError(t, common.Unmarshal(p.body, &out))
			require.EqualValues(t, 4, out["duration"])
			require.Equal(t, "4", out["seconds"])
			require.Equal(t, tc.resolution, out["resolution"])
			meta := out["metadata"].(map[string]any)
			require.Equal(t, false, meta["generate_audio"])
			require.EqualValues(t, 0, meta["seed"])
			require.NotContains(t, meta, "content")
			if tc.ref {
				require.Len(t, out["content"], 1)
			}
		})
	}
}

func TestTokenBoxRejectsAmbiguousOrUnpricedRequests(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	for _, input := range []string{
		`{"duration":0}`, `{"duration":1.5}`, `{"duration":16}`, `{"duration":4,"seconds":"5"}`,
		`{"resolution":"480p"}`, `{"resolution":"4k"}`, `{"resolution":"720p","size":"1920x1080"}`,
		`{"resolution":"720p","metadata":{"resolution":"1080p"}}`, `{"video_input_durations":0}`,
		`{"video":{"url":"https://example.test/hidden.mp4"}}`, `{"metadata":{"draft":true}}`, `{"metadata":{"service_tier":"flex"}}`,
		`{"content":[],"metadata":{"content":[]}}`, `{"content":[{"type":"audio_url","audio_url":{"url":"https://example.test/a.mp4"}}]}`,
		`{"content":[{"type":"video_url","video_url":{"url":"http://example.test/a.mp4"}}]}`,
	} {
		t.Run(input, func(t *testing.T) {
			raw := map[string]any{}
			require.NoError(t, common.UnmarshalJsonStr(input, &raw))
			raw["model"] = ratio_setting.TokenBoxVideoModel
			raw["prompt"] = "cup"
			_, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
				t.Fatal("must reject before downloading")
				return service.ReferenceVideo{}, nil
			})
			require.Error(t, err)
		})
	}
}

func TestTokenBoxReferenceMeasurementFailureAndTotalLimit(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	for _, probe := range []func(context.Context, string) (service.ReferenceVideo, error){func(context.Context, string) (service.ReferenceVideo, error) {
		return service.ReferenceVideo{}, errors.New("invalid MP4")
	}, func(context.Context, string) (service.ReferenceVideo, error) {
		return service.ReferenceVideo{Seconds: 10}, nil
	}} {
		raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "content": []any{
			map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/1.mp4"}}, map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.test/2.mp4"}},
		}}
		_, err := prepareTokenBoxRequest(context.Background(), raw, price, probe)
		require.Error(t, err)
	}
}

func TestTokenBoxForwardsMeasuredSnapshotAndReusesItOnRetry(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	source := []byte("first measured bytes")
	loads := 0
	raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "duration": float64(4), "content": []any{map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://mutable.example.test/video.mp4"}}}}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
		loads++
		return service.ReferenceVideo{Data: append([]byte(nil), source...), Seconds: 5}, nil
	})
	require.NoError(t, err)
	source = []byte("changed to a much longer video")
	snapshots := 0
	freeze := func(_ context.Context, data []byte) (string, string, error) {
		snapshots++
		require.Equal(t, "first measured bytes", string(data))
		return "opaque-key", "https://our-store.example.test/immutable", nil
	}
	require.NoError(t, p.hostReferences(context.Background(), freeze))
	require.NoError(t, p.hostReferences(context.Background(), freeze))
	require.Equal(t, 1, loads)
	require.Equal(t, 1, snapshots)
	require.NotContains(t, string(p.body), "mutable.example.test")
	require.Contains(t, string(p.body), "our-store.example.test/immutable")
	require.InDelta(t, 3.24, p.cost, 1e-9)
	require.Equal(t, []string{"opaque-key"}, p.objectKeys)
}

func TestTokenBoxChannelMappingRenamesOnlyTheModel(t *testing.T) {
	// The channel mapping (e.g. to TokenBox's doubao-seedance-2-0-LLm) renames the wire
	// model and nothing else; price and measured payload stay on the origin model.
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "duration": float64(4), "metadata": map[string]any{"ratio": "16:9"}}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, nil)
	require.NoError(t, err)

	same, err := p.withUpstreamModel(ratio_setting.TokenBoxVideoModel)
	require.NoError(t, err)
	require.Equal(t, string(p.body), string(same))

	renamed, err := p.withUpstreamModel("doubao-seedance-2-0-LLm")
	require.NoError(t, err)
	var before, after map[string]any
	require.NoError(t, common.Unmarshal(p.body, &before))
	require.NoError(t, common.Unmarshal(renamed, &after))
	require.Equal(t, "doubao-seedance-2-0-LLm", after["model"])
	delete(before, "model")
	delete(after, "model")
	require.Equal(t, before, after)
	require.InDelta(t, 4.752, p.cost, 1e-9)

	// A second priced origin model mapped back to the standard name must be renamed too:
	// the no-op case is "target equals the body's model", not "target equals a constant".
	other, err := prepareTokenBoxRequest(context.Background(), map[string]any{"model": "doubao-seedance-2-5-260628", "prompt": "cup", "duration": float64(4)}, price, nil)
	require.NoError(t, err)
	back, err := other.withUpstreamModel(ratio_setting.TokenBoxVideoModel)
	require.NoError(t, err)
	var mapped map[string]any
	require.NoError(t, common.Unmarshal(back, &mapped))
	require.Equal(t, ratio_setting.TokenBoxVideoModel, mapped["model"])

	_, err = prepareTokenBoxRequest(context.Background(), map[string]any{"model": "", "prompt": "cup"}, price, nil)
	require.ErrorContains(t, err, "model is required")
}

// The video create contract reads n before pricing; the TokenBox route must
// therefore accept the top-level field instead of refusing it as unknown, and
// still must not forward it upstream or accept a nested copy.
func TestTokenBoxAcceptsTopLevelVideoCountWithoutForwardingIt(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)

	raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "duration": float64(4), "n": float64(1)}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, nil)
	require.NoError(t, err)

	var forwarded map[string]any
	require.NoError(t, common.Unmarshal(p.body, &forwarded))
	_, forwardedCount := forwarded["n"]
	require.False(t, forwardedCount, "the count is a BeefAPI contract field, not an upstream parameter")

	// n only counts at the top level.
	_, err = prepareTokenBoxRequest(context.Background(), map[string]any{
		"model": ratio_setting.TokenBoxVideoModel, "prompt": "cup", "duration": float64(4),
		"metadata": map[string]any{"n": float64(2)},
	}, price, nil)
	require.ErrorContains(t, err, "unsupported TokenBox video metadata n")
}

func TestTokenBoxSnapshotFailureNeverForwardsOriginalURL(t *testing.T) {
	p := &tokenBoxRequest{body: []byte(`{"content":[{"type":"video_url","video_url":{"url":"https://original.test/a.mp4"}}]}`), references: []tokenBoxReference{{index: 0, data: []byte("mp4")}}}
	err := p.hostReferences(context.Background(), func(context.Context, []byte) (string, string, error) {
		return "", "", errors.New("storage unavailable")
	})
	require.Error(t, err)
	require.False(t, p.hosted)
}

func TestTokenBoxClientAliasesMatchBillingAndUpstream(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "input": map[string]any{"prompt": "cat"}, "parameters": map[string]any{"duration_seconds": float64(8), "resolution_name": "720P", "aspect_ratio": "9:16", "generate_audio": false, "seed": float64(0)}}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
		t.Fatal("no reference download expected")
		return service.ReferenceVideo{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, 8, p.outputSeconds)
	var out map[string]any
	require.NoError(t, common.Unmarshal(p.body, &out))
	require.Equal(t, "8", out["seconds"])
	require.EqualValues(t, 8, out["duration"])
	require.NotContains(t, out, "duration_seconds")
	meta := out["metadata"].(map[string]any)
	require.Equal(t, "9:16", meta["ratio"])
	require.Equal(t, false, meta["generate_audio"])
	require.EqualValues(t, 0, meta["seed"])
	cost, err := price.Cost("720p", 8, 0)
	require.NoError(t, err)
	require.Equal(t, cost, p.cost)
}

func TestCanonicalTokenBoxOperationKeepsOriginalReferenceRole(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	raw := map[string]any{"model": ratio_setting.TokenBoxVideoModel, "prompt": "reference", "seconds": "5", "metadata": map[string]any{"operation": "image_to_video", "generate_audio": false}, "content": []any{map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]any{"url": "https://example.invalid/ref.png"}}}}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
		t.Fatal("image does not require video measurement")
		return service.ReferenceVideo{}, nil
	})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(p.body, &got))
	require.Equal(t, "reference_image", got["content"].([]any)[0].(map[string]any)["role"])
	require.Equal(t, false, got["metadata"].(map[string]any)["generate_audio"])
	require.NotContains(t, got["metadata"], "operation")
	require.Equal(t, constant.TaskActionReferenceGenerate, p.action)
	details := p.billingDetails()
	require.Equal(t, "video_seconds", details["billing_mode"])
	require.Equal(t, 5, details["total_seconds"])
	require.Equal(t, price.Output720p, details["output_price_cny"])
	require.Equal(t, "CNY", details["currency"])
}

func TestTokenBoxReferenceVideoBillingDetailsUseFloorAndReferenceAction(t *testing.T) {
	price, _ := ratio_setting.ResolveTokenBoxVideoPrice(ratio_setting.TokenBoxVideoModel, ratio_setting.TokenBoxVideoGroup)
	raw := map[string]any{
		"model":   ratio_setting.TokenBoxVideoModel,
		"prompt":  "ref video",
		"seconds": "5",
		"content": []any{
			map[string]any{"type": "video_url", "video_url": map[string]any{"url": "https://example.invalid/ref.mp4"}},
		},
	}
	p, err := prepareTokenBoxRequest(context.Background(), raw, price, func(context.Context, string) (service.ReferenceVideo, error) {
		return service.ReferenceVideo{Seconds: 2, SourceURL: "https://example.invalid/ref.mp4"}, nil
	})
	require.NoError(t, err)
	require.Equal(t, constant.TaskActionReferenceGenerate, p.action)
	details := p.billingDetails()
	require.Equal(t, 5, details["output_seconds"])
	require.Equal(t, 2, details["input_video_seconds"])
	require.Equal(t, 4, details["billable_input_seconds"])
	require.Equal(t, 9, details["total_seconds"])
	require.Equal(t, price.Input720p, details["output_price_cny"])
}
