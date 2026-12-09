package dto

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestSeedreamAdmissionMatchesModelSpecificLimits(t *testing.T) {
	for _, tc := range []struct {
		body    string
		outputs int
		ok      bool
	}{
		{`{"model":"seedream-4-5-251128","prompt":"three views","size":"4K","image":["https://a","https://b"],"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":3}}`, 3, true},
		{`{"model":"dola-seedream-5-0-flash-260915","image":"https://a","layer_decomposition":true}`, 17, true},
		{`{"model":"dola-seedream-5-5-261028","image":"https://a","layer_decomposition":true}`, 30, true},
		{`{"model":"dola-seedream-5-5-261028","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":40,"text_recognition":false}}`, 40, true},
		{`{"model":"dola-seedream-5-5-261028","prompt":"transparent sticker","background":"transparent"}`, 1, true},
		{`{"model":"dola-seedream-5-5-261028","prompt":"blend transparent","image":["https://a","https://b"],"background":"transparent","output_format":"png","safety_identifier":"user_hash_01"}`, 1, true},
		{`{"model":"dola-seedream-5-5-261028","prompt":"auto bg","background":"auto","optimize_prompt_options":{"mode":"standard"}}`, 1, true},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","background":"transparent","output_format":"jpeg"}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","optimize_prompt_options":{"mode":"fast"}}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","stream":true}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","sequential_image_generation":"auto"}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":1}}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":101}}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","layer_decomposition_options":{"max_images":10}}`, 0, false},
		{`{"model":"dola-seedream-5-0-pro-260628","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":10}}`, 0, false},
		{`{"model":"dola-seedream-5-0-pro-260628","prompt":"no source image","background":"transparent"}`, 0, false},
		{`{"model":"seedream-5-0-260128","prompt":"x","safety_identifier":"user_hash_01"}`, 0, false},
		{`{"model":"dola-seedream-5-5-261028","prompt":"x","safety_identifier":"非英文字符"}`, 0, false},
		{`{"model":"dola-seedream-5-0-pro-260628","prompt":"x","size":"4K"}`, 0, false},
		{`{"model":"dola-seedream-5-0-flash-260915","prompt":"x","stream":true}`, 0, false},
		{`{"model":"seedream-5-0-260128","prompt":"x","n":3}`, 0, false},
		{`{"model":"seedream-4-5-251128","prompt":"x","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":0}}`, 0, false},
		{`{"model":"dola-seedream-5-0-pro-260628","prompt":"x","image":"https://a","background":"transparent","output_format":"jpeg"}`, 0, false},
	} {
		var r ImageRequest
		require.NoError(t, common.Unmarshal([]byte(tc.body), &r))
		s, err := r.NormalizeSeedream()
		if tc.ok {
			require.NoError(t, err, tc.body)
			require.Equal(t, tc.outputs, s.MaxOutputs)
			require.Nil(t, r.Watermark, tc.body)
		} else {
			require.Error(t, err, tc.body)
		}
	}

	lowReq := ImageRequest{Model: "dola-seedream-5-5-261028", Prompt: "cat", Size: "1536x1693"} // 2,600,448
	lowSel, err := lowReq.NormalizeSeedream()
	require.NoError(t, err)
	require.Equal(t, "1K", lowSel.Tier)
	highReq := ImageRequest{Model: "dola-seedream-5-5-261028", Prompt: "cat", Size: "1613x1613"} // 2,601,769
	highSel, err := highReq.NormalizeSeedream()
	require.NoError(t, err)
	require.Equal(t, "2K", highSel.Tier)
}

