package doubao

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestViduSeedancePolling(t *testing.T) {
	a := &TaskAdaptor{baseURL: "https://api.vidu.cn/ent"}
	const rejection = `{"error":{"code":"InvalidParameter.TaskTypeConstraint","type":"BadRequest","param":"ratio","message":"output ratio follows the first-frame image"}}`
	for _, tc := range []struct {
		body string
		want int
	}{
		{rejection, 200},
		{strings.Replace(rejection, "ratio", "duration", 1), 400},
		{strings.Replace(rejection, `{"error"`, `{"id":"other","error"`, 1), 400},
		{`{"error":{"type":"BadRequest","code":"RateLimitExceeded"}}`, 400},
	} {
		resp, err := viduPollResponse(&http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(tc.body))}, "current")
		require.NoError(t, err)
		require.Equal(t, tc.want, resp.StatusCode)
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, tc.body, string(raw))
	}
	r, err := a.ParseTaskResult([]byte(rejection))
	require.NoError(t, err)
	require.Equal(t, model.TaskStatusFailure, r.Status)
	require.Contains(t, r.Reason, "first-frame")
	_, err = (&TaskAdaptor{baseURL: "https://ark.cn-beijing.volces.com"}).ParseTaskResult([]byte(rejection))
	require.Error(t, err)
	for _, reply := range []string{`{"error":{"code":"RateLimitExceeded","type":"BadRequest"}}`, `{"status":"succeeded","model":"viduq3-drama-mini","content":{"video_url":"https://example.org/test.mp4"}}`} {
		_, err = a.ParseTaskResult([]byte(reply))
		require.Error(t, err)
	}
	r, err = a.ParseTaskResult([]byte(`{"status":"succeeded","model":"viduq3-drama-mini","content":{"video_url":"https://example.org/test.mp4"},"duration":4,"resolution":"480p","usage":{"completion_tokens":38400,"total_tokens":38400}}`))
	require.NoError(t, err)
	require.Equal(t, 38400, r.TotalTokens)
	require.Equal(t, model.TaskStatusSuccess, r.Status)
}
