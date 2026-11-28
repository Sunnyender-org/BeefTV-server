package dto

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"testing"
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
