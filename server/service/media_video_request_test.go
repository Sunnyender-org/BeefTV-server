package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestManagedVideoEnvelopePreservesOpaqueModelRolesAndZeros(t *testing.T) {
	body := `{"task_ref":"original","media_type":"video","model":"never-seen-model","operation":"reference_to_video","input":{"prompt":"motion","references":[{"kind":"image","role":"reference","url":"https://media.example.invalid/a.png"},{"kind":"video","role":"reference","url":"https://media.example.invalid/b.mp4"},{"kind":"audio","role":"reference_audio","url":"https://media.example.invalid/c.wav"}]},"options":{"seconds":4.5,"seed":0,"watermark":false,"draft":true,"generate_audio":false,"middle_frame_time":2.5,"prompt_expansion_mode":"balanced","damage_level":"heavy","enable_safety_checker":false}}`
	req, raw, path, err := DecodeMediaTaskRequest([]byte(body))
	require.NoError(t, err)
	require.Equal(t, "never-seen-model", req.Model)
	require.Equal(t, "/v1/videos", path)
	require.Equal(t, "reference_to_video", gjson.GetBytes(raw, "operation").String())
	for key, value := range map[string]string{"seconds": "4.5", "seed": "0", "watermark": "false", "draft": "true", "generate_audio": "false", "middle_frame_time": "2.5", "prompt_expansion_mode": `"balanced"`, "damage_level": `"heavy"`, "enable_safety_checker": "false"} {
		require.Equal(t, value, gjson.GetBytes(raw, key).Raw)
	}
	for i, role := range []string{"reference_image", "reference_video", "reference_audio"} {
		require.Equal(t, role, gjson.GetBytes(raw, "content").Array()[i].Get("role").String())
	}
}

func TestManagedVideoEnvelopeRejectsTransportOverridesAndBatch(t *testing.T) {
	for _, option := range []string{"model", "metadata", "content", "image", "response_format", "transport", "n", "output_url", "webhook_url"} {
		_, _, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"attempt","media_type":"video","model":"opaque","operation":"text_to_video","input":{},"options":{"` + option + `":2}}`))
		require.Error(t, err, option)
	}
	for _, refs := range []string{
		`[{"kind":"video","role":"first_frame","url":"https://media.example.invalid/a"}]`,
		`[{"kind":"image","role":"reference","url":"data:image/png;base64,YQ=="}]`,
		`[{"kind":"image","role":"reference","url":"https://enterprise.beefapi.com/v1/images/proxy?t=x"}]`,
		`[{"kind":"image","role":"reference","url":"https://media.example.invalid/a","transport":"base64"}]`,
		`[{"kind":"image","role":"first_frame","url":"https://media.example.invalid/a"},{"kind":"image","role":"first_frame","url":"https://media.example.invalid/b"}]`,
	} {
		_, _, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"attempt","media_type":"video","model":"opaque","operation":"image_to_video","input":{"references":` + refs + `}}`))
		require.Error(t, err, refs)
	}
}

func TestManagedVideoDiscoveryRequiresDurableGuard(t *testing.T) {
	t.Setenv("MANAGED_AUDIO_TASKS_ENABLED", "false")
	t.Setenv("MANAGED_UPSCALE_TASKS_ENABLED", "true")
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "false")
	require.Equal(t, []string{"image"}, MediaProtocol().SupportedMediaTypes)
	t.Setenv("VIDEO_SUBMISSION_GUARD_ENABLED", "true")
	require.Equal(t, []string{"image", "video", "upscale"}, MediaProtocol().SupportedMediaTypes)
	t.Setenv("MANAGED_AUDIO_TASKS_ENABLED", "true")
	require.Equal(t, []string{"image", "video", "upscale", "audio"}, MediaProtocol().SupportedMediaTypes)
}
