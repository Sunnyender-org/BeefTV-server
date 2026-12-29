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

func TestManagedSeedAudio15AudioOperationsAndLimits(t *testing.T) {
	// Synthesize supports up to 6 reference audios, output_format, and sample_rate.
	_, raw, path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-syn",
		"media_type":"audio",
		"model":"seed-audio-1.5",
		"operation":"synthesize",
		"input":{
			"prompt":"@音频1 欢迎来到 BeefTV",
			"references":[
				{"kind":"audio","role":"reference","url":"https://media.example/1.mp3"},
				{"kind":"audio","role":"reference","url":"https://media.example/2.mp3"},
				{"kind":"audio","role":"reference","url":"https://media.example/3.mp3"},
				{"kind":"audio","role":"reference","url":"https://media.example/4.mp3"},
				{"kind":"audio","role":"reference","url":"https://media.example/5.mp3"},
				{"kind":"audio","role":"reference","url":"https://media.example/6.mp3"}
			]
		},
		"options":{"output_format":"wav","sample_rate":44100,"speed":1.2,"pitch":-2,"volume":1.5}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/audio/speech", path)
	require.Equal(t, "wav", gjson.GetBytes(raw, "output_format").String())
	require.Equal(t, int64(44100), gjson.GetBytes(raw, "sample_rate").Int())
	require.Len(t, gjson.GetBytes(raw, "metadata.references").Array(), 6)

	// Stem separation maps single source audio to audio_url.
	_, raw, path, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-stem",
		"media_type":"audio",
		"model":"seed-audio-1.5-stem-separation",
		"operation":"stem_separation",
		"input":{"prompt":"分离人声和背景音乐","references":[{"kind":"audio","role":"source","url":"https://media.example/mix.mp3"}]},
		"options":{"output_format":"mp3","sample_rate":44100}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/audio/speech", path)
	require.Equal(t, "https://media.example/mix.mp3", gjson.GetBytes(raw, "audio_url").String())

	// Video dubbing maps source video + reference audio.
	_, raw, path, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"sa15-dub",
		"media_type":"audio",
		"model":"seed-audio-1.5-video-dubbing",
		"operation":"video_dubbing",
		"input":{
			"prompt":"按画面脚步声和风声配音",
			"references":[
				{"kind":"video","role":"source","url":"https://media.example/clip.mp4"},
				{"kind":"audio","role":"reference","url":"https://media.example/voice.mp3"}
			]
		},
		"options":{"output_format":"mp3","speed":1.1}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/audio/speech", path)
	require.Equal(t, "https://media.example/clip.mp4", gjson.GetBytes(raw, "video_url").String())
	require.Equal(t, "https://media.example/voice.mp3", gjson.GetBytes(raw, "audio_urls.0").String())

	// Wrong operation for model is rejected.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"bad","media_type":"audio","model":"seed-audio-1.5","operation":"stem_separation","input":{"references":[{"kind":"audio","role":"source","url":"https://media.example/mix.mp3"}]}}`))
	require.Error(t, err)
}

func TestManagedMurekaMusicV95RequestDecoding(t *testing.T) {
	_, raw, path, err := DecodeMediaTaskRequest([]byte(`{
		"task_ref":"mureka-remix-1",
		"media_type":"audio",
		"model":"mureka-music-v9.5",
		"operation":"generate",
		"input":{"prompt":"pop ballad","references":[{"kind":"audio","role":"source","url":"https://media.example/src.mp3"}]},
		"options":{"lyrics":"[Verse]\n夜晚霓虹照亮街头","gender":"male","duration":90}
	}`))
	require.NoError(t, err)
	require.Equal(t, "/v1/audio/speech", path)
	require.Equal(t, "https://media.example/src.mp3", gjson.GetBytes(raw, "metadata.references.0.audio_url").String())
	require.Equal(t, "male", gjson.GetBytes(raw, "metadata.gender").String())
	require.Equal(t, int64(90), gjson.GetBytes(raw, "metadata.duration").Int())

	// Reject >1 reference on generate.
	_, _, _, err = DecodeMediaTaskRequest([]byte(`{
		"task_ref":"mureka-bad",
		"media_type":"audio",
		"model":"mureka-music-v9.5",
		"operation":"generate",
		"input":{"prompt":"pop","references":[{"kind":"audio","url":"https://a.mp3"},{"kind":"image","url":"https://b.png"}]}
	}`))
	require.ErrorContains(t, err, "at most 1 reference")
}
