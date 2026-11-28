package tokenhub

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCanonicalKlingImageAndFalseAudioReachSupplierWire(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, ImageToVideoPath, r.URL.Path)
		require.NoError(t, common.DecodeJson(r.Body, &got))
		_, _ = io.WriteString(w, `{"code":0,"data":[{"id":"local-only"}]}`)
	}))
	defer server.Close()
	a, c, info, taskErr := validate(t, `{"model":"kling-video-v3","prompt":"rain","seconds":"8","resolution":"720p","aspect_ratio":"9:16","metadata":{"operation":"image_to_video","generate_audio":false},"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"https://example.invalid/first.png"}}]}`, DefaultModel)
	require.Nil(t, taskErr)
	a.baseURL = server.URL
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, reader)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, 1, calls)
	settings := got["settings"].(map[string]any)
	require.Equal(t, "off", settings["audio"])
	require.Equal(t, float64(8), settings["duration"])
	require.NotContains(t, settings, "aspect_ratio")
	require.Equal(t, "https://example.invalid/first.png", got["contents"].([]any)[1].(map[string]any)["url"])
	for _, extra := range []string{
		`"metadata":{"operation":"reference_to_video"},"content":[{"type":"image_url","role":"reference_image","url":"https://example.invalid/a"}]`,
		`"content":[{"type":"audio_url","role":"reference_audio","url":"https://example.invalid/a.wav"}]`,
		`"content":[{"type":"image_url","role":"last_frame","url":"https://example.invalid/a"}]`,
		`"content":[{"type":"image_url","role":"first_frame","url":"https://example.invalid/a"},{"type":"image_url","role":"last_frame","url":"https://example.invalid/b"}]`,
	} {
		_, _, _, e := validate(t, `{"model":"kling-video-v3","prompt":"reject",`+extra+`}`, DefaultModel)
		require.NotNil(t, e)
	}
	require.Equal(t, 1, calls)
}
