package hailuo

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestSuccessFileRetrieveHonorsPollCancellation(t *testing.T) {
	service.InitHttpClient()
	cancelled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/files/retrieve" {
			<-r.Context().Done()
			close(cancelled)
			return
		}
		io.WriteString(w, `{"task_id":"t","status":"Success","file_id":"f","base_resp":{"status_code":0}}`)
	}))
	defer server.Close()
	a := &TaskAdaptor{}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	resp, err := a.FetchTaskWithContext(ctx, server.URL, "test-key", map[string]any{"task_id": "t"}, "")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	result, err := a.ParseTaskResultWithContext(ctx, body)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, result, "retrieve timeout is not a task failure or success")
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("file retrieve leaked beyond poll deadline")
	}
}

func TestHailuoSuccessMissingFileOrDownloadURLClassifiesEmptyOutput(t *testing.T) {
	service.InitHttpClient()
	// Empty file_id on Success classifies as terminal-success missing output without calling retrieve.
	a := &TaskAdaptor{apiKey: "k", baseURL: "https://example.invalid"}
	res, err := a.ParseTaskResultWithContext(context.Background(), []byte(`{"task_id":"t","status":"Success","file_id":"","base_resp":{"status_code":0}}`))
	require.Nil(t, res)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)

	// Completed retrieve with status_code=0 and empty download_url classifies as terminal-success missing output;
	// non-zero status_code stays an ordinary retryable error.
	mode := "empty_url"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "empty_url" {
			io.WriteString(w, `{"file":{"download_url":""},"base_resp":{"status_code":0}}`)
			return
		}
		io.WriteString(w, `{"file":{"download_url":""},"base_resp":{"status_code":1001}}`)
	}))
	defer srv.Close()
	a.baseURL = srv.URL

	res, err = a.ParseTaskResultWithContext(context.Background(), []byte(`{"task_id":"t","status":"Success","file_id":"f1","base_resp":{"status_code":0}}`))
	require.Nil(t, res)
	require.ErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)

	mode = "non_zero"
	res, err = a.ParseTaskResultWithContext(context.Background(), []byte(`{"task_id":"t","status":"Success","file_id":"f1","base_resp":{"status_code":0}}`))
	require.Nil(t, res)
	require.Error(t, err)
	require.NotErrorIs(t, err, relaycommon.ErrTerminalSuccessMissingOutput)
}
