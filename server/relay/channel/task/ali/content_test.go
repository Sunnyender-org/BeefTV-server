package ali

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCanonicalWan3FramesAndControlsReachSupplierWire(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	var got AliVideoRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.NoError(t, common.DecodeJson(r.Body, &got))
		_, _ = io.WriteString(w, `{"output":{"task_id":"local-only","task_status":"PENDING"}}`)
	}))
	defer server.Close()
	body := `{"model":"wan3.0-video","prompt":"rain","seconds":"5","resolution":"720p","aspect_ratio":"9:16","seed":0,"metadata":{"operation":"image_to_video","generate_audio":false,"watermark":false},"content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://example.invalid/start.png"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.invalid/end.png"}}]}`
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &rc.RelayInfo{OriginModelName: "wan3.0-video", TaskRelayInfo: &rc.TaskRelayInfo{}, ChannelMeta: &rc.ChannelMeta{ChannelType: constant.ChannelTypeAli, ChannelBaseUrl: server.URL, ApiKey: "fixture", UpstreamModelName: "wan3.0-video"}}
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	require.Equal(t, constant.TaskActionFirstTailGenerate, info.Action)
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, reader)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, 1, calls)
	require.Equal(t, []AliVideoMedia{{"first_frame", "https://example.invalid/start.png"}, {"last_frame", "https://example.invalid/end.png"}}, got.Input.Media)
	require.Equal(t, "9:16", got.Parameters.Ratio)
	require.Equal(t, "720P", got.Parameters.Resolution)
	require.Equal(t, 5, got.Parameters.Duration)
	require.Equal(t, 0, *got.Parameters.Seed)
	require.False(t, *got.Parameters.Audio)
	require.False(t, *got.Parameters.Watermark)
	for _, extra := range []string{
		`"content":[{"type":"image_url","role":"last_frame","url":"https://example.invalid/a"}]`,
		`"content":[{"type":"image_url","role":"first_frame","url":"https://example.invalid/a"},{"type":"audio_url","role":"reference_audio","url":"https://example.invalid/a.wav"}]`,
		`"metadata":{"operation":"text_to_video"},"content":[{"type":"image_url","role":"reference_image","url":"https://example.invalid/a"}]`,
		`"content":[{"type":"image_url","role":"middle_frame","url":"https://example.invalid/a"}]`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"wan3.0-video","prompt":"reject",`+extra+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		require.NotNil(t, (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info))
	}
	require.Equal(t, 1, calls, "invalid media never submitted")
}
