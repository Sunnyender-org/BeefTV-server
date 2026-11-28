package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestDirectImageRequestUsesOnlyHTTPSReferences(t *testing.T) {
	for _, tc := range []struct {
		path, body, kind string
		valid            bool
	}{
		{"generations", `{"prompt":"cat","response_format":"b64_json"}`, "application/json", true},
		{"edits", `{"image":["https://assets.example/ref"],"mask":"https://assets.example/mask"}`, "application/json", true},
		{"edits", `{"image":"https://assets.example/ref"}`, "application/json", false},
		{"edits", `{"image":["data:image/png;base64,AA=="]}`, "application/json", false},
		{"edits", `{"image":["https://127.0.0.1/ref"]}`, "application/json", false},
		{"edits", `{"image":["https://a.internal/ref"]}`, "application/json", false},
		{"edits", `{"image":["https://beefapi.com/v1/images/proxy?t=x"]}`, "application/json", false},
		{"edits", `{"image":["https://www.beeftv.app/v1/images/proxy?t=x"]}`, "application/json", false},
		{"edits", `{"image":["https://beeftv.cn/v1/images/proxy?t=x"]}`, "application/json", false},
		{"edits", `{"image":["https://www.beeftv.cn/v1/images/proxy?t=x"]}`, "application/json", false},
		{"edits", `{"image":["https://beeftv.xyz/v1/images/proxy?t=x"]}`, "application/json", false},
		{"edits", `{"image":["https://www.beeftv.xyz/v1/images/proxy?t=x"]}`, "application/json", false},
		{"generations", `{"image":["https://assets.example/ref"]}`, "application/json", false},
		{"edits", `{"image":[],"mask":"https://assets.example/mask"}`, "application/json", false},
		{"edits", `{"images":["https://assets.example/ref"]}`, "application/json", false},
		{"edits", `{}`, "multipart/form-data; boundary=x", false},
	} {
		t.Run(tc.path+tc.body, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/images/"+tc.path, nil)
			c.Request.Header.Set("Content-Type", tc.kind)
			var r dto.ImageRequest
			require.NoError(t, common.Unmarshal([]byte(tc.body), &r))
			err := ValidateDirectImageRequest(c, &r)
			if tc.valid {
				require.NoError(t, err)
				require.Equal(t, "url", r.ResponseFormat)
			} else {
				require.Error(t, err)
			}
		})
	}
	t.Run("BEEFTV_ALLOWED_HOSTS rejected", func(t *testing.T) {
		t.Setenv("BEEFTV_ALLOWED_HOSTS", "staging.beeftv.cn")
		require.False(t, IsDirectImageHTTPS("https://staging.beeftv.cn/v1/images/proxy?t=x"))
	})
}

func TestDirectImageResponseControlLimitAndURLOnly(t *testing.T) {
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	downloads := 0
	t.Cleanup(SetImageDeliveryForTest(NewImageDeliveryForTest(ImageDeliveryTestConfig{Mode: ImageDeliveryModeR2Redirect, DownloadURL: func(context.Context, string, int64) ([]byte, string, error) {
		downloads++
		t.Fatal("direct response must not download media")
		return nil, "", nil
	}})))
	body := []byte(`{"data":[{"url":"https://provider.example/one","z_index":1,"unknown":true},{"url":"https://provider.example/two","name":"layer"}],"usage":{"total_tokens":9},"unknown_top":1}`)
	normalized, err := NormalizeDirectImageResponse(context.Background(), "original", body)
	require.NoError(t, err)
	require.Equal(t, body, normalized)
	require.Zero(t, downloads)
	for _, bad := range []string{`{"data":[{"b64_json":"AA=="}]}`, `{"data":[{"url":"data:image/png;base64,AA=="}]}`, `{"data":[{"url":"https://provider.example/one","b64_json":"AA=="}]}`} {
		_, err = NormalizeDirectImageResponse(context.Background(), "original", []byte(bad))
		require.Error(t, err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
	c.Request.Header.Set(MediaProtocolHeader, ManagedMediaProtocolV1)
	for _, length := range []int64{-1, MaxDirectImageResponseBytes + 1000} {
		r := &http.Response{ContentLength: length, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", int(MaxDirectImageResponseBytes)+1000)))}
		LimitDirectImageResponse(c, r)
		got, e := io.ReadAll(r.Body)
		require.Error(t, e)
		require.Len(t, got, int(MaxDirectImageResponseBytes))
		require.NoError(t, r.Body.Close())
	}
}

func TestDirectImageSnapshotNeverFallsBackAfterStorageSwitch(t *testing.T) {
	f, task, _ := imageTransferFixture(t)
	task.PrivateData.ImageRecovery.MediaProtocol = ManagedMediaProtocolV1
	require.NoError(t, task.Update())
	task = readTask(t, task.ID)
	// Serialize and reload the actual JSON snapshot to model process restart.
	encoded, err := common.Marshal(task.PrivateData)
	require.NoError(t, err)
	var snapshot model.TaskPrivateData
	require.NoError(t, common.Unmarshal(encoded, &snapshot))
	task.PrivateData = snapshot
	source := `{"data":[{"url":"https://provider.example.invalid/saved.png","name":"layer"}],"usage":{"generated_images":1}}`
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "false")
	require.ErrorContains(t, CompleteSyncImage(context.Background(), task, []byte(source)), "storage is unavailable")
	require.Zero(t, f.transfers.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
	require.NotEqual(t, model.TaskStatusSuccess, readTask(t, task.ID).Status)
	t.Setenv("COS_IMAGE_TRANSFER_ENABLED", "true")
	require.NoError(t, CompleteSyncImage(context.Background(), task, []byte(source)))
	saved := readTask(t, task.ID)
	require.EqualValues(t, model.TaskStatusSuccess, saved.Status)
	result, err := ReadDurableImageResult(context.Background(), saved, "b64_json")
	require.NoError(t, err)
	require.Contains(t, gjson.GetBytes(result, "data.0.url").String(), "/v1/images/proxy?t=v2.")
	require.False(t, gjson.GetBytes(result, "data.0.b64_json").Exists())
	require.Equal(t, "layer", gjson.GetBytes(result, "data.0.name").String())
	require.EqualValues(t, 1, f.transfers.Load())
	require.Zero(t, f.api.mediaGets.Load())
	require.Zero(t, f.api.mediaPuts.Load())
}
