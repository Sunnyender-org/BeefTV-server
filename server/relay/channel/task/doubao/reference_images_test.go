package doubao

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type referenceImageStore struct {
	service.ObjectStore
	bytes     []byte
	key, mime string
	puts      int
}

func (s *referenceImageStore) Put(ctx context.Context, key string, r io.Reader, mime string) (service.StoredObject, error) {
	s.puts++
	s.key = key
	s.mime = mime
	b, err := io.ReadAll(r)
	s.bytes = b
	return service.StoredObject{Key: key, SizeBytes: int64(len(b))}, err
}
func (s *referenceImageStore) SignedURL(context.Context, string, time.Duration) (string, error) {
	return "https://media.example/o/signed-input", nil
}
func (s *referenceImageStore) Delete(context.Context, string) error { return nil }

func TestOfficialImagesBecomeHTTPSBeforeFrozenPayload(t *testing.T) {
	var pngBytes bytes.Buffer
	require.NoError(t, png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 300, 300))))
	inline := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	for _, tc := range []struct {
		base, model string
		hosted      bool
	}{
		{"https://www.whatstoken.ai", "seedance-2.0-official2", true},
		{"https://www.whatstoken.ai", "seedance-2.0-proxy", true},
		{"https://whatstoken.ai", "seedance-2.0-proxy", true},
		{"https://ark.example", "seedance-2.0-proxy", false},
		{"https://whatstoken.ai.evil.invalid", "seedance-2.0-proxy", false},
		{"https://whatstoken.ai", "seedance-2.5-official", true},
		{"https://www.whatstoken.ai", "seedance-2.0-self-developed", true},
		{"https://www.whatstoken.ai", "seedance-2.0-fast", true},
		{"https://www.whatstoken.ai", "seedance-2.0-mini", true},
		{"https://ark.example", "seedance-2.0-official2", false},
	} {
		t.Run(tc.base+tc.model, func(t *testing.T) {
			store := &referenceImageStore{}
			t.Cleanup(service.SetManagedVideoObjectStoreForTest(store))
			raw, err := common.Marshal(map[string]any{"model": "seedance-2.0", "prompt": "cat", "seconds": "6", "content": []any{
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": inline}, "role": "first_frame"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://input.example/last.png"}, "role": "last_frame"},
			}})
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewReader(raw))
			c.Request.Header.Set("Content-Type", "application/json")
			info := &relaycommon.RelayInfo{OriginModelName: "seedance-2.0", UsingGroup: "seedance", ChannelMeta: &relaycommon.ChannelMeta{}, TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			info.UpstreamModelName = tc.model
			info.IsModelMapped = true
			info.ChannelBaseUrl = tc.base
			a := &TaskAdaptor{}
			a.Init(info)
			require.Nil(t, a.ValidateRequestAndSetAction(c, info))
			body, err := a.BuildRequestBody(c, info)
			require.NoError(t, err)
			wire, err := io.ReadAll(body)
			require.NoError(t, err)
			var payload requestPayload
			require.NoError(t, common.Unmarshal(wire, &payload))
			require.Equal(t, tc.model, payload.Model)
			if tc.model == "seedance-2.5-official" {
				require.Equal(t, "1:1", payload.Ratio, "validated first-frame ratio must survive payload freezing")
			}
			require.Equal(t, "first_frame", payload.Content[0].Role)
			require.Equal(t, "https://input.example/last.png", payload.Content[1].ImageURL.URL)
			if tc.hosted {
				require.Equal(t, 1, store.puts)
				require.Equal(t, pngBytes.Bytes(), store.bytes)
				require.Equal(t, "image/png", store.mime)
				require.True(t, strings.HasPrefix(store.key, "transient/image/"))
				require.Equal(t, "https://media.example/o/signed-input", payload.Content[0].ImageURL.URL)
				require.NotContains(t, string(wire), "data:image")
			} else {
				require.Zero(t, store.puts)
				require.Equal(t, inline, payload.Content[0].ImageURL.URL)
			}
		})
	}
}

func TestEmptyTaskDataStillReturnsLifecycleAndFailure(t *testing.T) {
	for _, state := range []model.TaskStatus{model.TaskStatusSubmitting, model.TaskStatusQueued, model.TaskStatusInProgress, model.TaskStatusFailure} {
		task := &model.Task{TaskID: "task_local", Status: state, FailReason: "content[0].image_url.url must use http(s) URL"}
		b, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, common.Unmarshal(b, &out))
		require.Equal(t, state.ToVideoStatus(), out["status"])
		if state == model.TaskStatusFailure {
			require.Contains(t, string(b), task.FailReason)
		}
	}
	task := &model.Task{Data: []byte(`{"status":`)}
	_, err := (&TaskAdaptor{}).ConvertToOpenAIVideo(task)
	require.Error(t, err)
}