func TestSeedreamActionableInvalidParameterErrors(t *testing.T) {
	cases := []struct {
		name         string
		body         string
		wantParam    string
		wantContains []string
	}{
		{
			name:         "pro rejects layer_decomposition_options with fix hint",
			body:         `{"model":"dola-seedream-5-0-pro-260628","image":"https://a","layer_decomposition":true,"layer_decomposition_options":{"max_images":10}}`,
			wantParam:    "layer_decomposition_options",
			wantContains: []string{"dola-seedream-5-0-pro-260628", "supports layer_decomposition=true without layer_decomposition_options", "remove layer_decomposition_options", "dola-seedream-5-5-261028"},
		},
		{
			name:         "lite rejects layer_decomposition with supported models",
			body:         `{"model":"seedream-5-0-260128","image":"https://a","layer_decomposition":true}`,
			wantParam:    "layer_decomposition",
			wantContains: []string{"seedream-5-0-260128 does not support layer_decomposition", "dola-seedream-5-5-261028", "dola-seedream-5-0-pro-260628", "GET /v1/models"},
		},
		{
			name:         "pro layer decomposition rejects missing input image",
			body:         `{"model":"dola-seedream-5-0-pro-260628","layer_decomposition":true}`,
			wantParam:    "image",
			wantContains: []string{"exactly 1 input image", "got 0"},
		},
		{
			name:         "layer decomposition rejects custom WxH size",
			body:         `{"model":"dola-seedream-5-0-pro-260628","image":"https://a","layer_decomposition":true,"size":"2560x1440"}`,
			wantParam:    "size",
			wantContains: []string{"layer_decomposition", "auto, 1K, 1.5K, or 2K", "custom WxH"},
		},
		{
			name:         "5.5 rejects fast prompt optimization",
			body:         `{"model":"dola-seedream-5-5-261028","prompt":"cat","optimize_prompt_options":{"mode":"fast"}}`,
			wantParam:    "optimize_prompt_options.mode",
			wantContains: []string{"dola-seedream-5-5-261028", `"standard"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r ImageRequest
			require.NoError(t, common.Unmarshal([]byte(tc.body), &r))
			_, err := r.NormalizeSeedream()
			require.Error(t, err)
			var paramErr *types.InvalidParameterError
			require.True(t, errors.As(err, &paramErr), "expected InvalidParameterError, got %T: %v", err, err)
			require.Equal(t, tc.wantParam, paramErr.Param)
			for _, sub := range tc.wantContains {
				require.Contains(t, paramErr.Message, sub)
			}
		})
	}
}

func TestSeedreamDomesticAliasesAndCanonicalNormalization(t *testing.T) {
	pairs := [][2]string{
		{"dola-seedream-5-5-261028", "doubao-seedream-5-5-261028"},
		{"dola-seedream-5-0-pro-260628", "doubao-seedream-5-0-pro-260628"},
		{"dola-seedream-5-0-flash-260915", "doubao-seedream-5-0-flash-260915"},
		{"seedream-5-0-lite-260128", "doubao-seedream-5-0-lite-260128"},
		{"seedream-5-0-260128", "doubao-seedream-5-0-260128"},
		{"seedream-4-5-251128", "doubao-seedream-4-5-251128"},
		{"seedream-4-0-250828", "doubao-seedream-4-0-250828"},
	}
	for _, pair := range pairs {
		want := SeedreamFamily(pair[0])
		require.NotEmpty(t, want, pair[0])
		require.Empty(t, SeedreamFamily(pair[1]), "domestic upstream ID %s must not enter public classifier", pair[1])
		require.Equal(t, want, SeedreamUpstreamFamily(pair[1]), pair[1])
		require.Equal(t, want, ResolveSeedreamFamily(pair[0], "ep-20261210-custom"))
		require.Equal(t, want, ResolveSeedreamFamily("", pair[1]))

		fam, ok := SeedreamRouteFamily(pair[0], pair[1])
		require.True(t, ok, pair[1])
		require.Equal(t, want, fam)

		fam, ok = SeedreamRouteFamily(pair[0], "ep-20261210-custom")
		require.True(t, ok)
		require.Equal(t, want, fam)
	}

	_, ok := SeedreamRouteFamily("dola-seedream-5-0-flash-260915", "doubao-seedream-5-5-261028")
	require.False(t, ok, "cross-family mapping must be rejected")
	_, ok = SeedreamRouteFamily("dola-seedream-5-0-pro-260628", "doubao-seedream-5-0-pro-260628x")
	require.False(t, ok, "typo non-endpoint upstream must be rejected")
	_, ok = SeedreamRouteFamily("dola-seedream-5-0-pro-260628", "doubao-chat")
	require.False(t, ok, "unrelated non-endpoint upstream must be rejected")

	req := ImageRequest{
		Model:  "ep-20261210-pro",
		Prompt: "studio portrait",
		Size:   "1.5K",
	}
	sel, err := req.NormalizeSeedreamForModel("dola-seedream-5-0-pro-260628")
	require.NoError(t, err)
	require.Equal(t, "pro", sel.Family)
	require.Equal(t, "1K", sel.Tier)
	require.Equal(t, "ep-20261210-pro", req.Model, "upstream mapped model must stay intact")

	invalid := ImageRequest{
		Model:  "ep-20261210-pro",
		Prompt: "too big",
		Size:   "4K",
	}
	_, err = invalid.NormalizeSeedreamForModel("dola-seedream-5-0-pro-260628")
	require.Error(t, err)
	var paramErr *types.InvalidParameterError
	require.True(t, errors.As(err, &paramErr))
	require.Contains(t, paramErr.Message, "dola-seedream-5-0-pro-260628")
	require.NotContains(t, paramErr.Message, "ep-20261210-pro")
}
