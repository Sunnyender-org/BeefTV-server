package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestManagedVideoEnvelopePreservesOpaqueModelRolesAndZeros(t *testing.T) {
	body := `{"task_ref":"original","media_type":"video","model":"never-seen-model","operation":"reference_to_video","input":{"prompt":"motion","references":[{"kind":"image","role":"reference","url":"https://media.example.invalid/a.png"},{"kind":"video","role":"reference","url":"https://media.example.invalid/b.mp4"},{"kind":"audio","role":"reference_audio","url":"https://media.example.invalid/c.wav"}]},"options":{"seconds":4.5,"seed":0,"watermark":false,"draft":true,"generate_audio":false,"middle_frame_time":2.5,"prompt_expansion_mode":"balanced","scene_preset":"weapon","damage_level":"heavy","enable_safety_checker":false}}`
	req, raw, path, err := DecodeMediaTaskRequest([]byte(body))
	require.NoError(t, err)
	require.Equal(t, "never-seen-model", req.Model)
	require.Equal(t, "/v1/videos", path)
	require.Equal(t, "reference_to_video", gjson.GetBytes(raw, "operation").String())
	for key, value := range map[string]string{"seconds": "4.5", "seed": "0", "watermark": "false", "draft": "true", "generate_audio": "false", "middle_frame_time": "2.5", "prompt_expansion_mode": `"balanced"`, "scene_preset": `"weapon"`, "damage_level": `"heavy"`, "enable_safety_checker": "false"} {
		require.Equal(t, value, gjson.GetBytes(raw, key).Raw)
	}
	for i, role := range []string{"reference_image", "reference_video", "reference_audio"} {
		require.Equal(t, role, gjson.GetBytes(raw, "content").Array()[i].Get("role").String())
	}
}

func TestManagedVideoEnvelopeTranslatesWebSearchAndAllowsTools(t *testing.T) {
	_, raw, path, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-on","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"web_search":true,"seconds":5}}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", path)
	require.False(t, gjson.GetBytes(raw, "web_search").Exists())
	require.Equal(t, "web_search", gjson.GetBytes(raw, "tools.0.type").String())

	_, rawOff, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-off","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"web_search":false}}`))
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(rawOff, "web_search").Exists())
	require.False(t, gjson.GetBytes(rawOff, "tools").Exists())

	_, rawTools, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-tools","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"tools":[{"type":"web_search"}]}}`))
	require.NoError(t, err)
	require.Equal(t, "web_search", gjson.GetBytes(rawTools, "tools.0.type").String())

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-bad","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"web_search":"yes"}}`))
	require.Error(t, err)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-conflict","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"web_search":true,"tools":[{"type":"web_search"}]}}`))
	require.Error(t, err)

	_, rawFalsePlusTools, _, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-false-tools","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"web_search":false,"tools":[{"type":"web_search"}]}}`))
	require.NoError(t, err)
	require.Equal(t, "web_search", gjson.GetBytes(rawFalsePlusTools, "tools.0.type").String())

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-bad-tool","media_type":"video","model":"seedance-2.5","operation":"text_to_video","input":{"prompt":"latest launch"},"options":{"tools":[{"type":"code_interpreter"}]}}`))
	require.Error(t, err)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-erase","media_type":"video","model":"smart-erase","operation":"subtitle_erase","input":{"references":[{"kind":"video","role":"source","url":"https://media.example.invalid/a.mp4"}]},"options":{"tools":[{"type":"web_search"}]}}`))
	require.Error(t, err)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"ws-i2v","media_type":"video","model":"seedance-2.5","operation":"image_to_video","input":{"prompt":"x","references":[{"kind":"image","role":"first_frame","url":"https://media.example.invalid/a.png"}]},"options":{"web_search":true}}`))
	require.Error(t, err)

	// Seedance 2.5 / 2.5 Flash support output_format (mp4/mov) on /v1/media/tasks,
	// while unrelated models keep rejecting it.
	_, rawFmt, pathFmt, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"s25f-mov","media_type":"video","model":"seedance-2.5-flash","operation":"text_to_video","input":{"prompt":"bamboo"},"options":{"output_format":"mov","duration":5}}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", pathFmt)
	require.Equal(t, "mov", gjson.GetBytes(rawFmt, "output_format").String())

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"other-mov","media_type":"video","model":"kling-4.0","operation":"text_to_video","input":{"prompt":"bamboo"},"options":{"output_format":"mov"}}`))
	require.Error(t, err)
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

