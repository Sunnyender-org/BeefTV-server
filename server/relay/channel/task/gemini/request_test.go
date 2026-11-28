package gemini

import (
	"bytes"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVeoClientFieldsReachWireAndBilling(t *testing.T) {
	for _, body := range []string{
		`{"model":"veo-3.1","prompt":"cat","duration":8,"aspect_ratio":"9:16","negative_prompt":"blur","generate_audio":false,"seed":0,"resolution":"1080P","referenceImages":[{"image":{"bytesBase64Encoded":"AAAA","mimeType":"image/png"},"referenceType":"asset"}],"lastFrame":{"bytesBase64Encoded":"AAAA","mimeType":"image/png"}}`,
		`{"model":"veo-3.1","input":{"prompt":"cat"},"parameters":{"duration":8,"aspect_ratio":"9:16","negative_prompt":"blur","generate_audio":false,"seed":0,"resolution":"1080P","referenceImages":[{"image":{"bytesBase64Encoded":"AAAA","mimeType":"image/png"},"referenceType":"asset"}],"lastFrame":{"bytesBase64Encoded":"AAAA","mimeType":"image/png"}}}`,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		defer common.CleanupBodyStorage(c)
		info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{UpstreamModelName: "veo-3.1"}, TaskRelayInfo: &rc.TaskRelayInfo{}}
		a := &TaskAdaptor{}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		require.EqualValues(t, 8, a.EstimateBilling(c, info)["seconds"])
		reader, err := a.BuildRequestBody(c, info)
		require.NoError(t, err)
		data, err := io.ReadAll(reader)
		require.NoError(t, err)
		var wire VeoRequestPayload
		require.NoError(t, common.Unmarshal(data, &wire))
		require.Equal(t, "9:16", wire.Parameters.AspectRatio)
		require.Equal(t, "blur", wire.Parameters.NegativePrompt)
		require.Equal(t, "1080p", wire.Parameters.Resolution)
		require.NotNil(t, wire.Parameters.GenerateAudio)
		require.False(t, *wire.Parameters.GenerateAudio)
		require.NotNil(t, wire.Parameters.Seed)
		require.Zero(t, *wire.Parameters.Seed)
		require.Len(t, wire.Instances[0].ReferenceImages, 1)
		require.NotNil(t, wire.Instances[0].LastFrame)
	}
}

func TestVeoRejectsUnpricedBatchAndUnreadableImage(t *testing.T) {
	for _, fields := range []string{`"metadata":{"sampleCount":2}`, `"image":"https://example.invalid/image.png"`, `"referenceImages":[{"image":{}}]`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"veo","prompt":"cat",`+fields+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		defer common.CleanupBodyStorage(c)
		require.NotNil(t, (&TaskAdaptor{}).ValidateRequestAndSetAction(c, &rc.RelayInfo{TaskRelayInfo: &rc.TaskRelayInfo{}}))
	}
}

func TestVeoFailurePreservesPublicModelAndReason(t *testing.T) {
	task := &model.Task{TaskID: "task_failure", Status: model.TaskStatusFailure, FailReason: "invalid media"}
	task.Properties.OriginModelName = "my-veo"
	out, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
	require.NoError(t, err)
	require.Contains(t, string(out), `"model":"my-veo"`)
	require.Contains(t, string(out), `"message":"invalid media"`)
}

func TestVeoMultipartArrayReferenceIsNotDropped(t *testing.T) {
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	require.NoError(t, writer.WriteField("model", "veo"))
	require.NoError(t, writer.WriteField("prompt", "cat"))
	require.NoError(t, writer.WriteField("seconds", "6"))
	require.NoError(t, writer.WriteField("resolution_name", "1080P"))
	part, err := writer.CreateFormFile("input_reference[]", "image.png")
	require.NoError(t, err)
	_, err = part.Write([]byte("image fixture"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/videos", bytes.NewReader(data.Bytes()))
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	defer common.CleanupBodyStorage(c)
	info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}, TaskRelayInfo: &rc.TaskRelayInfo{}}
	require.Nil(t, ValidateVeoRequest(c, info))
	body, err := BuildVeoRequest(c, info)
	require.NoError(t, err)
	require.NotNil(t, body.Instances[0].Image)
	require.Equal(t, 6, body.Parameters.DurationSeconds)
	require.Equal(t, "1080p", body.Parameters.Resolution)
	if c.Request.MultipartForm != nil {
		require.NoError(t, c.Request.MultipartForm.RemoveAll())
	}
}

func TestVeoTopLevelDurationWinsAndMatchesBilling(t *testing.T) {
	for _, field := range []string{"duration", "duration_seconds", "seconds"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/videos", strings.NewReader(`{"model":"veo","prompt":"cat","`+field+`":8,"metadata":{"durationSeconds":4}}`))
		c.Request.Header.Set("Content-Type", "application/json")
		defer common.CleanupBodyStorage(c)
		info := &rc.RelayInfo{ChannelMeta: &rc.ChannelMeta{}, TaskRelayInfo: &rc.TaskRelayInfo{}}
		a := &TaskAdaptor{}
		require.Nil(t, a.ValidateRequestAndSetAction(c, info))
		body, err := BuildVeoRequest(c, info)
		require.NoError(t, err)
		require.Equal(t, 8, body.Parameters.DurationSeconds)
		require.EqualValues(t, 8, a.EstimateBilling(c, info)["seconds"])
	}
}
