package service

import (
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestManagedUpscaleEnvelopePreservesControlsAndRejectsTransport(t *testing.T) {
	base := `{"task_ref":"original","media_type":"upscale","model":"opaque","operation":"upscale","input":{"references":[{"kind":"image","role":"source","url":"https://media.example.invalid/a.png"}]},"options":{"upscale_factor":2,"face_enhancement":false}}`
	req, body, path, err := DecodeMediaTaskRequest([]byte(base))
	require.NoError(t, err)
	require.Equal(t, "opaque", req.Model)
	require.Equal(t, "/v1/media-upscale/tasks", path)
	require.Equal(t, "false", gjson.GetBytes(body, "face_enhancement").Raw)
	require.Equal(t, "https://media.example.invalid/a.png", gjson.GetBytes(body, "image_url").String())
	for _, option := range []string{"response_format", "metadata", "model", "clientOperationId", "video_url", "n"} {
		_, _, _, err = DecodeMediaTaskRequest([]byte(`{"task_ref":"a","media_type":"upscale","model":"opaque","operation":"upscale","input":{"references":[{"kind":"video","role":"source","url":"https://media.example.invalid/a.mp4"}]},"options":{"` + option + `":false}}`))
		require.Error(t, err, option)
	}
}
