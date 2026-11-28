package service

import (
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestManagedAudioEnvelopeKeepsBusinessValuesAndRejectsTransport(t *testing.T) {
	req, raw, path, err := DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"opaque","operation":"generate","input":{"prompt":"piano"},"options":{"lyrics":"[verse] test","is_instrumental":false,"lyrics_optimizer":false}}`))
	require.NoError(t, err)
	require.Equal(t, "opaque", req.Model)
	require.Equal(t, "/v1/audio/speech", path)
	require.Equal(t, "false", gjson.GetBytes(raw, "metadata.is_instrumental").Raw)
	require.Equal(t, "false", gjson.GetBytes(raw, "metadata.lyrics_optimizer").Raw)
	for _, option := range []string{"metadata", "response_format", "output_format", "stream_format", "model", "instructions", "voice", "speed"} {
		_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"opaque","operation":"generate","input":{"prompt":"piano"},"options":{"` + option + `":false}}`))
		require.Error(t, err, option)
	}
	_, raw, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"opaque","operation":"synthesize","input":{"prompt":"hello"},"options":{"voice":"speaker","speed":0,"pitch":2,"volume":1.5}}`))
	require.NoError(t, err)
	require.Equal(t, "0", gjson.GetBytes(raw, "speed").Raw)
	require.Equal(t, "2", gjson.GetBytes(raw, "pitch").Raw)
	require.Equal(t, "1.5", gjson.GetBytes(raw, "volume").Raw)

	_, raw, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"seed-audio-1.0","operation":"synthesize","input":{"prompt":"@图片1 你好","references":[{"kind":"image","role":"reference","url":"https://media.example/portrait.png"}]},"options":{"instructions":"温柔甜美"}}`))
	require.NoError(t, err)
	require.Equal(t, "温柔甜美", gjson.GetBytes(raw, "instructions").String())
	require.Equal(t, "https://media.example/portrait.png", gjson.GetBytes(raw, "metadata.references.0.image_url").String())

	_, raw, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"seed-audio-1.0","operation":"synthesize","input":{"prompt":"你好","references":[{"kind":"audio","role":"reference","url":"https://media.example/sample.mp3"}]},"options":{"instructions":"温柔甜美"}}`))
	require.NoError(t, err)
	require.Equal(t, "https://media.example/sample.mp3", gjson.GetBytes(raw, "metadata.references.0.audio_url").String())

	// Reject mixing image and audio references, >1 image reference, or >3 audio references.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"seed-audio-1.0","operation":"synthesize","input":{"prompt":"@图片1 你好","references":[{"kind":"image","role":"reference","url":"https://media.example/portrait.png"},{"kind":"audio","role":"reference","url":"https://media.example/sample.mp3"}]}}`))
	require.ErrorContains(t, err, "mixing image and audio references")

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"seed-audio-1.0","operation":"synthesize","input":{"prompt":"你好","references":[{"kind":"image","role":"reference","url":"https://media.example/1.png"},{"kind":"image","role":"reference","url":"https://media.example/2.png"}]}}`))
	require.ErrorContains(t, err, "at most 1 image reference")

	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"audio-ref","media_type":"audio","model":"seed-audio-1.0","operation":"synthesize","input":{"prompt":"你好","references":[{"kind":"audio","role":"reference","url":"https://media.example/1.mp3"},{"kind":"audio","role":"reference","url":"https://media.example/2.mp3"},{"kind":"audio","role":"reference","url":"https://media.example/3.mp3"},{"kind":"audio","role":"reference","url":"https://media.example/4.mp3"}]}}`))
	require.ErrorContains(t, err, "at most 3 audio references")
}
