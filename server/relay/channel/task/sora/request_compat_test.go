package sora

import (
	"bytes"
	"github.com/QuantumNous/new-api/common"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSoraMultipartAliasAndFileReachUpstream(t *testing.T) {
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	for k, v := range map[string]string{"model": "sora-2", "prompt": "cat", "duration_seconds": "8", "size": "1280x720"} {
		require.NoError(t, writer.WriteField(k, v))
	}
	part, err := writer.CreateFormFile("input_reference", "image.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("reference fixture"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", bytes.NewReader(data.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	defer common.CleanupBodyStorage(c)
	info := &rc.RelayInfo{OriginModelName: "sora-2", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "sora-2"}, TaskRelayInfo: &rc.TaskRelayInfo{}}
	a := &TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.EqualValues(t, 8, a.EstimateBilling(c, info)["seconds"])
	body, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	dataOut, err := io.ReadAll(body)
	require.NoError(t, err)
	_, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	require.NoError(t, err)
	form, err := multipart.NewReader(bytes.NewReader(dataOut), params["boundary"]).ReadForm(1 << 20)
	require.NoError(t, err)
	defer form.RemoveAll()
	require.NotContains(t, form.Value, "duration_seconds")
	require.Equal(t, []string{"8"}, form.Value["seconds"])
	require.Len(t, form.File["input_reference"], 1)
	f, err := form.File["input_reference"][0].Open()
	require.NoError(t, err)
	defer f.Close()
	blob, err := io.ReadAll(f)
	require.NoError(t, err)
	require.Equal(t, "reference fixture", string(blob))
}

func TestSoraJSONEnvelopeUsesSeconds(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"sora-2","input":{"prompt":"cat"},"parameters":{"duration_seconds":8,"size":"1280x720"}}`))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	info := &rc.RelayInfo{OriginModelName: "sora-2", ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "sora-2"}, TaskRelayInfo: &rc.TaskRelayInfo{}}
	a := &TaskAdaptor{}
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.EqualValues(t, 8, a.EstimateBilling(c, info)["seconds"])
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	wire, err := io.ReadAll(reader)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, common.Unmarshal(wire, &raw))
	require.Equal(t, "8", raw["seconds"])
	require.NotContains(t, raw, "duration")
	require.NotContains(t, raw, "parameters")
}
