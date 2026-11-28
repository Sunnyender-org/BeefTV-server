package channel

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type videoTaskURLAdaptor struct {
	TaskAdaptor
	url string
}

func (a videoTaskURLAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	return a.url, nil
}

func (a videoTaskURLAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, _ *relaycommon.RelayInfo) error {
	req.Header.Set("Content-Type", "application/json")
	return nil
}

func TestDoTaskApiRequestSurvivesClientCancelForVideoSubmission(t *testing.T) {
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")
	service.InitHttpClient()
	started := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(80 * time.Millisecond)
		if err := r.Context().Err(); err != nil {
			http.Error(w, err.Error(), http.StatusGatewayTimeout)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"provider-owned-task"}`)
	}))
	t.Cleanup(upstream.Close)

	clientCtx, cancel := context.WithCancel(context.Background())
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{}`)).WithContext(clientCtx)
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "sub-detach", PublicTaskID: "task_detach"})

	go func() {
		<-started
		cancel()
	}()

	resp, err := DoTaskApiRequest(videoTaskURLAdaptor{url: upstream.URL + "/v1/videos"}, c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "provider-owned-task")
	require.NoError(t, resp.Body.Close())
}

func TestDoTaskApiRequestKeepsTimeoutUntilDelayedBody(t *testing.T) {
	t.Setenv("VIDEO_SUBMIT_TIMEOUT_SECONDS", "15")
	service.InitHttpClient()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(120 * time.Millisecond)
		if err := r.Context().Err(); err != nil {
			return
		}
		_, _ = io.WriteString(w, `{"id":"cgt-delayed-body-task"}`)
	}))
	t.Cleanup(upstream.Close)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", bytes.NewBufferString(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(service.VideoSubmissionContextKey, &model.VideoSubmission{ID: "sub-delayed-body", PublicTaskID: "task_delayed_body"})

	resp, err := DoTaskApiRequest(videoTaskURLAdaptor{url: upstream.URL + "/v1/videos"}, c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}, bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, `{"id":"cgt-delayed-body-task"}`, string(body))
	require.NoError(t, resp.Body.Close())
}