func TestManagedSeedAudio15VideoTranslationEnvelope(t *testing.T) {
	_, raw, path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-tr",
		"media_type":"video",
		"model":"seed-audio-1.5-video-translation",
		"operation":"video_translation",
		"input":{
			"references":[
				{"kind":"video","role":"source","url":"https://media.example.invalid/clip.mp4"},
				{"kind":"subtitle","role":"subtitle","url":"https://media.example.invalid/src.srt"}
			]
		},
		"options":{"target_language":"en","dialogue_enhancement":"medium","output_format":"mp3","sample_rate":44100}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", path)
	require.Equal(t, "video_translation", gjson.GetBytes(raw, "operation").String())
	require.Equal(t, "https://media.example.invalid/clip.mp4", gjson.GetBytes(raw, "video_url").String())
	require.Equal(t, "https://media.example.invalid/src.srt", gjson.GetBytes(raw, "subtitle_url").String())
	require.Equal(t, "en", gjson.GetBytes(raw, "target_language").String())
	require.Equal(t, "medium", gjson.GetBytes(raw, "dialogue_enhancement").String())

	// Reject duplicate subtitle reference + subtitle_url option.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-tr-dup",
		"media_type":"video",
		"model":"seed-audio-1.5-video-translation",
		"operation":"video_translation",
		"input":{"references":[{"kind":"video","role":"source","url":"https://media.example.invalid/clip.mp4"},{"kind":"subtitle","role":"subtitle","url":"https://media.example.invalid/src.srt"}]},
		"options":{"target_language":"en","subtitle_url":"https://media.example.invalid/other.srt"}
	}`))
	require.Error(t, err)

	// Reject wrong operation for Seed Audio model and unsafe subtitle_url option.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-bad-op",
		"media_type":"video",
		"model":"seed-audio-1.5-video-translation",
		"operation":"text_to_video",
		"input":{"prompt":"hi"}
	}`))
	require.Error(t, err)

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-bad-sub",
		"media_type":"video",
		"model":"seed-audio-1.5-video-translation",
		"operation":"video_translation",
		"input":{"references":[{"kind":"video","role":"source","url":"https://media.example.invalid/clip.mp4"}]},
		"options":{"target_language":"en","subtitle_url":"https://127.0.0.1/evil.srt"}
	}`))
	require.Error(t, err)
}

func TestManagedSeedance20FastEditEnvelope(t *testing.T) {
	_, raw, path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref":"s20f-edit",
		"media_type":"video",
		"model":"seedance-2.0-fast",
		"operation":"edit",
		"input":{"prompt":"change background to sunset","references":[{"kind":"video","role":"reference","url":"https://media.example.invalid/clip.mp4"}]},
		"options":{"duration":-1,"ratio":"adaptive","omni_reference_task_type":"edit"}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/videos", path)
	require.Equal(t, "edit", gjson.GetBytes(raw, "operation").String())
	require.Equal(t, "edit", gjson.GetBytes(raw, "omni_reference_task_type").String())

	// Non-Seedance models still reject omni_reference_task_type.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"kling-bad-omni",
		"media_type":"video",
		"model":"kling-4.0",
		"operation":"reference_to_video",
		"input":{"prompt":"hi","references":[{"kind":"video","role":"reference","url":"https://media.example.invalid/clip.mp4"}]},
		"options":{"omni_reference_task_type":"edit"}
	}`))
	require.Error(t, err)
}
