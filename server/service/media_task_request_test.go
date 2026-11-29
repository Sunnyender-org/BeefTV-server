package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestManagedMediaEnvelopePreservesBusinessFieldsForOpaqueModel(t *testing.T) {
	body := []byte(`{"task_ref":"attempt-before-post","media_type":"image","model":"opaque-new-model","operation":"edit","input":{"prompt":"test","references":[{"kind":"image","role":"reference","url":"https://media.example.invalid/a.png"},{"kind":"image","role":"mask","url":"https://media.example.invalid/mask.png"}]},"options":{"n":2,"layer_decomposition":true,"layer_decomposition_options":{"max_images":40,"text_recognition":false},"safety_identifier":"user_hash_01","watermark":false,"seed":0,"sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":2},"optimize_prompt_options":{"mode":"standard"}}}`)
	req, normalized, path, err := DecodeMediaTaskRequest(body)
	require.NoError(t, err)
	require.Equal(t, "opaque-new-model", req.Model)
	require.Equal(t, "/v1/images/edits", path)
	require.Equal(t, "false", gjson.GetBytes(normalized, "watermark").Raw)
	require.Equal(t, "0", gjson.GetBytes(normalized, "seed").Raw)
	require.Equal(t, "true", gjson.GetBytes(normalized, "layer_decomposition").Raw)
	require.Equal(t, int64(40), gjson.GetBytes(normalized, "layer_decomposition_options.max_images").Int())
	require.Equal(t, "false", gjson.GetBytes(normalized, "layer_decomposition_options.text_recognition").Raw)
	require.Equal(t, "user_hash_01", gjson.GetBytes(normalized, "safety_identifier").String())
	require.Equal(t, "https://media.example.invalid/mask.png", gjson.GetBytes(normalized, "mask").String())
	require.False(t, gjson.GetBytes(normalized, "response_format").Exists())
	var image dto.ImageRequest
	require.NoError(t, common.Unmarshal(normalized, &image))
	require.Equal(t, "opaque-new-model", image.Model)
	require.NotNil(t, image.Watermark)
	require.False(t, *image.Watermark)
	require.NotNil(t, image.LayerDecompositionOptions)
	require.Equal(t, 40, *image.LayerDecompositionOptions.MaxImages)
	require.False(t, *image.LayerDecompositionOptions.TextRecognition)
	require.NotNil(t, image.SafetyIdentifier)
	require.Equal(t, "user_hash_01", *image.SafetyIdentifier)

	_, extendedNorm, extendedPath, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"gpt-img-26-ext","media_type":"image","model":"gpt-image-2.6","operation":"generate","input":{"prompt":"logo"},"options":{"complexity":"high","frame_count":16,"frame_duration_ms":100,"svg":{"style":"flat"}}}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/images/generations", extendedPath)
	require.Equal(t, "high", gjson.GetBytes(extendedNorm, "complexity").String())
	require.Equal(t, int64(16), gjson.GetBytes(extendedNorm, "frame_count").Int())
	require.Equal(t, int64(100), gjson.GetBytes(extendedNorm, "frame_duration_ms").Int())
	require.Equal(t, "flat", gjson.GetBytes(extendedNorm, "svg.style").String())
}
func TestManagedMediaEnvelopeRejectsTransportAndUnsupportedFields(t *testing.T) {
	for _, option := range []string{"response_format", "model", "image", "mask", "references", "task_ref", "transport", "media_protocol", "unknown_future_option"} {
		t.Run(option, func(t *testing.T) {
			_, _, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"attempt","media_type":"image","model":"opaque","operation":"generate","input":{"prompt":"test"},"options":{"` + option + `":"b64_json"}}`))
			require.Error(t, err)
		})
	}
	for _, body := range []string{
		`{"task_ref":"","media_type":"image","model":"opaque","operation":"generate","input":{"prompt":"test"}}`,
		`{"task_ref":"bad key","media_type":"image","model":"opaque","operation":"generate","input":{"prompt":"test"}}`,
		`{"task_ref":"attempt","media_type":"video","model":"opaque","operation":"generate","input":{}}`,
		`{"task_ref":"attempt","media_type":"image","model":"opaque","operation":"generate","input":{"references":[{"kind":"image","role":"reference","url":"https://media.example.invalid/x"}]}}`,
		`{"task_ref":"attempt","media_type":"image","model":"opaque","operation":"edit","input":{"references":[{"kind":"image","role":"reference","url":"http://localhost/x"}]}}`,
		`{"task_ref":"attempt","media_type":"image","model":"opaque","operation":"generate","input":{},"options":{"stream":true}}`,
	} {
		_, _, _, err := DecodeMediaTaskRequest([]byte(body))
		require.Error(t, err)
	}
	req, normalized, path, err := DecodeMediaTaskRequest([]byte(`{"media_type":"video","model":"magi-2","operation":"text_to_video","input":{"prompt":"rain"},"options":{"seconds":5,"aspect_ratio":"16:9"}}`))
	require.NoError(t, err)
	require.Empty(t, req.TaskRef)
	require.Equal(t, "video", req.MediaType)
	require.Equal(t, "/v1/videos", path)
	require.Equal(t, "magi-2", gjson.GetBytes(normalized, "model").String())
	require.Equal(t, int64(5), gjson.GetBytes(normalized, "seconds").Int())

	// Top-level async flag is accepted for managed tasks, stripped from upstream
	// payloads, and strictly validated as a boolean.
	asyncReq, asyncNorm, asyncPath, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"async-img-1","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":true,"input":{"prompt":"cat"}}`))
	require.NoError(t, err)
	require.True(t, asyncReq.Async)
	require.Equal(t, "/v1/images/generations", asyncPath)
	require.False(t, gjson.GetBytes(asyncNorm, "async").Exists())

	nullAsyncReq, _, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"async-img-null","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":null,"input":{"prompt":"cat"}}`))
	require.NoError(t, err)
	require.False(t, nullAsyncReq.Async)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"async-img-bad","media_type":"image","model":"dola-seedream-5-5-261028","operation":"generate","async":"yes","input":{"prompt":"cat"}}`))
	require.Error(t, err)
}
