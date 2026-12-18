package kling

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

func TestCanonicalNativeKlingFramesReachSupplierWire(t *testing.T) {
	service.InitHttpClient()
	calls := 0
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Contains(t, r.URL.Path, "image2video")
		require.NoError(t, common.DecodeJson(r.Body, &got))
		_, _ = io.WriteString(w, `{"code":0,"data":{"task_id":"local-only"}}`)
	}))
	defer server.Close()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-v1","prompt":"rain","seconds":"10","aspect_ratio":"9:16","metadata":{"operation":"image_to_video"},"content":[{"type":"image_url","role":"first_frame","url":"https://example.invalid/start.png"},{"type":"image_url","role":"last_frame","url":"https://example.invalid/end.png"}]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	info := &rc.RelayInfo{OriginModelName: "kling-v1", TaskRelayInfo: &rc.TaskRelayInfo{}, ChannelMeta: &rc.ChannelMeta{ChannelType: constant.ChannelTypeKling, ChannelBaseUrl: server.URL, ApiKey: "fixture-access|fixture-secret", UpstreamModelName: "kling-v1"}}
	a := &TaskAdaptor{}
	a.Init(info)
	require.Nil(t, a.ValidateRequestAndSetAction(c, info))
	reader, err := a.BuildRequestBody(c, info)
	require.NoError(t, err)
	response, err := a.DoRequest(c, info, reader)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, 1, calls)
	require.Equal(t, "10", got["duration"])
	require.Equal(t, "https://example.invalid/start.png", got["image"])
	require.Equal(t, "https://example.invalid/end.png", got["image_tail"])
	require.NotContains(t, got, "aspect_ratio")
	for _, item := range []string{`{"type":"video_url","role":"reference_video","url":"https://example.invalid/v.mp4"}`, `{"type":"image_url","role":"middle_frame","url":"https://example.invalid/m.png"}`, `{"type":"image_url","role":"last_frame","url":"https://example.invalid/e.png"}`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(`{"model":"kling-v1","prompt":"reject","content":[`+item+`]}`))
		c.Request.Header.Set("Content-Type", "application/json")
		require.NotNil(t, (&TaskAdaptor{}).ValidateRequestAndSetAction(c, info))
	}
	require.Equal(t, 1, calls)
}

func TestKlingParseTaskResultClassifiesMissingURLOnSucceed(t *testing.T) {
	a := &TaskAdaptor{}
	for _, body := range []string{
		`{"code":0,"data":{"task_id":"k1","task_status":"succeed","task_result":{"videos":[]}}}`,
		`{"code":0,"data":{"task_id":"k2","task_status":"succeed","task_result":{"videos":[{"url":""}]}}}`,
		`{"code":0,"data":{"task_id":"k3","task_status":"succeed","task_result":{"videos":[{"url":"http://example.invalid/a.mp4"}]}}}`,
	} {
		res, err := a.ParseTaskResult([]byte(body))
		require.Nil(t, res, body)
		require.ErrorIs(t, err, rc.ErrTerminalSuccessMissingOutput, body)
	}
}
