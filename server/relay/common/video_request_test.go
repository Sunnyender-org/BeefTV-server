package common

import (
	"bytes"
	core "github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVideoClientEnvelopePreservesEffectiveParameters(t *testing.T) {
	raw := map[string]any{"model": "seedance-2.0-fast", "generate_audio": false, "seed": float64(0), "input": map[string]any{"prompt": "cat"}, "parameters": map[string]any{"duration": float64(6), "ratio": "16:9", "resolution": "720P", "generate_audio": true, "seed": 42}}
	out, err := NormalizeVideoRequest(raw)
	require.NoError(t, err)
	require.Equal(t, "cat", out["prompt"])
	require.EqualValues(t, 6, out["duration"])
	require.Equal(t, "720p", out["resolution"])
	require.Equal(t, false, out["generate_audio"])
	require.EqualValues(t, 0, out["seed"])
	require.NotContains(t, out, "input")
	require.NotContains(t, out, "parameters")
	require.Contains(t, raw, "parameters")
	for _, body := range []string{`{"model":"m","input":{"model":"other"}}`, `{"model":"m","parameters":{"model":"other"}}`, `{"model":"m","parameters":true}`} {
		var raw map[string]any
		require.NoError(t, core.Unmarshal([]byte(body), &raw))
		_, err := NormalizeVideoRequest(raw)
		require.Error(t, err)
	}
}

func TestVideoRequestMultipartKeepsOriginalFileAndCanonicalFields(t *testing.T) {
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	require.NoError(t, writer.WriteField("model", "m"))
	require.NoError(t, writer.WriteField("prompt", "cat"))
	require.NoError(t, writer.WriteField("resolution_name", "720P"))
	require.NoError(t, writer.WriteField("duration_seconds", "8"))
	require.NoError(t, writer.WriteField("generate_audio", "false"))
	file, err := writer.CreateFormFile("input_reference", "image.png")
	require.NoError(t, err)
	_, err = file.Write([]byte("image fixture"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", bytes.NewReader(data.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	defer core.CleanupBodyStorage(c)
	var raw map[string]any
	require.NoError(t, UnmarshalVideoRequest(c, &raw))
	require.Equal(t, "720p", raw["resolution"])
	require.Equal(t, "8", raw["duration"])
	var typed TaskSubmitReq
	require.NoError(t, UnmarshalVideoRequest(c, &typed))
	require.NotNil(t, typed.GenerateAudio)
	require.False(t, bool(*typed.GenerateAudio))
	raw["duration"] = 1
	var again map[string]any
	require.NoError(t, UnmarshalVideoRequest(c, &again))
	require.Equal(t, "8", again["duration"])
	form, err := core.ParseMultipartFormReusable(c)
	require.NoError(t, err)
	defer form.RemoveAll()
	require.Len(t, form.File["input_reference"], 1)
}

func TestVideoContentTextAndNestedCount(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"m","parameters":{"n":2},"content":[{"type":"text","text":"cat"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	defer core.CleanupBodyStorage(c)
	var raw map[string]any
	require.NoError(t, UnmarshalVideoRequest(c, &raw))
	require.Equal(t, "cat", raw["prompt"])
	n, err := RequestedVideoCount(raw)
	require.NoError(t, err)
	require.Equal(t, 2, n)
}
